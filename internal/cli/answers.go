package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The answer gate: [session.answers.*] in the workspace configuration, asked
// about a session the observer would otherwise get moving.
//
// A workspace can point three questions at its own commands: mode, whether
// the session should be left standing, and whether a reason a command gave
// earlier has gone. Each command gets one JSON request on stdin and writes
// one JSON answer on stdout. An answer can only hold a session back, or
// release a hold a command gave earlier; it never gets a session moving that
// niwa would leave. A failed, timed-out, undecided or unreadable run, and a
// configuration that can't be read, are a can't tell: the session is left
// standing, no attempt is counted, and the next pass decides again. The mode
// command with final_say and the needs read (answers_mode.go,
// answers_needs.go) are asked before the table instead.
//
// The pass asks through a gate it builds at its start and drops at its end
// (observerAnswers), with a 30-second budget for every run in the pass. Each
// act asks again before its stop and before its wake, each time through a
// gate of its own with a 20-second budget, so nothing is shared with a pass
// the act may outlive and the wake's asks never wait on the stop's. Only a
// workspace root in the registry has its configuration read.

// The contract's document kinds.
const (
	answerRequestSchema = "niwa.session.question/v1"
	answerSchema        = "niwa.session.answer/v1"
)

const (
	// maxAnswerOutput is the most of a command's stdout read. An answer
	// longer than this can't be read.
	maxAnswerOutput = 64 << 10
	// maxAnswerReason bounds a reason or a failure's quoted line.
	maxAnswerReason = 200
	// maxAnswerCommand bounds the command a decision line names.
	maxAnswerCommand = 400
	// maxAnswerStderr bounds how much of a run's stderr is kept to find
	// a failure's last line in.
	maxAnswerStderr = 4096
)

// The answer words.
const (
	answerInteractive = "interactive"
	answerAuto        = "auto"
	answerLeave       = "leave"
	answerGo          = "go"
	answerGone        = "gone"
	answerStanding    = "standing"
	answerUndecided   = "undecided"
)

// maxOwnerList is the most identities or owners a question-owner answer may
// carry.
const maxOwnerList = 32

// maxOwnerEntry bounds one identity or owner, which a decision line carries.
const maxOwnerEntry = 200

// answerWords are the words each question takes.
var answerWords = map[string][]string{
	observe.QuestionMode:          {answerInteractive, answerAuto, observe.ModeOwnRecord, answerUndecided},
	observe.QuestionLeaveStanding: {answerLeave, answerGo, answerUndecided},
	observe.QuestionReasonGone:    {answerGone, answerStanding, answerUndecided},
	observe.QuestionOwner:         {observe.OwnerOrphaned, observe.OwnerOwned, observe.OwnerNone, observe.OwnerUndecided},
}

// detailBudgetSpent is the detail of an ask the budget couldn't fit, a
// pass's or an act's: the word table names the one detail for both.
const detailBudgetSpent = "pass budget spent"

// The budgets, variables so a test can shorten them.
var (
	answerPassBudget = 30 * time.Second
	answerActBudget  = 20 * time.Second
)

// answerGate asks one pass's or one act's questions. It loads each
// workspace's configuration at most once and holds the budget every run draws
// on. Its asks are made from one goroutine; the budget and the configuration
// cache are safe to share, since the wake pass's concurrent deliveries read
// workspace scopes through the pass's gate.
type answerGate struct {
	// home locates the workspace registry: only a root registered there has
	// its answers read.
	home   string
	budget time.Duration
	// budgetMu guards used.
	budgetMu sync.Mutex
	used     time.Duration
	// loadMu guards roots, rootsErr and configs.
	loadMu sync.Mutex
	// roots are the registry's workspace roots, read on first use, or why
	// the registry couldn't be read.
	roots    map[string]bool
	rootsErr error
	// finishOnly asks mode alone: a finishing act delivers a wake owed after
	// a stop that already ended the dialog.
	finishOnly bool
	configs    map[string]answersLoad
	// secrets are each workspace's resolved secrets, keyed by root and
	// question: resolved once per gate (one pass or one act check), on the
	// first run that lists them, out of the gate's budget.
	secrets map[string]*stepSecrets
	// own reads niwa's own mode fact and activity for a session, for the
	// asks that don't bring theirs. It is nil for a gate that makes none.
	own func(observe.Marker, time.Time) (clidoc.ModeFact, clidoc.Activity)
	// warn prints the line that names a secret that didn't resolve; never
	// a value.
	warn func(string)
	// skipped are the sessions whose asks the budget couldn't fit, in the
	// order they were skipped.
	skipped []string
}

