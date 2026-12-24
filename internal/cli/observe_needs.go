package cli

import (
	"fmt"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// The act's side of the needs read (answers_needs.go): the same sources the
// pass decided from, read again before the stop and before the wake, and in
// retask's hold check.

// actDialog is one hook's fresh read of a session's dialog case: the needs
// read asked through the hook's gate, and the pending calls its transcript
// leaves open now.
type actDialog struct {
	gate       *removalpass.AnswerGate
	m          observe.Marker
	class      observe.Class
	want       observe.NeedsCase
	transcript string
}

// newActDialog is the read for one hook on the session view v. want is the
// case the pass decided on.
func newActDialog(g *removalpass.AnswerGate, m observe.Marker, v workerView, req observe.UnstickRequest) *actDialog {
	return &actDialog{
		gate:       g,
		m:          m,
		class:      req.Class,
		want:       req.Case,
		transcript: sessionlist.TranscriptPath(enginebase.HomeDir(), v.InstancePath, v.running(), v.SessionID),
	}
}

// read is the dialog's case now, and the needs read it came from.
func (d *actDialog) read() (observe.NeedsCase, observe.Needs, error) {
	n := d.gate.Needs(d.m)
	calls, err := readPendingCallsFunc(d.transcript)
	return observe.DialogCase(d.class, calls, err, n), n, err
}

// refusal refuses with the needs rows' reason word, in the pass's order: a
// case that can't be read, a case other than the one the pass decided on, a
// blocking need. nil lets the act go on.
func (d *actDialog) refusal() error {
	c, n, callsErr := d.read()
	switch {
	case c == observe.CaseUnreadable:
		return needsUnreadableRefusal(n, callsErr)
	case c != d.want:
		return &retaskHookRefusal{Reason: string(observe.WhyCaseChanged),
			Detail: fmt.Sprintf("the dialog's case was %s when the pass decided and reads %s now", caseWord(d.want), c)}
	case c == observe.CaseBlocking:
		return &retaskHookRefusal{Reason: string(observe.WhyBlockingNeed),
			Detail: "the dialog asks a need the needs read marks blocking"}
	}
	return nil
}

// needsUnreadableRefusal is the needs-unreadable refusal, naming the needs
// command and why its read, or the pending calls, couldn't be used.
func needsUnreadableRefusal(n observe.Needs, callsErr error) error {
	detail := n.Detail
	if !n.Unreadable && callsErr != nil {
		detail = "the dialog's pending calls couldn't be read"
	} else if !n.Unreadable {
		detail = "a question in the dialog couldn't be read"
	}
	return &retaskHookRefusal{Reason: string(observe.WhyNeedsUnreadable), Detail: detail,
		Answer: true, Question: observe.QuestionNeeds, Command: n.Command}
}

// caseWord is a case for a message: none for a decision made with no needs
// read connected.
func caseWord(c observe.NeedsCase) string {
	if c == "" {
		return "none"
	}
	return string(c)
}

// observerAdmitHeld is the observer's AdmitHeld for m's session. With no needs
// read connected it is today's rule: a held session on a permission prompt is
// admitted when no open call puts a question to a person, and one on a
// question dialog is refused. With a needs read connected (and not on a
// finishing wake, which reads no case), the read decides instead, asked again
// through a gate of its own at each check: a blocking need refuses with
// blocking-need, a case that can't be read refuses hold-unreadable, and
// anything else is admitted, since the needs read and not the hold says which
// dialogs stand.
func observerAdmitHeld(m observe.Marker, req observe.UnstickRequest) func([]sources.PendingCall, error) holdVerdict {
	return func(open []sources.PendingCall, readErr error) holdVerdict {
		g := newActAnswerGate(enginebase.HomeDir(), req.Finish)
		if req.Finish || !g.NeedsConnected(m.WorkspaceRoot) {
			if req.Class == observe.ClassPermissionPrompt {
				return admitNoQuestion(open, readErr)
			}
			return holdVerdict{}
		}
		switch observe.DialogCase(req.Class, open, readErr, g.Needs(m)) {
		case observe.CaseUnreadable:
			return holdVerdict{Reason: retaskHoldUnreadable}
		case observe.CaseBlocking:
			return holdVerdict{Reason: string(observe.WhyBlockingNeed)}
		}
		return holdVerdict{Admit: true}
	}
}
