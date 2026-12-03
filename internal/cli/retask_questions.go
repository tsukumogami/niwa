package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Before retask wakes a worker it asks koto whether any of the worker's
// workflows holds a question open for a person. A question raised in a koto
// workflow waits in koto's store, not in Claude Code's job state, so the job
// state alone can't say a person is being asked. The read is bounded the way
// /shirabe:pending bounds its own: each koto call is held to
// retaskQuestionCallWindow and the whole check, the session listing
// included, to retaskQuestionWindow. Any read that fails, runs late or can't
// be made refuses: none of them shows that no person question is open.
const (
	// retaskQuestionCallWindow bounds one koto call.
	retaskQuestionCallWindow = 10 * time.Second
	// retaskQuestionWindow bounds the whole check: the session listing, the
	// anchor's choice and every open-questions read.
	retaskQuestionWindow = 20 * time.Second
	// retaskQuestionMaxPositions bounds how many positions are read: the
	// newest anchor and the sessions koto ran in the instance. A worker with
	// more is refused rather than read in part.
	retaskQuestionMaxPositions = 8
)

// The bounds as the read uses them, so a test can shorten them.
var (
	retaskQuestionCallBound = retaskQuestionCallWindow
	retaskQuestionBound     = retaskQuestionWindow
)

// retaskKotoBinary is the koto binary the read runs, found on PATH.
const retaskKotoBinary = "koto"

// The ways a question read can fail. Each refuses; the refusal's text names
// which one.
var (
	errQuestionsKotoMissing = errors.New("koto not found")
	errQuestionsLate        = errors.New("late")
)

// questionsAnchorMissingError is a read that found no anchor koto opened for
// the session.
type questionsAnchorMissingError struct{ anchor string }

func (e *questionsAnchorMissingError) Error() string {
	return fmt.Sprintf("koto holds no anchor %s for the session", e.anchor)
}

// personQuestions is what a question read found: how many open questions
// address a person, and how many positions were read.
type personQuestions struct {
	Open      int
	Positions int
}

// personQuestionsFunc reads the worker's open person questions: the session
// id and the instance path the worker runs in. Tests replace it; the package
// TestMain sets one that finds none, so no unit test runs the host's koto.
var personQuestionsFunc = readPersonQuestions

// readPersonQuestions lists koto's sessions once, picks the newest anchor koto
// opened for sessionID (anchor-<id> or anchor-<id>-s<n>, the highest n
// newest) and every session whose execution directory is the instance or
// below it, and reads the open questions at each, in parallel. A question
// counts when its addressee, or any addressee it passed through, is a
// person.
//
// The anchor read covers every session the anchor holds or dispatched, at
// any depth, and the anchor's predecessors, but not its successors, so the
// newest anchor is the one read. A workflow koto opened in the instance with
// no link to the anchor is caught by its execution directory.
func readPersonQuestions(ctx context.Context, sessionID, instancePath string) (personQuestions, error) {
	bin, err := exec.LookPath(retaskKotoBinary)
	if err != nil {
		return personQuestions{}, errQuestionsKotoMissing
	}
	ctx, cancel := context.WithTimeout(ctx, retaskQuestionBound)
	defer cancel()

	out, err := runKotoRead(ctx, bin, "session", "list")
	if err != nil {
		return personQuestions{}, fmt.Errorf("listing koto's sessions: %w", err)
	}
	var sessions []struct {
		ID           string `json:"id"`
		ExecutionDir string `json:"execution_dir"`
	}
	if err := json.Unmarshal(out, &sessions); err != nil {
		return personQuestions{}, fmt.Errorf("koto's session list doesn't parse: %w", err)
	}

	anchor, newest := "anchor-"+sessionID, -1
	instance := resolvedPath(instancePath)
	var positions []string
	for _, s := range sessions {
		if n, ok := anchorGeneration(s.ID, sessionID); ok {
			if n > newest {
				anchor, newest = s.ID, n
			}
			continue
		}
		if strings.HasSuffix(s.ID, "-closed") || s.ExecutionDir == "" || !filepath.IsAbs(s.ExecutionDir) {
			continue
		}
		if pathWithin(resolvedPath(s.ExecutionDir), instance) {
			positions = append(positions, s.ID)
		}
	}
	if newest < 0 {
		return personQuestions{}, &questionsAnchorMissingError{anchor: anchor}
	}
	positions = append([]string{anchor}, positions...)
	if len(positions) > retaskQuestionMaxPositions {
		return personQuestions{}, fmt.Errorf("%d koto sessions to read, more than the %d retask reads", len(positions), retaskQuestionMaxPositions)
	}

	type answer struct {
		open int
		err  error
	}
	answers := make([]answer, len(positions))
	var wg sync.WaitGroup
	for i, p := range positions {
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			n, err := readOpenAt(ctx, bin, p)
			if err != nil && i == 0 && isKotoNotFound(err) {
				err = &questionsAnchorMissingError{anchor: p}
			}
			answers[i] = answer{n, err}
		}(i, p)
	}
	wg.Wait()
	res := personQuestions{Positions: len(positions)}
	for _, a := range answers {
		if a.err != nil {
			return personQuestions{}, a.err
		}
		res.Open += a.open
	}
	return res, nil
}