// answersLoad is one workspace's [session.answers], or why it couldn't be
// read.
type answersLoad struct {
	cfg config.SessionAnswersConfig
	err error
	// ws is the whole workspace configuration, which a secrets list
	// resolves against; nil when none was read.
	ws *config.WorkspaceConfig
}

// newAnswerGate is the gate of a command: its warnings go to standard error,
// and it reads niwa's own facts as the commands do.
func newAnswerGate(home string, budget time.Duration) *answerGate {
	return newAnswerGateTo(home, budget, os.Stderr, func(m observe.Marker, now time.Time) (clidoc.ModeFact, clidoc.Activity) {
		return modeOwnFacts(m, now)
	})
}

// newAnswerGateTo is a gate whose warnings go to warn, and whose own is own.
func newAnswerGateTo(home string, budget time.Duration, warn io.Writer, own func(observe.Marker, time.Time) (clidoc.ModeFact, clidoc.Activity)) *answerGate {
	return &answerGate{home: home, budget: budget, own: own, configs: map[string]answersLoad{}, secrets: map[string]*stepSecrets{},
		warn: func(line string) { fmt.Fprintln(warn, line) }}
}

// answerNow is the gate's clock for the time its runs spend, a variable so a
// test can make a run cost what it likes.
var answerNow = time.Now

// remaining is how much of the gate's budget is left, never below zero. The
// wake pass's forge reads draw on the same budget as its waits reads.
func (g *answerGate) remaining() time.Duration {
	g.budgetMu.Lock()
	defer g.budgetMu.Unlock()
	if left := g.budget - g.used; left > 0 {
		return left
	}
	return 0
}

// spend draws d from the gate's budget.
func (g *answerGate) spend(d time.Duration) {
	if d > 0 {
		g.budgetMu.Lock()
		g.used += d
		g.budgetMu.Unlock()
	}
}

// registered reports whether root is the root of a workspace in the
// registry `niwa list` reads. A marker's workspace_root can name any path,
// so only a registered root's configuration is read and its commands run.
func (g *answerGate) registered(root string) (bool, error) {
	g.loadMu.Lock()
	defer g.loadMu.Unlock()
	return g.registeredLocked(root)
}

// registeredLocked is registered with loadMu held.
func (g *answerGate) registeredLocked(root string) (bool, error) {
	if g.roots == nil && g.rootsErr == nil {
		gc, err := config.LoadGlobalConfigFrom(globalConfigPathUnder(g.home))
		if err != nil {
			g.rootsErr = fmt.Errorf("the workspace registry couldn't be read: %w", err)
		} else {
			g.roots = map[string]bool{}
			for _, name := range gc.RegisteredNames() {
				if r := gc.Registry[name].Root; filepath.IsAbs(r) {
					g.roots[filepath.Clean(r)] = true
				}
			}
		}
	}
	if g.rootsErr != nil {
		return false, g.rootsErr
	}
	return filepath.IsAbs(root) && g.roots[filepath.Clean(root)], nil
}

// load reads root's [session.answers] once. A root the registry doesn't
// hold, or a workspace with no configuration file, configures no command; a
// registry that can't be read reads as a configuration that can't be read,
// so nothing acts on a session whose workspace can't be told.
func (g *answerGate) load(root string) answersLoad {
	g.loadMu.Lock()
	defer g.loadMu.Unlock()
	if l, ok := g.configs[root]; ok {
		return l
	}
	var l answersLoad
	ok, err := g.registeredLocked(root)
	if err != nil || !ok {
		l.err = err
		g.configs[root] = l
		return l
	}
	cfg, err := sessionlist.LoadWorkspaceConfig(root)
	switch {
	case err == nil:
		l.cfg, l.ws = cfg.Session.Answers, cfg
	case errors.Is(err, fs.ErrNotExist):
	default:
		l.err = err
	}
	g.configs[root] = l
	return l
}

