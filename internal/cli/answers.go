package cli

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The budgets, variables so a test can shorten them.
var (
	answerPassBudget = 30 * time.Second
)

// newAnswerGate is the gate of a command: its warnings go to standard error,
// and it reads niwa's own facts as the commands do.
func newAnswerGate(home string, budget time.Duration) *removalpass.AnswerGate {
	return removalpass.NewAnswerGate(home, budget, os.Stderr, func(m observe.Marker, now time.Time) (clidoc.ModeFact, clidoc.Activity) {
		return modeOwnFacts(m, now)
	})
}

// newActAnswerGate is the gate for one of an act's hooks: its own
// configuration load and its own budget. PreStop and PreDeliver each build
// one, so a question whose timeout is the whole act budget can be asked by
// both: a shared budget would let PreStop's run starve PreDeliver's, which
// would then refuse after the stop and leave the session stopped with no
// wake. A finishing act asks mode only.
func newActAnswerGate(home string, finish bool) *removalpass.AnswerGate {
	g := newAnswerGate(home, removalpass.AnswerActBudget)
	g.FinishOnly = finish
	return g
}

// actAnswers asks the hook's gate about m's session, with its kept state read
// from the gate's home's unstick store and never written: the act path sets
// and drops no hold, and the next pass records what the command says. It
// returns the verdict and, for a leave, the refusal that stops the act. A
// workspace with nothing configured reads no state and starts nothing.
func actAnswers(g *removalpass.AnswerGate, m observe.Marker, req observe.UnstickRequest, now time.Time) (observe.AnswerVerdict, error) {
	if !g.Active(m.WorkspaceRoot) {
		return observe.AnswerVerdict{}, nil
	}
	st, err := observe.ReadUnstickState(g.Home, m.SessionID)
	if err != nil {
		return observe.AnswerVerdict{}, &retaskHookRefusal{Reason: string(observe.WhyAttemptsUnreadable), Detail: "the session's kept state couldn't be read for the workspace's answers"}
	}
	v := g.Decide(m, observe.DialogFor(req.Class, req.CallID, st.FirstSeen), st, now)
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
	gate *removalpass.AnswerGate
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
	return a.gate.Active(m.WorkspaceRoot)
}

// end keeps the pass's skipped sessions for the next pass and drops its gate.
func (a *observerAnswers) end() {
	if a.gate != nil {
		a.next = a.gate.Skipped
	}
	a.gate = nil
}

// decide is Config.Answers.
func (a *observerAnswers) decide(m observe.Marker, d observe.Dialog, st observe.UnstickState, now time.Time) observe.AnswerVerdict {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.Decide(m, d, st, now)
}

// owner is Config.Owner: the pass's gate asks question-owner on the pass's
// budget.
func (a *observerAnswers) owner(m observe.Marker, parent string, goneSince, _ time.Time) observe.OwnerAnswer {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.Owner(m, parent, goneSince)
}

// newGate is a pass's gate, warning into the observer's log.
func (a *observerAnswers) newGate() *removalpass.AnswerGate {
	g := newAnswerGate(a.home, answerPassBudget)
	if a.log != nil {
		log := a.log
		g.Warn = func(line string) { fmt.Fprintln(log, line) }
	}
	return g
}