// anchorGeneration reports whether id is an anchor koto opened for sessionID
// and its place in the anchor's run: 0 for anchor-<id>, n for
// anchor-<id>-s<n>. A close record (-closed) is no anchor.
func anchorGeneration(id, sessionID string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "anchor-"+sessionID)
	if !ok {
		return 0, false
	}
	if rest == "" {
		return 0, true
	}
	digits, ok := strings.CutPrefix(rest, "-s")
	if !ok || digits == "" || strings.TrimLeft(digits, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	return n, true
}

// resolvedPath is path with symlinks resolved, so a path that comes through
// /private on macOS matches one that doesn't; a path that can't be resolved
// is only cleaned.
func resolvedPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return filepath.Clean(path)
}

// kotoPositionRe is the shape a position must have to be passed to koto.
var kotoPositionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}$`)

// readOpenAt runs koto decisions open --at position and counts the open
// questions waiting on a person.
func readOpenAt(ctx context.Context, bin, position string) (int, error) {
	if !kotoPositionRe.MatchString(position) {
		return 0, fmt.Errorf("koto session name %q isn't one retask passes to koto", position)
	}
	secs := int(retaskQuestionCallBound / time.Second)
	if dl, ok := ctx.Deadline(); ok {
		if left := int(time.Until(dl) / time.Second); left < secs {
			secs = left
		}
	}
	if secs < 1 {
		return 0, errQuestionsLate
	}
	out, err := runKotoRead(ctx, bin, "decisions", "open", "--at", position, "--deadline-secs", strconv.Itoa(secs))
	if err != nil {
		return 0, fmt.Errorf("reading the open questions at %s: %w", position, err)
	}
	// koto's decisions open prints {"v", "at", "questions": [...]}, each
	// question carrying the recipient it waits on now (addressee) and every
	// one it has had (addressees).
	var doc struct {
		Questions *[]struct {
			Addressee  questionRecipient   `json:"addressee"`
			Addressees []questionRecipient `json:"addressees"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return 0, fmt.Errorf("the open questions at %s don't parse: %w", position, err)
	}
	// A read with no questions list isn't koto saying nothing is open.
	if doc.Questions == nil {
		return 0, fmt.Errorf("the open questions at %s carry no questions list", position)
	}
	n := 0
	for _, q := range *doc.Questions {
		person := q.Addressee.mayBePerson()
		for _, a := range q.Addressees {
			person = person || a.mayBePerson()
		}
		if person {
			n++
		}
	}
	return n, nil
}