// active reports whether asking about a session in root can do anything but
// carry on: a command is configured, or the configuration can't be read.
func (g *answerGate) active(root string) bool {
	l := g.load(root)
	return l.err != nil || l.cfg.Any()
}

// decide asks m's workspace's commands about its session standing on d, with
// the kept state st, and returns the verdict. The order is mode (unless it
// has final_say, which asks it before niwa's own mode row); then, when st
// holds a hold, reason-gone (or leave-standing, whose go reads as gone);
// otherwise leave-standing, unless a gone released this dialog already.
func (g *answerGate) decide(m observe.Marker, d observe.Dialog, st observe.UnstickState, now time.Time) observe.AnswerVerdict {
	l := g.load(m.WorkspaceRoot)
	if l.err != nil {
		return observe.AnswerVerdict{Leave: true, Reason: observe.WhyAnswersConfigUnreadable,
			Detail: scrubGateText(l.err.Error(), maxAnswerReason)}
	}
	cfg := l.cfg
	if !cfg.Any() {
		// A hold whose commands were all removed goes with them, without
		// recording a release.
		return observe.AnswerVerdict{DropHold: st.AnswerHold != nil}
	}
	var v observe.AnswerVerdict
	if cfg.Mode.Configured() && !cfg.Mode.FinalSay {
		// Without final_say the mode command is asked here, after the
		// table: its answer only holds a session back. interactive holds
		// it, auto and own-record let it go on. With final_say it was
		// asked before niwa's own mode row instead (mode).
		mode, mv := g.modeVerdict(m, &d, now, func() (clidoc.ModeFact, clidoc.Activity) { return g.own(m, now) })
		v = mv
		v.Mode = mode.Note(now)
		if mode.Fail != "" {
			return v
		}
		if mode.Mode == answerInteractive {
			return workspaceHeld(v, observe.QuestionMode, cfg.Mode, "answered interactive")
		}
	}
	if g.finishOnly {
		return v
	}
	if h := st.AnswerHold; h != nil {
		switch {
		case cfg.ReasonGone.Configured():
			word, ok := g.ask(&v, m, d, observe.QuestionReasonGone, cfg.ReasonGone, h)
			if !ok {
				return v
			}
			if word == answerGone {
				v.DropHold, v.Release = true, true
				return v
			}
			return workspaceHeld(v, observe.QuestionReasonGone, cfg.ReasonGone, h.Reason)
		case cfg.LeaveStanding.Configured():
			word, ok := g.ask(&v, m, d, observe.QuestionLeaveStanding, cfg.LeaveStanding, nil)
			if !ok {
				return v
			}
			if word == answerGo {
				v.DropHold, v.Release = true, true
				return v
			}
			return workspaceHeld(v, observe.QuestionLeaveStanding, cfg.LeaveStanding, h.Reason)
		default:
			v.DropHold = true
			return v
		}
	}
	if st.AnswerReleased != nil || !cfg.LeaveStanding.Configured() {
		return v
	}
	a, ok := g.run(&v, m, d, observe.QuestionLeaveStanding, cfg.LeaveStanding, nil)
	if !ok || a.Answer != answerLeave {
		return v
	}
	reason := scrubGateText(a.Reason, maxAnswerReason)
	v = workspaceHeld(v, observe.QuestionLeaveStanding, cfg.LeaveStanding, reason)
	v.SetHold = &observe.AnswerHold{
		Question: observe.QuestionLeaveStanding,
		Command:  answerCommandName(cfg.LeaveStanding),
		Reason:   reason,
		CallID:   d.CallID,
		Set:      now,
	}
	return v
}

// workspaceHeld is v turned into a workspace-held leave by question's command.
func workspaceHeld(v observe.AnswerVerdict, question string, c config.SessionAnswerCommand, detail string) observe.AnswerVerdict {
	v.Leave, v.Reason = true, observe.WhyWorkspaceHeld
	v.Question, v.Command, v.Detail = question, answerCommandName(c), detail
	return v
}

// answerCommandName is a command as a decision line names it.
func answerCommandName(c config.SessionAnswerCommand) string {
	return scrubGateText(strings.TrimSpace(c.Command), maxAnswerCommand)
}

