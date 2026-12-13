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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
)

// The answer gate: [session.answers.*] in the workspace configuration, asked
// about a session the observer would otherwise get moving.
//
// A workspace can point three questions at its own commands: mode, whether
// the session should be left standing, and whether a reason a command gave
// earlier has gone. Each command gets one JSON request on stdin and writes
// one JSON answer on stdout. An answer can only hold a session back, or
// release a hold a command gave earlier; it never gets a session moving that
// niwa would leave. A failed, timed-out or undecided run leaves the session
// standing; an answer or a configuration that can't be read is a can't tell.
// Either way no attempt is counted, and the next pass decides again.
//
// The pass asks through a gate it builds at its start and drops at its end
// (observerAnswers), with a 30-second budget for every run in the pass. Each
// act asks again before its stop and before its wake, through a gate of its
// own with a 20-second budget, so nothing is shared with a pass the act may
// outlive.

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

// answerWords are the words each question takes.
var answerWords = map[string][]string{
	observe.QuestionMode:          {answerInteractive, answerAuto, answerUndecided},
	observe.QuestionLeaveStanding: {answerLeave, answerGo, answerUndecided},
	observe.QuestionReasonGone:    {answerGone, answerStanding, answerUndecided},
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
// on. It is used from one goroutine.
type answerGate struct {
	budget time.Duration
	used   time.Duration
	// finishOnly asks mode alone: a finishing act delivers a wake owed after
	// a stop that already ended the dialog.
	finishOnly bool
	configs    map[string]answersLoad
	// skipped are the sessions whose asks the budget couldn't fit, in the
	// order they were skipped.
	skipped []string
}

// answersLoad is one workspace's [session.answers], or why it couldn't be
// read.
type answersLoad struct {
	cfg config.SessionAnswersConfig
	err error
}

func newAnswerGate(budget time.Duration) *answerGate {
	return &answerGate{budget: budget, configs: map[string]answersLoad{}}
}

// load reads root's [session.answers] once. A workspace with no
// configuration file configures no command.
func (g *answerGate) load(root string) answersLoad {
	if l, ok := g.configs[root]; ok {
		return l
	}
	var l answersLoad
	cfg, err := loadWorkspaceConfig(root)
	switch {
	case err == nil:
		l.cfg = cfg.Session.Answers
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
// the kept state st, and returns the verdict. The order is mode; then, when
// st holds a hold, reason-gone (or leave-standing, whose go reads as gone);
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
	if cfg.Mode.Configured() {
		word, ok := g.ask(&v, m, d, observe.QuestionMode, cfg.Mode, nil)
		if !ok {
			return v
		}
		if word == answerInteractive {
			return holdVerdict(v, observe.QuestionMode, cfg.Mode, "answered interactive")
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
			return holdVerdict(v, observe.QuestionReasonGone, cfg.ReasonGone, h.Reason)
		case cfg.LeaveStanding.Configured():
			word, ok := g.ask(&v, m, d, observe.QuestionLeaveStanding, cfg.LeaveStanding, nil)
			if !ok {
				return v
			}
			if word == answerGo {
				v.DropHold, v.Release = true, true
				return v
			}
			return holdVerdict(v, observe.QuestionLeaveStanding, cfg.LeaveStanding, h.Reason)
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
	v = holdVerdict(v, observe.QuestionLeaveStanding, cfg.LeaveStanding, reason)
	v.SetHold = &observe.AnswerHold{
		Question: observe.QuestionLeaveStanding,
		Command:  answerCommandName(cfg.LeaveStanding),
		Reason:   reason,
		CallID:   d.CallID,
		Set:      now,
	}
	return v
}

// holdVerdict is v turned into a workspace-held leave by question's command.
func holdVerdict(v observe.AnswerVerdict, question string, c config.SessionAnswerCommand, detail string) observe.AnswerVerdict {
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
}

// answerRequest is the request a command reads on stdin.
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
	fail := func(why observe.DecisionReason, detail string) (answerDoc, bool) {
		v.Leave, v.Reason = true, why
		v.Question, v.Command, v.Detail = question, answerCommandName(c), detail
		return answerDoc{}, false
	}
	timeout := c.TimeoutDuration()
	if g.used+timeout > g.budget {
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
		Dialog:        answerRequestDialog{Kind: d.Kind, CallID: d.CallID, FirstSeen: d.FirstSeen.UTC()},
	}
	if hold != nil {
		req.Hold = &answerRequestHold{Question: hold.Question, Command: hold.Command, Reason: hold.Reason}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return fail(observe.WhyAnswerFailed, "the request couldn't be written: "+err.Error())
	}

	stdout := &capBuffer{max: maxAnswerOutput}
	stderr := &tailBuffer{max: maxAnswerStderr}
	start := time.Now()
	r := runConfiguredCommand(configuredCommand{
		Dir:     m.WorkspaceRoot,
		Command: strings.TrimSpace(c.Command),
		Env:     answerEnv(c, question, m),
		Timeout: timeout,
		Stdin:   bytes.NewReader(body),
		Stdout:  stdout,
		Stderr:  stderr,
	})
	g.used += time.Since(start)

	var exitErr *exec.ExitError
	switch {
	case r.TimedOut:
		return fail(observe.WhyAnswerTimeout, fmt.Sprintf("timed out after %s", timeout))
	case r.Err == nil, exitedZeroHoldingPipe(r.Err):
	case errors.As(r.Err, &exitErr):
		if line := lastLine(stderr.String()); line != "" {
			return fail(observe.WhyAnswerFailed, scrubGateText(line, maxAnswerReason))
		}
		return fail(observe.WhyAnswerFailed, fmt.Sprintf("exited with status %d", exitErr.ExitCode()))
	default:
		return fail(observe.WhyAnswerFailed, "could not start: "+scrubGateText(r.Err.Error(), maxAnswerReason))
	}

	a, why := readAnswer(stdout, question, m.SessionID, d.CallID)
	if why != "" {
		return fail(observe.WhyAnswerUnreadable, why)
	}
	v.Answers = append(v.Answers, question+"="+a.Answer)
	if a.Answer == answerUndecided {
		return fail(observe.WhyAnswerUndecided, "")
	}
	return a, true
}

// readAnswer reads one answer from out, checked against the request: one JSON
// object of the answer kind that echoes the question, the session and the
// call, with a word the question takes, and a reason with leave. why says
// what couldn't be read, "" when nothing.
func readAnswer(out *capBuffer, question, sessionID, callID string) (answerDoc, string) {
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
	case a.CallID == nil || *a.CallID != callID:
		return answerDoc{}, "the answer doesn't echo the call id"
	case !slices.Contains(answerWords[question], a.Answer):
		return answerDoc{}, fmt.Sprintf("%q is not an answer %s takes", scrubGateText(a.Answer, 40), question)
	case a.Answer == answerLeave && strings.TrimSpace(a.Reason) == "":
		return answerDoc{}, "a leave answer gives no reason"
	}
	return a, ""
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

// newActAnswerGate is one act's gate: its own configuration load and its own
// budget, shared by the act's PreStop and PreDeliver. A finishing act asks
// mode only.
func newActAnswerGate(finish bool) *answerGate {
	g := newAnswerGate(answerActBudget)
	g.finishOnly = finish
	return g
}

// actAnswers asks the act's gate about m's session, with its kept state read
// from home's unstick store and never written: the act path sets and drops no
// hold, and the next pass records what the command says. It returns the
// verdict and, for a leave, the refusal that stops the act. A workspace with
// nothing configured reads no state and starts nothing.
func actAnswers(g *answerGate, home string, m observe.Marker, req observe.UnstickRequest, now time.Time) (observe.AnswerVerdict, error) {
	if !g.active(m.WorkspaceRoot) {
		return observe.AnswerVerdict{}, nil
	}
	st, err := observe.ReadUnstickState(home, m.SessionID)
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
	gate *answerGate
	next []string
}

// begin starts a pass's gate and returns the sessions to decide first.
func (a *observerAnswers) begin(time.Time) []string {
	a.gate = newAnswerGate(answerPassBudget)
	first := a.next
	a.next = nil
	return first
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
		a.gate = newAnswerGate(answerPassBudget)
	}
	return a.gate.decide(m, d, st, now)
}
