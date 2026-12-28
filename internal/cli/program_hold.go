package cli

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A command that removes an instance, or ends the session in it, asks whether
// a program that hosts Claude Code holds it, under the instance's lock, which
// registering a session takes too. No flag waives a hold: the program ends it,
// or a person does with niwa hold end.

// programHoldWayOut is what ends a hold. A hold that can't be read says so in
// its own reason.
const programHoldWayOut = "the program ends its hold when it is done with the session, and if the program is gone, a person ends it with niwa hold end <session>"

// programHoldFunc is removalpass.ProgramHold at the present time. A variable so
// a test can answer for it.
var programHoldFunc = func(root, instancePath, sessionID string) removalpass.KeepWhy {
	return removalpass.ProgramHold(root, instancePath, sessionID, time.Now())
}

// programHoldText is why, a hold's, with what ends it.
func programHoldText(why removalpass.KeepWhy) string {
	if why.Answer == clidoc.AnswerCouldNotCheck {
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
	why := programHoldFunc(root, instancePath, sessionID)
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(workerRefuse(verb, target, clidoc.ReasonHeldByProgram, "%s%s", programHoldText(why), after), why.Answer)
}