// ask runs question's command and returns its answer word. ok is false when
// the run settled nothing, and v then holds the leave that says why.
func (g *answerGate) ask(v *observe.AnswerVerdict, m observe.Marker, d observe.Dialog, question string, c config.SessionAnswerCommand, hold *observe.AnswerHold) (string, bool) {
	a, ok := g.run(v, m, d, question, c, hold)
	return a.Answer, ok
}

// answerDoc is an answer as read from a command's stdout. A field left out
// is nil, so a missing echo is told apart from an empty one.
type answerDoc struct {
	Schema    *string `json:"schema"`
	Question  *string `json:"question"`
	SessionID *string `json:"session_id"`
	CallID    *string `json:"call_id"`
	Answer    string  `json:"answer"`
	Reason    string  `json:"reason"`
	// Basis and Holder are a mode answer's optional fields: why it
	// answered so, and who holds the session. Both may be left out.
	Basis  *string `json:"basis"`
	Holder *string `json:"holder"`
	// Since is a mode answer's time the session last turned auto, RFC 3339.
	// A mode command with final_say must give it with auto. It is kept raw
	// and read only under final_say, so without the key an answer of any
	// shape reads as before.
	Since json.RawMessage `json:"since"`
	// Identities and Owners are question-owner's lists: the questions whose
	// owner line has ended, for orphaned, and who owns them, for owned.
	Identities []string `json:"identities"`
	Owners     []string `json:"owners"`
}

// answerRequest is the request a dialog question's command reads on stdin.
type answerRequest struct {
	Schema        string              `json:"schema"`
	Question      string              `json:"question"`
	SessionID     string              `json:"session_id"`
	DispatchID    string              `json:"dispatch_id"`
	WorkspaceRoot string              `json:"workspace_root"`
	Instance      string              `json:"instance"`
	Dialog        answerRequestDialog `json:"dialog"`
	Hold          *answerRequestHold  `json:"hold"`
}

// ownerRequest is question-owner's request: the dialog questions' common
// fields, no dialog and no hold, and the owner object.
type ownerRequest struct {
	Schema        string             `json:"schema"`
	Question      string             `json:"question"`
	SessionID     string             `json:"session_id"`
	DispatchID    string             `json:"dispatch_id"`
	WorkspaceRoot string             `json:"workspace_root"`
	Instance      string             `json:"instance"`
	Owner         answerRequestOwner `json:"owner"`
}

// answerRequestOwner is question-owner's owner object: the parent session
// niwa found gone and when its job entry was first seen absent.
type answerRequestOwner struct {
	ParentSessionID string    `json:"parent_session_id"`
	ParentGoneSince time.Time `json:"parent_gone_since"`
}

type answerRequestDialog struct {
	Kind      string    `json:"kind"`
	CallID    string    `json:"call_id"`
	FirstSeen time.Time `json:"first_seen"`
}

type answerRequestHold struct {
	Question string `json:"question"`
	Command  string `json:"command"`
	Reason   string `json:"reason"`
}

// run runs question's command once and reads its answer. ok is true only for
// a readable answer word other than undecided; otherwise v holds the leave
// that says why. Every readable word is added to v's answers.
func (g *answerGate) run(v *observe.AnswerVerdict, m observe.Marker, d observe.Dialog, question string, c config.SessionAnswerCommand, hold *observe.AnswerHold) (answerDoc, bool) {
	return g.runRequest(v, m, question, c, func(req answerRequest) any {
		req.Dialog = answerRequestDialog{Kind: d.Kind, CallID: d.CallID, FirstSeen: d.FirstSeen.UTC()}
		if hold != nil {
			req.Hold = &answerRequestHold{Question: hold.Question, Command: hold.Command, Reason: hold.Reason}
		}
		return req
	}, d.CallID)
}

