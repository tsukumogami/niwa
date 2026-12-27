package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// findWorkerTranscript is launchplan.FindTranscript for the command verb
// naming arg, with its refusal as that command's own.
func findWorkerTranscript(verb, arg, home, instancePath, sessionID, jobID string) (sessiontranscript.Found, error) {
	found, err := launchplan.FindTranscript(verb, home, instancePath, sessionID, jobID)
	var refused *enginebase.Refusal
	if errors.As(err, &refused) {
		return found, workerRefuse(verb, arg, refused.Reason, "%s", refused.Detail)
	}
	return found, err
}
