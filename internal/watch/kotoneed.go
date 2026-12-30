package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// This file is the koto side of a review's need: the calls niwa makes on the
// review session's own koto anchor, and the strict reads of what koto prints.
// Nothing here decides when a need is raised or a wait recorded; the watch
// pass does (internal/cli/watch_need.go).

// KotoRunner runs koto with args and returns its standard output and exit
// code; err is a run that didn't finish. The caller fixes the binary and the
// environment.
type KotoRunner func(ctx context.Context, args ...string) ([]byte, int, error)

// ReviewAnchor is the koto session a review's need is raised under: the
// review session's own anchor.
func ReviewAnchor(sessionID string) string { return "anchor-" + sessionID }

// The need kinds and lanes of a review's needs.
const (
	// LaneReview is a need a finished draft raised.
	LaneReview = "review"
	// LanePrompt is a need a review's permission prompt raised.
	LanePrompt = "prompt"

	reviewNeedKind = "review"
)

// The states koto gives a raised need.
const (
	KotoNeedOpen            = "open"
	KotoNeedSettled         = "settled"
	KotoNeedSettledOnIntent = "settled-on-intent"
	KotoNeedWithdrawn       = "withdrawn"
	KotoNeedMoot            = "moot"
)

// NeedAnswered reports whether state is a need closed by an answer, which the
// review is owed. A withdrawn or moot need closed with none.
func NeedAnswered(state string) bool {
	return state == KotoNeedSettled || state == KotoNeedSettledOnIntent
}

// The limits koto 0.58.0 enforces on one wait and on one person's open needs.
const (
	MaxWaitItems       = 64
	MaxNeedsPerItem    = 64
	MaxOpenPersonNeeds = 20
)

var (
	// ErrAnchorForeign is an anchor another program opened first: its
	// observed key isn't the review's reap key.
	ErrAnchorForeign = errors.New("the review's koto anchor was opened with another observed key")
	// ErrTooManyNeeds is koto refusing one more open need for the person.
	ErrTooManyNeeds = errors.New("koto holds as many open needs for the person as it allows")
)

// KotoNeed is one need as koto decisions raised lists it.
type KotoNeed struct {
	Identity string
	Session  string
	ID       string
	Kind     string
	Question string
	State    string
	// Option and Meaning are the answer's, empty when the answer chose no
	// option or there is none.
	Option  string
	Meaning string
}

// KotoWait is the wait koto holds for an anchor.
type KotoWait struct {
	// InEffect is false when there is no wait or the last one has ended. A
	// wait whose need closed is still in effect until something ends it.
	InEffect bool
	ID       string
	// Names are the need identities the wait names, in order, each once.
	Names []string
}

// NeedClient makes the koto calls for one review's anchor.
type NeedClient struct {
	Run    KotoRunner
	Anchor string
	// ScratchDir is where the need file koto reads is written, and removed.
	ScratchDir string
}

// needIdentityPattern is a need identity: the raising koto session's id, a
// slash and the decision id.
var needIdentityPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}/[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// ValidNeedIdentity reports whether s has the shape of a koto need identity.
func ValidNeedIdentity(s string) bool { return needIdentityPattern.MatchString(s) }

// needArgPattern is a koto session name or decision id niwa passes as an
// argument.
var needArgPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// call runs koto and turns a run that didn't finish, or a non-zero exit,
// into an error naming the verb and koto's own message, cleaned and cut.
func (c NeedClient) call(ctx context.Context, what string, args ...string) ([]byte, error) {
	out, code, err := c.Run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("koto %s didn't finish: %s", what, SanitizeErrorLine(err.Error()))
	}
	if code != 0 {
		return out, &kotoExit{what: what, code: code, refusal: parseKotoRefusal(out)}
	}
	return out, nil
}

// kotoRefusal is the part of koto's error document niwa reads.
type kotoRefusal struct {
	Code  string `json:"code"`
	Field string `json:"field"`
	Error string `json:"error"`
}

type kotoExit struct {
	what    string
	code    int
	refusal kotoRefusal
}