// runRequest runs question's command once with the request build makes from
// the common fields, and reads its answer, checked to echo callID unless the
// question is question-owner, whose request has no call.
func (g *answerGate) runRequest(v *observe.AnswerVerdict, m observe.Marker, question string, c config.SessionAnswerCommand, build func(answerRequest) any, callID string) (answerDoc, bool) {
	run, ok := g.exec(v, m, question, c, build)
	if !ok {
		return answerDoc{}, false
	}
	a, why := readAnswer(run.stdout, question, m.SessionID, callID, run.redact, run.secrets)
	if why != "" {
		run.fail(observe.WhyAnswerUnreadable, why)
		return answerDoc{}, false
	}
	if redact := run.redact; redact != nil {
		a.Reason = redact(a.Reason)
		for i := range a.Identities {
			a.Identities[i] = redact(a.Identities[i])
		}
		for i := range a.Owners {
			a.Owners[i] = redact(a.Owners[i])
		}
	}
	v.Answers = append(v.Answers, question+"="+a.Answer)
	if a.Answer == answerUndecided {
		run.fail(observe.WhyAnswerUndecided, "")
		return answerDoc{}, false
	}
	return a, true
}

// answerRun is one command run that exited cleanly: what it wrote on stdout,
// the redactor and secrets its output is read with, and fail, which turns v
// into the leave that says why what it wrote can't be used.
type answerRun struct {
	stdout  *capBuffer
	redact  func(string) string
	secrets *workspace.HookSecrets
	fail    func(why observe.DecisionReason, detail string)
}

// exec runs question's command once with the request build makes from the
// common fields, under the gate's budget and the command's own limits. ok is
// false when the run settled nothing (a skip for want of time, a run past its
// limit, a non-zero exit or one that couldn't start), and v then holds the
// leave that says why.
func (g *answerGate) exec(v *observe.AnswerVerdict, m observe.Marker, question string, c config.SessionAnswerCommand, build func(answerRequest) any) (answerRun, bool) {
	// A secrets list is resolved once per gate, out of its budget, and
	// every value is redacted from what niwa keeps of the run: the
	// stderr line, any detail, and the answer's reason and lists.
	var redact func(string) string
	failed := func(why observe.DecisionReason, detail string) {
		if redact != nil {
			detail = redact(detail)
		}
		v.Leave, v.Reason = true, why
		v.Question, v.Command, v.Detail = question, answerCommandName(c), detail
	}
	fail := func(why observe.DecisionReason, detail string) (answerRun, bool) {
		failed(why, detail)
		return answerRun{}, false
	}
	secrets := g.answerSecrets(m.WorkspaceRoot, question, c)
	redact = secretsRedactor(secrets)
	timeout := c.TimeoutDuration()
	if timeout > g.remaining() {
		if !slices.Contains(g.skipped, m.SessionID) {
			g.skipped = append(g.skipped, m.SessionID)
		}
		return fail(observe.WhyAnswerTimeout, detailBudgetSpent)
	}
	req := answerRequest{
		Schema:        answerRequestSchema,
		Question:      question,
		SessionID:     m.SessionID,
		DispatchID:    m.DispatchID,
		WorkspaceRoot: m.WorkspaceRoot,
		Instance:      m.Instance,
	}
	body, err := json.Marshal(build(req))
	if err != nil {
		return fail(observe.WhyAnswerFailed, "the request couldn't be written: "+err.Error())
	}

	stdout := &capBuffer{max: maxAnswerOutput}
	stderr := &tailBuffer{max: maxAnswerStderr}
	start := answerNow()
	r := runConfiguredCommand(configuredCommand{
		Dir:     m.WorkspaceRoot,
		Command: strings.TrimSpace(c.Command),
		Env:     withSecrets(answerEnv(c, question, m), secrets, c.Secrets),
		Timeout: timeout,
		Stdin:   bytes.NewReader(body),
		Stdout:  stdout,
		Stderr:  stderr,
	})
	g.spend(answerNow().Sub(start))

	var exitErr *exec.ExitError
	switch {
	case r.TimedOut:
		return fail(observe.WhyAnswerTimeout, fmt.Sprintf("timed out after %s", timeout))
	case r.Err == nil, exitedZeroHoldingPipe(r.Err):
	case errors.As(r.Err, &exitErr):
		if line := lastLine(stderr.redactedString(redact)); line != "" {
			return fail(observe.WhyAnswerFailed, scrubGateText(line, maxAnswerReason))
		}
		return fail(observe.WhyAnswerFailed, fmt.Sprintf("exited with status %d", exitErr.ExitCode()))
	default:
		return fail(observe.WhyAnswerFailed, "could not start: "+scrubGateText(redactWith(redact, r.Err.Error()), maxAnswerReason))
	}
	return answerRun{stdout: stdout, redact: redact, secrets: secrets, fail: failed}, true
}

