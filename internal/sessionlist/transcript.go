package sessionlist

import (
	"errors"
	"os"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// TranscriptPath is the path to read the transcript of the session
// sessionID from, started at the instance at instancePath: the file
// sessiontranscript.Find accepts, the one it can't read, or, with neither,
// the path at the instance root, where the caller's own read reports it
// missing. jobID is the id the session's job state is kept under, when it
// isn't sessionID.
func TranscriptPath(home, instancePath, sessionID, jobID string) string {
	return TranscriptPathFor(sessiontranscript.Query{
		ClaudeDir: claudeconfig.Dir(home, os.Getenv),
		Instance:  instancePath,
		SessionID: sessionID,
		JobID:     jobID,
		Deep:      true,
	})
}

// TranscriptPathFor is TranscriptPath for a query the caller built.
func TranscriptPathFor(q sessiontranscript.Query) string {
	found, err := sessiontranscript.Find(q)
	if err == nil {
		return found.Path
	}
	var unreadable *sessiontranscript.UnreadableError
	if errors.As(err, &unreadable) {
		return unreadable.Path
	}
	return claudeconfig.TranscriptPath(q.ClaudeDir, q.Instance, q.SessionID)
}
