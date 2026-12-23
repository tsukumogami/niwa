package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
)

// The verdict-only mode's over answers: with [session.over] configured, the
// mode asks the over command once for each stopped unit with no valid mark
// that an acting pass would ask, under the unit's instance lock, through
// overSeam.ask. That writes no mark and removes a mark the command wrote
// during the call. An over answer's mark is not written; the unit is judged
// as if it carried it, the way the next reap would judge it. Any other
// answer judges it without one. A working unit and a marked unit aren't
// asked: the first is shown working, the second with its mark.

// verdictOver is what the verdict-only mode found of one unit's over
// question, for its entry.
type verdictOver struct {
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
	seam    *overSeam
	stopped map[string]stoppedUnit
}

// newVerdictOverStep sets up the verdict-only mode's over question for the
// workspace's stopped units.
func (a *passActor) newVerdictOverStep(stopped []stoppedUnit, deadline time.Time) *verdictOverStep {
	s := &verdictOverStep{stopped: make(map[string]stoppedUnit, len(stopped))}
	for _, u := range stopped {
		s.stopped[filepath.Clean(u.InstancePath)] = u
	}
	if a.cfg != nil && a.cfg.Session.Over.Configured() && a.env != nil {
		s.seam = newOverSeam(a.root, a.cfg.Session.Over, removal.NewLedgerStore(enginebase.HomeDir(), a.root), a.env)
		s.seam.deadline = deadline
	}
	return s
}

// verdictOverFor asks the over question for one unit a verdict-only pass
// takes, under its instance's lock, which the caller holds. unit is the
// unit as takeUnit read it: a stopped unit with a valid mark is Marked, one
// without is Stopped. An over answer whose mark could be built sets
// unit.Marked, so the rule judges the unit on that mark. It writes
// nothing.
func (a *passActor) verdictOverFor(t passUnit, unit *removal.Unit, mark removal.MarkState) *verdictOver {
	if a.vover == nil {
		return nil
	}
	if unit.Marked {
		return &verdictOver{State: clidoc.OverStateMarked, Exit: -1, Mark: mark.Mark}
	}
	if unit.Liveness != removal.LivenessStopped {
		return nil
	}
	u, ok := a.vover.stopped[filepath.Clean(t.InstancePath)]
	if !ok {
		return &verdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: "a reap wouldn't ask it: it isn't a stopped unit the reap selects"}
	}
	if held, why := removal.DispatchRetained(t.InstancePath); held {
		return &verdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: why}
	}
	if _, why, held := removal.KeepRecordHold(t.InstancePath, unit.JobDir, unit.Sessions); held {
		return &verdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: why}
	}
	if a.vover.seam == nil {
		return &verdictOver{State: clidoc.OverStateNoCommand, Answer: removal.UnitAnswerNoCommand, Exit: -1,
			Note: "the workspace has no [session.over] command"}
	}
	r := a.vover.seam.ask(a.ctx, t.InstancePath, u.Sessions)
	if r.AskedAt.IsZero() {
		return &verdictOver{State: clidoc.OverStateNotAsked, Exit: -1, Note: r.Note}
	}
	out := &verdictOver{State: clidoc.OverStateAsked, Answer: r.Answer.String(), Exit: r.Exit, Reason: r.Reason, Note: r.Note}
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
	if r.Answer == overYes && r.Mark != nil {
		out.Mark = r.Mark
		unit.Marked = true
	}
	return out
}

// verdictOverJSON is o as a niwa.verdicts/v1 over object, every string
// scrubbed.
func verdictOverJSON(o *verdictOver) *clidoc.VerdictOver {
	if o == nil {
		return nil
	}
	out := &clidoc.VerdictOver{
		State:  o.State,
		Answer: o.Answer,
		Reason: removal.ScrubEvidence(o.Reason, verdictEvidenceMax),
		Note:   removal.ScrubEvidence(o.Note, verdictEvidenceMax),
		Mark:   verdictMarkJSON(o.Mark),
	}
	if o.Exit >= 0 {
		exit := o.Exit
		out.Exit = &exit
	}
	return out
}

