package removalpass

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
)

// The verdict-only mode's over answers: with [session.over] configured, the
// mode asks the over command once for each stopped unit with no valid mark
// that an acting pass would ask, under the unit's instance lock, through
// OverSeam.ask. That writes no mark and removes a mark the command wrote
// during the call. An over answer's mark is not written; the unit is judged
// as if it carried it, the way the next reap would judge it. Any other
// answer judges it without one. A working unit and a marked unit aren't
// asked: the first is shown working, the second with its mark.

// VerdictOver is what the verdict-only mode found of one unit's over
// question, for its entry.
type VerdictOver struct {
	// State is one of clidoc's over states.
	State string
	// Answer is the over command's answer (the unit record's answer
	// words), no_command for a workspace with none, or empty.
	Answer string
	// Exit is the command's exit status, -1 when it has none.
	Exit int
	// Reason is the command's own line; Note niwa's word.
	Reason string
	Note   string
	// Mark is the mark an over answer would write, or a marked unit's
	// own.
	Mark *removal.Mark
}

// verdictOverStep is a verdict-only pass's over question: the seam (nil
// when the workspace has no [session.over] command) and the stopped units
// an acting pass would ask, by instance path.
type verdictOverStep struct {
	seam    *OverSeam
	stopped map[string]stoppedUnit
}

// newVerdictOverStep sets up the verdict-only mode's over question for the
// workspace's stopped units.
func (a *PassActor) newVerdictOverStep(stopped []stoppedUnit, deadline time.Time) *verdictOverStep {
	s := &verdictOverStep{stopped: make(map[string]stoppedUnit, len(stopped))}
	for _, u := range stopped {
		s.stopped[filepath.Clean(u.InstancePath)] = u
	}
	if a.Cfg != nil && a.Cfg.Session.Over.Configured() && a.env != nil {
		s.seam = newOverSeam(a.Root, a.Cfg.Session.Over, removal.NewLedgerStore(enginebase.HomeDir(), a.Root), a.env)
		s.seam.Deadline = deadline
	}
	return s
}

// verdictOverFor asks the over question for one unit a verdict-only pass
// takes, under its instance's lock, which the caller holds. unit is the
// unit as takeUnit read it: a stopped unit with a valid mark is Marked, one
// without is Stopped. An over answer whose mark could be built sets
// unit.Marked, so the rule judges the unit on that mark. It writes
// nothing.
func (a *PassActor) verdictOverFor(t PassUnit, unit *removal.Unit, mark removal.MarkState) *VerdictOver {
	if a.vover == nil {
		return nil
	}
	if unit.Marked {
		return &VerdictOver{State: clidoc.OverStateMarked, Exit: -1, Mark: mark.Mark}
	}
	if unit.Liveness != removal.LivenessStopped {
		return nil
	}
	if _, ok := a.vover.stopped[filepath.Clean(t.InstancePath)]; !ok {
		return &VerdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: "a reap wouldn't ask it: it isn't a stopped unit the reap selects"}
	}
	if held, why := removal.DispatchRetained(t.InstancePath); held {
		return &VerdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: why}
	}
	if _, why, held := removal.KeepRecordHold(t.InstancePath, unit.JobDir, unit.Sessions); held {
		return &VerdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: why}
	}
	if a.vover.seam == nil {
		return &VerdictOver{State: clidoc.OverStateNoCommand, Answer: removal.UnitAnswerNoCommand, Exit: -1,
			Note: "the workspace has no [session.over] command"}
	}
	ids, why := a.commandSessionIDs(t.InstancePath)
	if why.Reason != "" {
		return &VerdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: why.Reason}
	}
	slices.Sort(ids)
	r := a.vover.seam.Ask(a.Ctx, t.InstancePath, ids)
	if r.AskedAt.IsZero() {
		return &VerdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: r.Note}
	}
	out := &VerdictOver{State: clidoc.OverStateAsked, Answer: r.Answer.String(), Exit: r.Exit, Reason: r.Reason, Note: r.Note}
	if r.MarkErr != "" {
		out.Note = r.MarkErr
	}
	if r.RemovedMark {
		const removed = "a mark the command wrote during the call was removed"
		if out.Note != "" {
			out.Note += "; " + removed
		} else {
			out.Note = removed
		}
	}
	if r.Answer == OverYes && r.Mark != nil {
		out.Mark = r.Mark
		unit.Marked = true
	}
	return out
}

// verdictOverJSON is o as a niwa.verdicts/v1 over object, every string
// scrubbed.
func verdictOverJSON(o *VerdictOver) *clidoc.VerdictOver {
	if o == nil {
		return nil
	}
	out := &clidoc.VerdictOver{
		State:  o.State,
		Answer: o.Answer,
		Reason: removal.ScrubEvidence(o.Reason, VerdictEvidenceMax),
		Note:   removal.ScrubEvidence(o.Note, VerdictEvidenceMax),
		Mark:   VerdictMarkJSON(o.Mark),
	}
	if o.Exit >= 0 {
		exit := o.Exit
		out.Exit = &exit
	}
	return out
}

// VerdictMarkJSON is m as the over object's mark, every string scrubbed.
func VerdictMarkJSON(m *removal.Mark) *clidoc.VerdictMark {
	if m == nil {
		return nil
	}
	out := &clidoc.VerdictMark{
		Schema:          removal.ScrubEvidence(m.Schema, VerdictNameMax),
		InstanceName:    removal.ScrubEvidence(m.InstanceName, VerdictNameMax),
		InstanceCreated: m.InstanceCreated.UTC().Format(time.RFC3339Nano),
		MarkedAt:        m.MarkedAt.UTC().Format(time.RFC3339),
		MarkedBy: clidoc.VerdictMarkedBy{
			Niwa:   removal.ScrubEvidence(m.MarkedBy.Niwa, VerdictNameMax),
			Writer: removal.ScrubEvidence(string(m.MarkedBy.Writer), VerdictNameMax),
		},
		Basis: clidoc.VerdictBasis{Sessions: []string{}, Branches: []clidoc.VerdictBranch{}},
	}
	for _, s := range m.Basis.Sessions {
		out.Basis.Sessions = append(out.Basis.Sessions, removal.ScrubEvidence(s, VerdictNameMax))
	}
	for _, b := range m.Basis.Branches {
		out.Basis.Branches = append(out.Basis.Branches, clidoc.VerdictBranch{
			Repo: removal.ScrubEvidence(b.Repo, VerdictPathMax),
			Name: removal.ScrubEvidence(b.Name, VerdictPathMax),
			Head: removal.ScrubEvidence(b.Head, VerdictNameMax),
		})
	}
	return out
}
