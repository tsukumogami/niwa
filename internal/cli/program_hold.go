package cli

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
)

// A command that removes an instance, or ends or starts the session in it, asks
// whether a program that hosts Claude Code holds it, under the instance's lock,
// which registering a session takes too. No flag waives a hold: the program ends it,
// or a person does with niwa hold end.

// programHoldWayOut is what ends a hold. A hold that can't be read says so in
// its own reason.
const programHoldWayOut = "the program ends its hold when it is done with the session, and if the program is gone, a person ends it with niwa hold end <session>"

// programHoldFunc is removalpass.ProgramHold at the present time. A variable so
// a test can answer for it.
var programHoldFunc = func(root, instancePath, sessionID string) removalpass.KeepWhy {
	return removalpass.ProgramHold(root, instancePath, sessionID, time.Now())
}

// programHoldText is why, a hold's, with what ends it. A session open in a
// process has no hold for niwa hold end to end, and its reason already names the
// process to quit.
func programHoldText(why removalpass.KeepWhy) string {
	if why.Answer == clidoc.AnswerCouldNotCheck || strings.HasPrefix(why.Reason, sessionhold.ReasonOpenElsewhere) {
		return why.Reason
	}
	return why.Reason + "; " + programHoldWayOut
}

// refuseProgramHold is the refusal of a command that would remove the instance
// at instanceDir, which a program holds, or nil when none does. undone says
// what the command left undone.
func refuseProgramHold(root, instanceDir, undone string) error {
	why := programHoldFunc(root, instanceDir, "")
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(destroyRefuse(clidoc.ReasonHeldByProgram, "%s: instance %s was kept: %s",
		undone, filepath.Base(instanceDir), programHoldText(why)), why.Answer)
}

// refuseWorkspaceHold is the refusal to remove a whole workspace a program
// holds a session in, or nil when none does.
func refuseWorkspaceHold(root string) error {
	why := removalpass.AnyProgramHold(root, time.Now())
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(destroyRefuse(clidoc.ReasonHeldByProgram, "%s: %s", destroyUndone, programHoldText(why)), why.Answer)
}

// refuseWorkerHold is refuseProgramHold for a command given a session: it
// refuses for a hold on the session too, wherever its instance is. after ends
// the sentence and may be empty.
func refuseWorkerHold(verb, target, root, instancePath, sessionID, after string) error {
	return workerHoldRefusal(verb, target, programHoldFunc(root, instancePath, sessionID), after)
}

// workerHoldRefusal is the refusal why gives a command given a session, or nil
// when why is no hold.
func workerHoldRefusal(verb, target string, why removalpass.KeepWhy, after string) error {
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(workerRefuse(verb, target, clidoc.ReasonHeldByProgram, "%s%s", programHoldText(why), after), why.Answer)
}

// refuseHeldStart is the refusal to start a session a program holds, which would
// give it a second process, or nil when none does. A session Claude Code resumed
// under a new id is asked about under both: sessionID is the recorded one, and
// runningID the one it runs under, which may be the same. An instance whose
// folder is gone is asked about too, by its path and by dispatchID, the launch
// record's. It is empty for a session with no launch record, and from a caller
// that has already refused an instance whose folder is gone.
func refuseHeldStart(verb, target, root, instancePath, dispatchID, sessionID, runningID string) error {
	err := refuseWorkerHold(verb, target, root, instancePath, sessionID, "")
	if err == nil && runningID != sessionID {
		err = refuseWorkerHold(verb, target, root, instancePath, runningID, "")
	}
	if err == nil {
		err = workerHoldRefusal(verb, target, removalpass.GoneInstanceHold(root, instancePath, dispatchID, time.Now()), "")
	}
	return err
}
