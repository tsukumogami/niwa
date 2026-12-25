package removalpass

import (
	"errors"
	"io/fs"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// The waits read: [session.answers.waits]. The wake pass asks it about a
// dispatched session's running id, the id koto's start hook records the wait
// under, and reads what it prints with wake.ReadWaits: koto's wait show v1
// document, unchanged. It is the only way the pass reaches koto: niwa never
// runs koto for it. The command runs as every [session.answers] command does
// (AnswerGate.exec), with question waits and the common request fields.
//
// With no waits table the read answers can't tell with reason
// waitsUnconfigured, and the pass has nothing to act on.

// waitsUnconfigured is the can't-tell reason of a workspace with no waits
// table.
const waitsUnconfigured = "the workspace configures no [session.answers.waits] command"

// waitsConnected reports whether root's workspace configures a waits read. A
// configuration that can't be read configures none.
func (g *AnswerGate) WaitsConnected(root string) bool {
	l := g.Load(root)
	return l.Err == nil && l.Cfg.Waits.Configured()
}

// waits asks m's workspace's waits read about m.SessionID and returns what
// it says. A run that settles nothing (a failure, a timeout, the gate's
// budget spent) and a document that can't be read are can't tell, with the
// reason; so is a workspace whose configuration can't be read or has no
// waits table.
func (g *AnswerGate) Waits(m observe.Marker) wake.Answer {
	if !g.WaitsConnected(m.WorkspaceRoot) {
		if l := g.Load(m.WorkspaceRoot); errors.Is(l.Err, fs.ErrNotExist) {
			return wake.Answer{Kind: wake.CantTell, Reason: ScrubGateText(l.Err.Error(), maxAnswerReason)}
		} else if l.Err != nil {
			return wake.Answer{Kind: wake.CantTell, Reason: "the workspace configuration can't be read"}
		}
		return wake.Answer{Kind: wake.CantTell, Reason: waitsUnconfigured}
	}
	c := g.Load(m.WorkspaceRoot).Cfg.Waits
	var v observe.AnswerVerdict
	run, ok := g.exec(&v, m, observe.QuestionWaits, c, func(req answerRequest) any {
		// The needs request's fields are the common ones, with no dialog
		// and no hold: the same request serves the waits question.
		return needsRequest{
			Schema: req.Schema, Question: req.Question, SessionID: req.SessionID,
			DispatchID: req.DispatchID, WorkspaceRoot: req.WorkspaceRoot, Instance: req.Instance,
		}
	})
	if !ok {
		why := v.Detail
		if v.Reason == observe.WhyAnswerFailed {
			why = "failed: " + v.Detail
		}
		return wake.Answer{Kind: wake.CantTell, Reason: "the waits command " + why}
	}
	if run.stdout.Over {
		return wake.Answer{Kind: wake.CantTell, Reason: "the waits document is over 64 KiB"}
	}
	a := wake.ReadWaits(run.stdout.Buf, m.SessionID)
	if a.Reason != "" {
		a.Reason = ScrubGateText(redactWith(run.redact, a.Reason), maxAnswerReason)
	}
	return a
}