// questionRecipient is a recipient as koto prints it: typed, with a kind of
// session, anchor or person, or untyped ("typed": false), as every
// recipient written before koto typed them reads back.
type questionRecipient struct {
	Typed *bool  `json:"typed"`
	Kind  string `json:"kind"`
}

// mayBePerson says whether the recipient is, or may be, a person: a typed
// person, or an untyped recipient, which nothing tells from one.
func (r questionRecipient) mayBePerson() bool {
	return r.Kind == "person" || (r.Typed != nil && !*r.Typed)
}

// kotoExitError is a koto call that exited non-zero: its exit code and the
// error object koto printed, when it printed one.
type kotoExitError struct {
	code int
	kind string
}

func (e *kotoExitError) Error() string {
	if e.kind != "" {
		return fmt.Sprintf("koto exited %d (%s)", e.code, e.kind)
	}
	return fmt.Sprintf("koto exited %d", e.code)
}

// isKotoNotFound reports whether err is koto's answer for a name its store
// doesn't hold: exit 2 with an invalid_decision error naming the position.
func isKotoNotFound(err error) bool {
	var ke *kotoExitError
	return errors.As(err, &ke) && ke.code == 2 && ke.kind == "invalid_decision"
}

// kotoReadDeadlineExit is the exit koto decisions open gives when its own
// deadline passes.
const kotoReadDeadlineExit = 4

// runKotoRead runs one read-only koto call, held to retaskQuestionCallBound
// and to ctx, from the temporary directory, with the variables that would
// tie the call to a Claude Code session or another workflow store removed.
// A call that passes its bound, or that koto ends with its deadline error,
// is errQuestionsLate.
func runKotoRead(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, retaskQuestionCallBound+time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = kotoReadEnv(os.Environ())
	// A killed call whose child still holds the output open isn't waited
	// on past this.
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if cctx.Err() != nil {
		return nil, errQuestionsLate
	}
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return nil, err
		}
		if ee.ExitCode() == kotoReadDeadlineExit && args[0] == "decisions" {
			return nil, errQuestionsLate
		}
		ke := &kotoExitError{code: ee.ExitCode()}
		var obj struct {
			Code string `json:"code"`
		}
		for _, b := range [][]byte{stdout.Bytes(), stderr.Bytes()} {
			if json.Unmarshal(bytes.TrimSpace(b), &obj) == nil && obj.Code != "" {
				ke.kind = obj.Code
				break
			}
		}
		return nil, ke
	}
	return stdout.Bytes(), nil
}

// kotoReadEnv is env without the variables that tie a koto call to a Claude
// Code session, a decider or another workflow directory.
func kotoReadEnv(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "CLAUDE_CODE_SESSION_ID", "KOTO_DECIDER_API_KEY", "KOTO_WORKFLOWS_DIR":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// questionRefusalReason is the text a refusal gives for a failed question
// read: what kept retask from reading, so a manager can tell it from a
// worker waiting on a person.
func questionRefusalReason(err error) string {
	var missing *questionsAnchorMissingError
	switch {
	case errors.Is(err, errQuestionsKotoMissing):
		return "couldn't read open questions: koto not found"
	case errors.Is(err, errQuestionsLate):
		return fmt.Sprintf("couldn't read open questions within %s (koto slow; retry)", retaskQuestionBound)
	case errors.As(err, &missing):
		return fmt.Sprintf("couldn't read open questions: koto holds no anchor %s for this session", missing.anchor)
	}
	return fmt.Sprintf("couldn't read open questions (%v)", err)
}

// questionsRead is the check retask makes against workspace state: the
// worker's session id and instance path, read through personQuestionsFunc.
func questionsRead(ctx context.Context, v workerView) (personQuestions, error) {
	if !workspace.ValidSessionID(v.SessionID) {
		return personQuestions{}, errors.New("not a session id")
	}
	return personQuestionsFunc(ctx, v.SessionID, v.InstancePath)
}
