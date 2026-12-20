package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// sessionTranscriptPath is the path to read the transcript of the session
// sessionID from, started at the instance at instancePath: the file
// sessiontranscript.Find accepts, the one it can't read, or, with neither,
// the path at the instance root, where the caller's own read reports it
// missing. jobID is the id the session's job state is kept under, when it
// isn't sessionID.
func sessionTranscriptPath(home, instancePath, sessionID, jobID string) string {
	return transcriptPathFor(sessiontranscript.Query{
		ClaudeDir: claudeconfig.Dir(home, os.Getenv),
		Instance:  instancePath,
		SessionID: sessionID,
		JobID:     jobID,
		Deep:      true,
	})
}

// transcriptPathFor is sessionTranscriptPath for a query the caller built.
func transcriptPathFor(q sessiontranscript.Query) string {
	found, err := sessiontranscript.Find(q)
	if err == nil {
		return found.Path
	}
	var unreadable *sessiontranscript.UnreadableError
	if errors.As(err, &unreadable) {
		return unreadable.Path
	}
	return sessionattach.TranscriptPathIn(q.ClaudeDir, q.Instance, q.SessionID)
}

// findWorkerTranscript is the transcript check retask and resume make before
// they stop or launch anything. It returns where the session's transcript is
// and the directory it has to be continued from, or the refusal:
// transcript-gone only when no acceptable transcript exists, state-unknown
// when one is there and can't be used, transcript-dir-gone when the transcript
// is whole and its directory was removed, since a session started anywhere
// else wouldn't be found and Claude Code would start another, hooks-missing
// when that directory is there without the hooks the workspace configuration
// declares (checkStartDirHooks), and dir-not-trusted when Claude Code won't
// start in it (checkStartDirTrust).
func findWorkerTranscript(verb, arg, home, instancePath, sessionID, jobID string) (sessiontranscript.Found, error) {
	found, err := sessiontranscript.Find(sessiontranscript.Query{
		ClaudeDir: claudeconfig.Dir(home, os.Getenv),
		Instance:  instancePath,
		SessionID: sessionID,
		JobID:     jobID,
		Deep:      true,
	})
	var missing *sessiontranscript.NotFoundError
	var unreadable *sessiontranscript.UnreadableError
	switch {
	case errors.As(err, &missing):
		return found, workerRefuse(verb, arg, retaskTranscriptGone, "the transcript of session %s is gone, so there is nothing to %s; %v", sessionID, verb, missing)
	case errors.As(err, &unreadable) && unreadable.AtRoot:
		// Where the wake starts is known, and Claude Code reads the file
		// itself. Not reading it costs retask the open calls' names only.
		return sessiontranscript.Found{Path: unreadable.Path, Dir: filepath.Clean(instancePath)}, nil
	case err != nil:
		return found, workerRefuse(verb, arg, retaskStateUnknown, "the transcript of session %s can't be used: %v", sessionID, err)
	case found.DirGone:
		return found, workerRefuse(verb, arg, retaskTranscriptDirGone,
			"the transcript of session %s is still there, at %s, but the directory it belongs to, %s, is gone, and Claude Code finds a session only from its own directory; put that directory back and %s again",
			sessionID, found.Path, found.Dir, verb)
	}
	if found.Dir != filepath.Clean(instancePath) {
		if err := checkStartDirHooks(instancePath, found.Dir); err != nil {
			return found, workerRefuse(verb, arg, retaskHooksMissing,
				"session %s can only be continued in %s, and niwa can't tell that the hooks the workspace configuration declares would run there: %v",
				sessionID, found.Dir, err)
		}
		if err := checkStartDirTrust(home, instancePath, found.Dir); err != nil {
			return found, workerRefuse(verb, arg, retaskDirNotTrusted,
				"session %s can only be continued in %s, and Claude Code won't start there, since its user configuration trusts neither that directory nor the repository it belongs to. niwa doesn't grant that trust by itself: %v",
				sessionID, found.Dir, err)
		}
	}
	return found, nil
}
