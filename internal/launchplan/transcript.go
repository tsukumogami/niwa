package launchplan

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// FindTranscript is the check made before a session is continued, by a
// command (verb is its word) or for a program. It returns where the session's
// transcript is and the directory it has to be continued from, or an
// *enginebase.Refusal: transcript-gone only when no acceptable transcript
// exists, state-unknown when one is there and can't be used,
// transcript-dir-gone when the transcript is whole and its directory was
// removed, since a session started anywhere else wouldn't be found and Claude
// Code would start another, hooks-missing when that directory is there without
// the hooks the workspace configuration declares (CheckStartDirHooks), and
// dir-not-trusted when Claude Code won't start in it (CheckStartDirTrust).
//
// It and NoConversation find Claude Code's folder by the process's own
// variables, as every other reader of it does. A program's have to be the same:
// its call refuses variables that differ.
func FindTranscript(verb, home, instancePath, sessionID, jobID string) (sessiontranscript.Found, error) {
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
		return found, enginebase.Refuse("transcript-gone", "the transcript of session %s is gone, so there is nothing to %s; %v", sessionID, verb, missing)
	case errors.As(err, &unreadable) && unreadable.AtRoot:
		// Where the session continues is known, and Claude Code reads the
		// file itself. Not reading it costs retask the open calls' names only.
		return sessiontranscript.Found{Path: unreadable.Path, Dir: filepath.Clean(instancePath)}, nil
	case err != nil:
		return found, enginebase.Refuse("state-unknown", "the transcript of session %s can't be used: %v", sessionID, err)
	case found.DirGone:
		return found, enginebase.Refuse("transcript-dir-gone",
			"the transcript of session %s is still there, at %s, but the directory it belongs to, %s, is gone, and Claude Code finds a session only from its own directory; put that directory back and %s again",
			sessionID, found.Path, found.Dir, verb)
	}
	if found.Dir != filepath.Clean(instancePath) {
		if err := CheckStartDirHooks(instancePath, found.Dir); err != nil {
			return found, enginebase.Refuse("hooks-missing",
				"session %s can only be continued in %s, and niwa can't tell that the hooks the workspace configuration declares would run there: %v",
				sessionID, found.Dir, err)
		}
		if err := CheckStartDirTrust(home, instancePath, found.Dir); err != nil {
			return found, enginebase.Refuse("dir-not-trusted",
				"session %s can only be continued in %s, and Claude Code won't start there, since its user configuration trusts neither that directory nor the repository it belongs to. niwa doesn't grant that trust by itself: %v",
				sessionID, found.Dir, err)
		}
	}
	return found, nil
}

// NoConversation checks that a session the caller says never ran has no
// conversation, by the lookup a removal pass makes before it drops a launch
// record. It returns an *enginebase.Refusal: session-started when there is one,
// whole or not, and state-unknown when niwa can't tell.
func NoConversation(home, instancePath, sessionID string) error {
	_, err := sessiontranscript.Find(sessiontranscript.Query{
		ClaudeDir: claudeconfig.Dir(home, os.Getenv),
		Instance:  instancePath,
		SessionID: sessionID,
		Deep:      true,
	})
	var missing *sessiontranscript.NotFoundError
	var unreadable *sessiontranscript.UnreadableError
	switch {
	case errors.As(err, &missing) && len(missing.Rejected) == 0:
		return nil
	case err == nil, errors.As(err, &unreadable) && unreadable.AtRoot:
		return enginebase.Refuse(clidoc.ReasonSessionStarted, "session %s has a conversation, so it isn't one that never started", sessionID)
	default:
		return enginebase.Refuse("state-unknown", "niwa can't tell whether session %s has a conversation: %v", sessionID, err)
	}
}
