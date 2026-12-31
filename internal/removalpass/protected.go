package removalpass

import (
	"errors"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ProtectedWhy is why the workspace's list of protected instances keeps the
// instance at dir, or the zero value. The answer is held for an entry and
// could-not-check when niwa can't tell whether the list names the instance. The
// caller holds the instance's lock and asks before it asks or removes anything
// else.
func ProtectedWhy(root, dir string) KeepWhy {
	return protectedKeep(workspace.CheckProtected(root, dir))
}

// protectedKeep is the keep a refusal of the list gives.
func protectedKeep(err error) KeepWhy {
	if err == nil {
		return KeepWhy{}
	}
	return KeepWhy{Reason: err.Error(), Answer: ProtectedAnswer(err)}
}

// keepProtected keeps a unit the list names, whose lock the caller holds: its
// earlier removal isn't finished, no command is asked about it, and nothing
// recorded about it goes. An acting pass still trims its idle build trees, as it
// does for any unit that stays, and the workspace's pre-removal command is asked
// about each tree alone.
func (a *PassActor) keepProtected(t PassUnit, out unitTake, why KeepWhy) unitTake {
	name, check := out.Outcome.Name, holdCheck(why)
	out.Outcome.Kind, out.Outcome.Reason, out.Outcome.ReasonClass = OutcomeKept, why.Reason, why.Answer
	out.kept = []KeptUnit{{Name: name, Reason: why.Reason, Class: why.Answer}}
	if a.verdictOnly {
		out.judged = &UnitVerdict{Name: name, Reached: true, Verdict: removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{check}}}
		return out
	}
	unit := removal.Unit{Name: name, InstancePath: t.InstancePath, SessionID: t.SessionID, Kept: &check}
	switch {
	case t.never != "":
		return out
	case t.backstop:
		unit.Liveness, unit.LivenessReason = GuardLiveness(a.JobsDir, t.InstancePath, time.Now(), a.Grace)
	default:
		unit.Liveness, unit.LivenessReason = StoppedLiveness(a.Root, t.ReapTarget, a.JobsDir, time.Now(), a.Grace)
	}
	out.trimmed = a.trimKeptUnit(unit)
	return out
}

// ProtectedAnswer is the removal answer of a refusal of the list.
func ProtectedAnswer(err error) string {
	var kept *protect.Kept
	if errors.As(err, &kept) && kept.Entry != nil {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}