func (e *kotoExit) Error() string {
	if e.refusal.Error == "" {
		return fmt.Sprintf("koto %s exited %d", e.what, e.code)
	}
	return fmt.Sprintf("koto %s exited %d: %s", e.what, e.code, SanitizeErrorLine(e.refusal.Error))
}

// parseKotoRefusal reads koto's two error forms: the flat one its decision
// verbs print and the one the wait verbs nest under error.
func parseKotoRefusal(out []byte) kotoRefusal {
	var flat kotoRefusal
	if json.Unmarshal(out, &flat) == nil && flat.Error != "" {
		return flat
	}
	var nested struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(out, &nested) == nil {
		return kotoRefusal{Code: nested.Error.Code, Error: nested.Error.Message}
	}
	return kotoRefusal{}
}

// Open opens the review's anchor for the Claude session sessionID with the
// review's reap key as its observed key, and checks that the anchor is the
// review's: the name koto answers with, and the observed key it holds. koto
// keeps the first writer's key and doesn't say when a later one differs, so
// the key is read back.
func (c NeedClient) Open(ctx context.Context, sessionID, reapKey, workspaceDir string) error {
	out, err := c.call(ctx, "session anchor open", "session", "anchor", "open",
		"--harness-session", sessionID, "--source", "other", "--observed-key", reapKey, "--workspace", workspaceDir)
	if err != nil {
		return err
	}
	var name string
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "anchor="); ok {
			name = v
		}
	}
	if name != c.Anchor {
		// A closed anchor is continued under another name; a wait there isn't
		// the one the wake and the needs read look at.
		return fmt.Errorf("koto answered with the anchor %q, not the review's own", SanitizeErrorLine(name))
	}
	key, err := c.call(ctx, "context get", "context", "get", c.Anchor, "koto/anchor/observed")
	if err != nil {
		return err
	}
	var marker struct {
		V   int    `json:"v"`
		Key string `json:"key"`
	}
	if json.Unmarshal(key, &marker) != nil || marker.V != 1 {
		return errors.New("the observed key koto holds for the review's anchor can't be read")
	}
	if marker.Key != reapKey {
		return ErrAnchorForeign
	}
	return nil
}

// Raised lists every need raised on the anchor, in the order koto recorded
// them.
func (c NeedClient) Raised(ctx context.Context) ([]KotoNeed, error) {
	out, err := c.call(ctx, "decisions raised", "decisions", "raised", c.Anchor, "--format", "v1")
	if err != nil {
		return nil, err
	}
	return parseRaised(out, c.Anchor)
}

