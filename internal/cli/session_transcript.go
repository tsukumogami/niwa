package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// findWorkerTranscript is the transcript check retask and resume make before
// they stop or launch anything (launchplan.FindTranscript), with its refusal
// as verb's own, naming arg.
func findWorkerTranscript(verb, arg, home, instancePath, sessionID, jobID string) (sessiontranscript.Found, error) {
	found, err := launchplan.FindTranscript(verb, home, instancePath, sessionID, jobID)
	var refused *enginebase.Refusal
	if errors.As(err, &refused) {
		return found, workerRefuse(verb, arg, refused.Reason, "%s", refused.Detail)
	}
	return found, err
}

// claudeNotTrusted is how Claude Code says it won't start a session in a
// directory, and claudeSavedTask how it says it kept the message the session
// was to be started with.
const (
	claudeNotTrusted = "Workspace not trusted"
	claudeSavedTask  = "Your message is saved"
)