// verdictMarkJSON is m as the over object's mark, every string scrubbed.
func verdictMarkJSON(m *removal.Mark) *clidoc.VerdictMark {
	if m == nil {
		return nil
	}
	out := &clidoc.VerdictMark{
		Schema:          removal.ScrubEvidence(m.Schema, verdictNameMax),
		InstanceName:    removal.ScrubEvidence(m.InstanceName, verdictNameMax),
		InstanceCreated: m.InstanceCreated.UTC().Format(time.RFC3339Nano),
		MarkedAt:        m.MarkedAt.UTC().Format(time.RFC3339),
		MarkedBy: clidoc.VerdictMarkedBy{
			Niwa:   removal.ScrubEvidence(m.MarkedBy.Niwa, verdictNameMax),
			Writer: removal.ScrubEvidence(string(m.MarkedBy.Writer), verdictNameMax),
		},
		Basis: clidoc.VerdictBasis{Sessions: []string{}, Branches: []clidoc.VerdictBranch{}},
	}
	for _, s := range m.Basis.Sessions {
		out.Basis.Sessions = append(out.Basis.Sessions, removal.ScrubEvidence(s, verdictNameMax))
	}
	for _, b := range m.Basis.Branches {
		out.Basis.Branches = append(out.Basis.Branches, clidoc.VerdictBranch{
			Repo: removal.ScrubEvidence(b.Repo, verdictPathMax),
			Name: removal.ScrubEvidence(b.Name, verdictPathMax),
			Head: removal.ScrubEvidence(b.Head, verdictNameMax),
		})
	}
	return out
}

// verdictOverLines are the text lines for a unit's over question, each
// string scrubbed.
func verdictOverLines(o *verdictOver) []string {
	if o == nil {
		return nil
	}
	scrub := func(s string) string { return removal.ScrubEvidence(s, verdictEvidenceMax) }
	var lines []string
	switch o.State {
	case clidoc.OverStateAsked:
		line := "  over command: " + strings.ReplaceAll(o.Answer, "_", " ")
		if o.Exit >= 0 {
			line += fmt.Sprintf(" (exit %d)", o.Exit)
		}
		if o.Reason != "" {
			line += ": " + scrub(o.Reason)
		}
		if o.Note != "" {
			line += "; " + scrub(o.Note)
		}
		lines = append(lines, line)
		if o.Mark != nil {
			lines = append(lines, "  mark it would write: "+markSummary(o.Mark))
		} else {
			lines = append(lines, "  mark it would write: none")
		}
	case clidoc.OverStateNoCommand:
		lines = append(lines, "  over command: none configured, not asked")
	case clidoc.OverStateWorking:
		line := "  over command: not asked, its session is working"
		if o.Note != "" {
			line += " (" + scrub(o.Note) + ")"
		}
		lines = append(lines, line)
	case clidoc.OverStateMarked:
		lines = append(lines, "  over command: not asked, it carries a valid mark")
		if o.Mark != nil {
			lines = append(lines, "  mark: "+markSummary(o.Mark))
		}
	default:
		lines = append(lines, "  over command: not asked: "+scrub(o.Note))
	}
	return lines
}

// markSummary is one line naming what a mark records, every string
// scrubbed.
func markSummary(m *removal.Mark) string {
	j := verdictMarkJSON(m)
	s := fmt.Sprintf("marked at %s by %s (niwa %s)", j.MarkedAt, j.MarkedBy.Writer, j.MarkedBy.Niwa)
	if len(j.Basis.Sessions) > 0 {
		s += "; sessions " + strings.Join(j.Basis.Sessions, " ")
	}
	if len(j.Basis.Branches) > 0 {
		var bs []string
		for _, b := range j.Basis.Branches {
			bs = append(bs, b.Repo+" "+b.Name+" "+b.Head)
		}
		s += "; branches " + strings.Join(bs, ", ")
	}
	return s
}