func parseRaised(out []byte, anchor string) ([]KotoNeed, error) {
	var doc struct {
		V       int    `json:"v"`
		Session string `json:"session"`
		Needs   *[]struct {
			Identity string `json:"identity"`
			Session  string `json:"session"`
			ID       string `json:"id"`
			Kind     string `json:"need_kind"`
			Question string `json:"question"`
			State    string `json:"state"`
			Option   string `json:"option"`
			Meaning  string `json:"meaning"`
		} `json:"needs"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.V != 1 || doc.Session != anchor || doc.Needs == nil {
		return nil, errors.New("koto decisions raised printed no v1 document for the review's anchor")
	}
	needs := make([]KotoNeed, 0, len(*doc.Needs))
	for _, n := range *doc.Needs {
		if !ValidNeedIdentity(n.Identity) || !needArgPattern.MatchString(n.Session) || !needArgPattern.MatchString(n.ID) {
			return nil, errors.New("koto decisions raised listed a need with no usable identity")
		}
		switch n.State {
		case KotoNeedOpen, KotoNeedSettled, KotoNeedSettledOnIntent, KotoNeedWithdrawn, KotoNeedMoot:
		default:
			return nil, fmt.Errorf("koto decisions raised gave a need the state %q, which niwa doesn't know", SanitizeErrorLine(n.State))
		}
		needs = append(needs, KotoNeed{Identity: n.Identity, Session: n.Session, ID: n.ID, Kind: n.Kind,
			Question: n.Question, State: n.State, Option: n.Option, Meaning: n.Meaning})
	}
	return needs, nil
}

// Wait reads the wait koto holds for the anchor.
func (c NeedClient) Wait(ctx context.Context) (KotoWait, error) {
	out, err := c.call(ctx, "wait show", "wait", "show", c.Anchor, "--format", "v1")
	if err != nil {
		return KotoWait{}, err
	}
	return parseWait(out, c.Anchor)
}

func parseWait(out []byte, anchor string) (KotoWait, error) {
	bad := errors.New("koto wait show printed no v1 document for the review's anchor")
	var doc struct {
		V       int             `json:"v"`
		Session string          `json:"session"`
		Wait    json.RawMessage `json:"wait"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.V != 1 || doc.Session != anchor || len(doc.Wait) == 0 {
		return KotoWait{}, bad
	}
	if bytes.Equal(bytes.TrimSpace(doc.Wait), []byte("null")) {
		return KotoWait{}, nil
	}
	var w struct {
		ID      string  `json:"id"`
		EndedAt *string `json:"ended_at"`
		Items   []struct {
			Needs []string `json:"needs"`
		} `json:"items"`
	}
	if err := json.Unmarshal(doc.Wait, &w); err != nil || w.ID == "" {
		return KotoWait{}, bad
	}
	if w.EndedAt != nil {
		return KotoWait{}, nil
	}
	got := KotoWait{InEffect: true, ID: w.ID}
	seen := map[string]bool{}
	for _, it := range w.Items {
		for _, n := range it.Needs {
			if !seen[n] {
				seen[n] = true
				got.Names = append(got.Names, n)
			}
		}
	}
	return got, nil
}

// SetWait records the review's one wait, ended by niwa, with one need item
// per entry of items. koto counts an item met once every need in it is
// closed, so needs that must each wake the review go in items of their own.
// --ended-by-host has to stay: without it koto takes the wait as the session's
// own, marks it "unseen", and a reader can't tell from it whether the review is
// waiting.
func (c NeedClient) SetWait(ctx context.Context, items [][]string) error {
	if len(items) == 0 || len(items) > MaxWaitItems {
		return fmt.Errorf("%d wait items, and koto takes 1 to %d", len(items), MaxWaitItems)
	}
	type item struct {
		Kind  string   `json:"kind"`
		Needs []string `json:"needs"`
	}
	list := make([]item, 0, len(items))
	for _, needs := range items {
		if len(needs) == 0 || len(needs) > MaxNeedsPerItem {
			return fmt.Errorf("a wait item names %d needs, and koto takes 1 to %d", len(needs), MaxNeedsPerItem)
		}
		list = append(list, item{Kind: "need", Needs: needs})
	}
	arg, err := json.Marshal(list)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "wait set", "wait", "set", c.Anchor, "--ended-by-host", "niwa", "--items", string(arg))
	return err
}

// ClearWait ends the review's wait. With none in effect koto does nothing.
func (c NeedClient) ClearWait(ctx context.Context) error {
	_, err := c.call(ctx, "wait clear", "wait", "clear", c.Anchor)
	return err
}

// ReviewNeed is what a review's need says. Every field is one niwa derived:
// no title and no draft text has a field here, so none can reach the need.
type ReviewNeed struct {
	Handle        string
	Owner, Repo   string
	Number        int
	DraftedCommit string
	Digest        string // SHA-256 (hex) of the draft's bytes
}

// draftDigestPattern is a draft digest as a need and the staged record hold it.
var draftDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

var needCommitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func (n ReviewNeed) valid() error {
	switch {
	case !isSafeHandle(n.Handle), !ValidGitHubOwner(n.Owner), !ValidGitHubRepo(n.Repo), n.Number <= 0,
		!needCommitPattern.MatchString(n.DraftedCommit), !draftDigestPattern.MatchString(n.Digest):
		return errors.New("the review's handle, pull request, commit or draft digest isn't one niwa writes")
	}
	return nil
}

// Question is the need's question. It carries the draft's digest because koto
// lists a need's question and not its text, and the digest is what a pass
// matches a need raised just before a crash by.
func (n ReviewNeed) Question() string {
	return fmt.Sprintf("Is the drafted review %s of %s/%s#%d at %s ready? (sha256:%s)",
		n.Handle, n.Owner, n.Repo, n.Number, n.DraftedCommit, n.Digest)
}