// readAnswer reads one answer from out, checked against the request: one JSON
// object of the answer kind that echoes the question, the session and the
// call, with a word the question takes, and a reason with leave. why says
// what couldn't be read, "" when nothing. redact (nil when the command has no
// secrets) is applied to any of the answer's own text why quotes, before it's
// cut and quoted, so no part of a secret value reaches why; a mode answer's
// basis or holder that holds a secret value of 8 bytes or more is refused as
// unreadable, since both are shown and kept as given.
func readAnswer(out *capBuffer, question, sessionID, callID string, redact func(string) string, secrets *workspace.HookSecrets) (answerDoc, string) {
	if out.over {
		return answerDoc{}, "the answer is over 64 KiB"
	}
	dec := json.NewDecoder(bytes.NewReader(out.buf))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return answerDoc{}, "the answer is not a JSON object"
	}
	if _, err := dec.Token(); err != io.EOF {
		return answerDoc{}, "the answer is more than one JSON value"
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return answerDoc{}, "the answer is not a JSON object"
	}
	var a answerDoc
	if err := json.Unmarshal(raw, &a); err != nil {
		return answerDoc{}, "the answer's fields don't parse"
	}
	switch {
	case a.Schema == nil || *a.Schema != answerSchema:
		return answerDoc{}, "the answer's schema is not " + answerSchema
	case a.Question == nil || *a.Question != question:
		return answerDoc{}, "the answer doesn't echo the question"
	case a.SessionID == nil || *a.SessionID != sessionID:
		return answerDoc{}, "the answer doesn't echo the session id"
	case question != observe.QuestionOwner && (a.CallID == nil || *a.CallID != callID):
		return answerDoc{}, "the answer doesn't echo the call id"
	case !slices.Contains(answerWords[question], a.Answer):
		return answerDoc{}, fmt.Sprintf("%q is not an answer %s takes", scrubGateText(redactWith(redact, a.Answer), 40), question)
	case a.Answer == answerLeave && strings.TrimSpace(a.Reason) == "":
		return answerDoc{}, "a leave answer gives no reason"
	}
	if question == observe.QuestionMode {
		if !modeLabel(a.Basis) || !modeLabel(a.Holder) {
			return answerDoc{}, "a mode answer's basis or holder is given but isn't 1 to 64 characters from A-Z a-z 0-9 . _ : -"
		}
		if holdsSecret(secrets, a.Basis) || holdsSecret(secrets, a.Holder) {
			return answerDoc{}, "a mode answer's basis or holder holds a secret value"
		}
	}
	if question == observe.QuestionOwner {
		if why := checkOwnerLists(a); why != "" {
			return answerDoc{}, why
		}
	}
	return a, ""
}

// checkOwnerLists checks a question-owner answer's lists: orphaned names at
// least one identity, each <session id>/<decision id>, and owned at least one
// owner, each a bare name; neither list holds more than maxOwnerList.
func checkOwnerLists(a answerDoc) string {
	if len(a.Identities) > maxOwnerList || len(a.Owners) > maxOwnerList {
		return fmt.Sprintf("the answer lists more than %d identities or owners", maxOwnerList)
	}
	switch a.Answer {
	case observe.OwnerOrphaned:
		if len(a.Identities) == 0 {
			return "an orphaned answer names no question"
		}
		for _, id := range a.Identities {
			if len(id) > maxOwnerEntry {
				return "an identity is too long"
			}
			session, decision, ok := strings.Cut(id, "/")
			if !ok || !runner.BareName(session) || !runner.BareName(decision) {
				return "an identity is not <session id>/<decision id>"
			}
		}
	case observe.OwnerOwned:
		if len(a.Owners) == 0 {
			return "an owned answer names no owner"
		}
		for _, o := range a.Owners {
			if len(o) > maxOwnerEntry || !runner.BareName(o) {
				return "an owner is not a bare name"
			}
		}
	}
	return ""
}