// The options a review need offers.
const (
	ReviewOptionReady    = "Ready"
	ReviewOptionNotReady = "Not ready"
	ReviewOptionWrong    = "Wrong"
)

type needOption struct {
	Label   string `json:"label"`
	Meaning string `json:"meaning"`
	Reason  string `json:"reason"`
}

func reviewNeedOptions() []needOption {
	return []needOption{
		{ReviewOptionReady, "confirmed", "The draft says what the review should say."},
		{ReviewOptionNotReady, "declined", "The draft needs more work before it is used."},
		{ReviewOptionWrong, "overturned", "The draft's conclusion is wrong."},
	}
}

// Raise raises need to the person on the review's anchor and returns its
// identity. koto takes a need to a person only when it cites an undecided
// attempt on the same anchor, so that is recorded first.
func (c NeedClient) Raise(ctx context.Context, need ReviewNeed) (string, error) {
	if err := need.valid(); err != nil {
		return "", err
	}
	file, cleanup, err := c.needFile(need)
	if err != nil {
		return "", err
	}
	defer cleanup()

	attempt, err := c.record(ctx, "--kind", "judgment", "--outcome", "settled",
		"--subject", "what=whether the drafted review "+need.Handle+" is ready",
		"--subject", "result=undecided", "--by", "session")
	if err != nil {
		return "", err
	}
	raised, err := c.record(ctx, "--kind", "escalate", "--outcome", "escalated",
		"--subject", "question="+need.Question(),
		"--subject", fmt.Sprintf("text=Draft sha256:%s of %s, at commit %s.", need.Digest, need.Handle, need.DraftedCommit),
		"--subject", "recipient=person:owner",
		"--basis", c.Anchor+":"+attempt.ID, "--need-file", file, "--by", "session")
	if err != nil {
		var ke *kotoExit
		if errors.As(err, &ke) && ke.refusal.Code == "invalid_decision" && ke.refusal.Field == "subject.recipient" {
			return "", fmt.Errorf("%w (%v)", ErrTooManyNeeds, err)
		}
		return "", err
	}
	return raised.Session.ID + "/" + raised.ID, nil
}

// needFile writes the need file koto reads, in its own directory.
func (c NeedClient) needFile(need ReviewNeed) (path string, cleanup func(), err error) {
	body, err := json.Marshal(map[string]any{
		"need_kind": reviewNeedKind,
		"context":   fmt.Sprintf("niwa watch drafted a review of %s/%s#%d.", need.Owner, need.Repo, need.Number),
		"problem":   fmt.Sprintf("The draft is finished and waits for a person to read it: niwa watch draft %s prints it.", need.Handle),
		"options":   reviewNeedOptions(),
	})
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(c.ScratchDir, "need-")
	if err != nil {
		return "", nil, fmt.Errorf("creating the need file's directory: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	path = filepath.Join(dir, "need.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("writing the need file: %w", err)
	}
	return path, cleanup, nil
}

// recorded is the decision koto prints back from decisions record.
type recorded struct {
	ID      string `json:"id"`
	Session struct {
		ID string `json:"id"`
	} `json:"session"`
}

func (c NeedClient) record(ctx context.Context, args ...string) (recorded, error) {
	out, err := c.call(ctx, "decisions record", append([]string{"decisions", "record", c.Anchor}, args...)...)
	if err != nil {
		return recorded{}, err
	}
	var doc struct {
		V        int      `json:"v"`
		Decision recorded `json:"decision"`
	}
	err = json.Unmarshal(out, &doc)
	r := doc.Decision
	if err != nil || doc.V != 1 || !needArgPattern.MatchString(r.ID) || !ValidNeedIdentity(r.Session.ID+"/"+r.ID) {
		return recorded{}, errors.New("koto decisions record printed no decision id")
	}
	return r, nil
}

// Withdraw withdraws n with a fixed reason. A failure says nothing about why:
// the caller reads the need's state again, since an answer may have closed it
// first.
func (c NeedClient) Withdraw(ctx context.Context, n KotoNeed, reason string) error {
	_, err := c.call(ctx, "decisions answer", "decisions", "answer", n.Session, n.ID,
		"--in", c.Anchor, "--outcome", "withdrawn", "--reason", reason, "--by", "session")
	return err
}