// answerEnv is a command's whole environment: PATH from its table, HOME from
// the user database, each name the table lists that is set in niwa's
// environment, and the contract's four values. Nothing else from niwa's
// environment reaches it.
func answerEnv(c config.SessionAnswerCommand, question string, m observe.Marker) []string {
	var env []string
	seen := map[string]bool{}
	add := func(name, value string) {
		if seen[name] || strings.ContainsRune(value, 0) {
			return
		}
		seen[name] = true
		env = append(env, name+"="+value)
	}
	add("PATH", c.PathValue())
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		add("HOME", u.HomeDir)
	}
	add("NIWA_ANSWER_CONTRACT", "1")
	add("NIWA_QUESTION", question)
	add("NIWA_SESSION_ID", m.SessionID)
	add("NIWA_DISPATCH_ID", m.DispatchID)
	for _, name := range c.Env {
		if v, ok := os.LookupEnv(name); ok {
			add(name, v)
		}
	}
	return env
}

// capBuffer keeps the first max bytes written to it and notes that more came.
type capBuffer struct {
	mu   sync.Mutex
	max  int
	buf  []byte
	over bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.max - len(b.buf); room < len(p) {
		b.over = true
		if room > 0 {
			b.buf = append(b.buf, p[:room]...)
		}
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// newActAnswerGate is the gate for one of an act's hooks: its own
// configuration load and its own budget. PreStop and PreDeliver each build
// one, so a question whose timeout is the whole act budget can be asked by
// both: a shared budget would let PreStop's run starve PreDeliver's, which
// would then refuse after the stop and leave the session stopped with no
// wake. A finishing act asks mode only.
func newActAnswerGate(home string, finish bool) *answerGate {
	g := newAnswerGate(home, answerActBudget)
	g.finishOnly = finish
	return g
}

// actAnswers asks the hook's gate about m's session, with its kept state read
// from the gate's home's unstick store and never written: the act path sets
// and drops no hold, and the next pass records what the command says. It
// returns the verdict and, for a leave, the refusal that stops the act. A
// workspace with nothing configured reads no state and starts nothing.
func actAnswers(g *answerGate, m observe.Marker, req observe.UnstickRequest, now time.Time) (observe.AnswerVerdict, error) {
	if !g.active(m.WorkspaceRoot) {
		return observe.AnswerVerdict{}, nil
	}
	st, err := observe.ReadUnstickState(g.home, m.SessionID)
	if err != nil {
		return observe.AnswerVerdict{}, &retaskHookRefusal{Reason: string(observe.WhyAttemptsUnreadable), Detail: "the session's kept state couldn't be read for the workspace's answers"}
	}
	v := g.decide(m, observe.DialogFor(req.Class, req.CallID, st.FirstSeen), st, now)
	if !v.Leave {
		return v, nil
	}
	return v, &retaskHookRefusal{Reason: string(v.Reason), Detail: v.Detail, Answer: true, Question: v.Question, Command: v.Command}
}

// observerAnswers is the pass's side of the gate: a fresh gate every pass,
// and the sessions the last pass skipped for want of time, which the next
// pass decides first. The watcher calls it from the pass's goroutine only.
type observerAnswers struct {
	home string
	// log is the observer's log, where a pass's gate writes its secrets
	// warning; nil leaves the gate's default (stderr).
	log  io.Writer
	gate *answerGate
	next []string
}

// begin starts a pass's gate and returns the sessions to decide first. A
// gate that active built while the pass read its sources is replaced, so every
// pass decides on the configuration as it is when its decisions start.
func (a *observerAnswers) begin(time.Time) []string {
	a.gate = a.newGate()
	first := a.next
	a.next = nil
	return first
}

// active is Config.AnswersActive: whether m's workspace configures an answer
// command or can't be read, so the pass reads the open question's call only
// for a session the gate can ask about. It spends no budget.
func (a *observerAnswers) active(m observe.Marker) bool {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.active(m.WorkspaceRoot)
}

// end keeps the pass's skipped sessions for the next pass and drops its gate.
func (a *observerAnswers) end() {
	if a.gate != nil {
		a.next = a.gate.skipped
	}
	a.gate = nil
}

// decide is Config.Answers.
func (a *observerAnswers) decide(m observe.Marker, d observe.Dialog, st observe.UnstickState, now time.Time) observe.AnswerVerdict {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.decide(m, d, st, now)
}

// owner asks m's workspace's question-owner command about m's session, an
// idle worker whose parent is gone, and returns what it said. A workspace
// with no question_owner table reads question-owner-unconfigured and starts
// nothing; a configuration that can't be read, and a run that settles
// nothing, read as the contract's words, as for the dialog questions. It
// draws on the gate's budget like every other run.
func (g *answerGate) owner(m observe.Marker, parent string, goneSince time.Time) observe.OwnerAnswer {
	l := g.load(m.WorkspaceRoot)
	if l.err != nil {
		return observe.OwnerAnswer{Fail: observe.WhyAnswersConfigUnreadable, Detail: scrubGateText(l.err.Error(), maxAnswerReason)}
	}
	c := l.cfg.QuestionOwner
	if !c.Configured() {
		return observe.OwnerAnswer{Fail: observe.WhyQuestionOwnerUnconfigured}
	}
	var v observe.AnswerVerdict
	a, ok := g.runRequest(&v, m, observe.QuestionOwner, c, func(req answerRequest) any {
		return ownerRequest{
			Schema: req.Schema, Question: req.Question, SessionID: req.SessionID,
			DispatchID: req.DispatchID, WorkspaceRoot: req.WorkspaceRoot, Instance: req.Instance,
			Owner: answerRequestOwner{ParentSessionID: parent, ParentGoneSince: goneSince.UTC()},
		}
	}, "")
	if !ok {
		return observe.OwnerAnswer{Fail: v.Reason, Command: v.Command, Detail: v.Detail, Answers: v.Answers}
	}
	out := observe.OwnerAnswer{Answer: a.Answer, Command: answerCommandName(c), Answers: v.Answers}
	switch a.Answer {
	case observe.OwnerOrphaned:
		out.Identities = slices.Clone(a.Identities)
	case observe.OwnerOwned:
		out.Owners = slices.Clone(a.Owners)
	}
	return out
}

// owner is Config.Owner: the pass's gate asks question-owner on the pass's
// budget.
func (a *observerAnswers) owner(m observe.Marker, parent string, goneSince, _ time.Time) observe.OwnerAnswer {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.owner(m, parent, goneSince)
}

// answerSecrets resolves the secrets question's command c lists, once per
// gate for each workspace and question, as a removal step resolves its
// command's: names declared in the workspace's configuration only, from the
// same layers, bounded by the time the gate has left and charged to it. A
// name that doesn't resolve is named in one warning line; the command runs
// without it. nil when the table lists none.
func (g *answerGate) answerSecrets(root, question string, c config.SessionAnswerCommand) *workspace.HookSecrets {
	if len(c.Secrets) == 0 {
		return nil
	}
	key := root + "\x00" + question
	s := g.secrets[key]
	if s == nil {
		s = &stepSecrets{}
		g.secrets[key] = s
	}
	if !s.done {
		start := answerNow()
		s.get(root, g.load(root).ws, c.Secrets, g.remaining(), "answers "+question, g.warn)
		g.spend(answerNow().Sub(start))
	}
	return s.secrets
}

// newGate is a pass's gate, warning into the observer's log.
func (a *observerAnswers) newGate() *answerGate {
	g := newAnswerGate(a.home, answerPassBudget)
	if a.log != nil {
		log := a.log
		g.warn = func(line string) { fmt.Fprintln(log, line) }
	}
	return g
}

// redactWith is s with redact applied, or s when there's nothing to redact.
func redactWith(redact func(string) string, s string) string {
	if redact == nil {
		return s
	}
	return redact(s)
}

// minRefusedSecret is the shortest secret value a mode answer's basis or
// holder is refused for holding. A shorter one could be an ordinary label
// (lease, hand), and refusing it would refuse every answer that used it.
const minRefusedSecret = 8

// holdsSecret reports whether the optional field s holds a secret value at
// least minRefusedSecret bytes long.
func holdsSecret(secrets *workspace.HookSecrets, s *string) bool {
	return s != nil && secrets.Holds(*s, minRefusedSecret)
}
