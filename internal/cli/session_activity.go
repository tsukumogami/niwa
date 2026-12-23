package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Kept apart from session_facts.go so the agent naming excusal covers only
// the transcript read: one agent's harness writes the origin labels it reads.

// refreshActivityCheckpoint saves c's activity checkpoint after a writing
// command's own change: under the session's state lock it scans the
// transcript, resolves the activity and the latest unattributed turn with the
// ledger and the checkpoint already saved, and saves both when each is a time
// or none. An unknown result for either leaves the old checkpoint, since a
// checkpoint vouches for both up to its scanned size. It never fails the command: a session that isn't
// a Claude session or has no transcript is skipped, and a busy lock, an
// unreadable state file or a failed write is one warning line on stderr. A
// state file of a newer schema than this niwa writes is skipped silently.
func refreshActivityCheckpoint(ctx context.Context, c sessionlist.Candidate, stderr io.Writer) {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return
	}
	// Only a session niwa dispatch started has a state file; a watch review
	// session, or one niwa only resumed from a launch record whose mapping is
	// gone, is left untouched.
	if c.Mapping == nil || c.Mapping.Origin != workspace.MappingOriginDispatch {
		return
	}
	if c.WorkspaceRoot == "" || !workspace.ValidSessionID(c.SessionID) {
		return
	}
	err := workspace.RefreshCheckpoint(ctx, c.WorkspaceRoot, c.SessionID, "niwa activity checkpoint", func(st workspace.SessionState) (workspace.Checkpoint, bool) {
		res, ok := sessionlist.ScanSessionTranscript(c)
		if !ok {
			return workspace.Checkpoint{}, false
		}
		now := time.Now()
		a, u := sessionlist.ResolveActivity(res, now, st, true)
		cp := workspace.Checkpoint{ScannedSize: res.Size, At: now}
		if cp.LastPersonAt, ok = checkpointTime(a); !ok {
			return workspace.Checkpoint{}, false
		}
		if cp.LastUnattributedAt, ok = checkpointTime(u); !ok {
			return workspace.Checkpoint{}, false
		}
		return cp, true
	})
	// A newer niwa's state file is left alone, and the command's own write
	// already refused it and said so; a second line here would only repeat
	// it.
	if err != nil && stderr != nil && !errors.Is(err, workspace.ErrSessionStateNewer) {
		fmt.Fprintf(stderr, "niwa: warning: could not save the activity checkpoint of session %s: %v\n", c.SessionID, err)
	}
}

// checkpointTime is the time a checkpoint saves for a: its time, nil for
// none, and false for unknown, which a checkpoint can't save.
func checkpointTime(a activity.Activity) (*time.Time, bool) {
	switch a.State {
	case activity.StateAt:
		at := a.At
		return &at, true
	case activity.StateNone:
		return nil, true
	}
	return nil, false
}

// refreshActivityCheckpointByID is refreshActivityCheckpoint for a command
// that knows the session only by its id, as niwa wait does. A session id the
// workspace's records don't resolve gets no checkpoint, silently: the
// command's own result has already been decided.
func refreshActivityCheckpointByID(ctx context.Context, root, sessionID, verb string, stderr io.Writer) {
	refreshActivityCheckpointAs(ctx, root, sessionID, sessionID, verb, stderr)
}

// refreshActivityCheckpointAs is refreshActivityCheckpointByID for a session
// recorded as sessionID that runs under runningID, as one its agent resumed
// under a new id does: the records are resolved by sessionID, and the
// transcript scanned and the checkpoint saved under runningID, beside the
// ledger entries written there.
func refreshActivityCheckpointAs(ctx context.Context, root, sessionID, runningID, verb string, stderr io.Writer) {
	c, err := resolveSessionTarget(root, verb, sessionID)
	if err != nil {
		return
	}
	c.SessionID = runningID
	refreshActivityCheckpoint(ctx, c, stderr)
}

// sessionLedger is the session's ledger entries with their kinds, as the
// activity claim reads them. known is false when the state file is there and
// fails its strict read.
func sessionLedger(root, sessionID string) (entries []activity.Entry, known bool) {
	st, err := workspace.ReadSessionState(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, true
	case err != nil:
		return nil, false
	}
	return sessionlist.ActivityLedger(st), true
}

// sessionPersonTyped reports whether the turn a command run inside c at now
// runs in was typed by a person: activity.PersonTyped on c's Claude Code
// transcript, with the turns the session-state ledger claims taken out, a
// turn a resume claimed as unattributed included. A
// caller that acts on the answer holds the session's state lock, so the
// ledger can't change between this read and its write. Anything niwa can't be
// sure of is false: an agent other than Claude, a transcript that isn't there
// or can't be read, and a state file that is there but fails its strict read.
func sessionPersonTyped(c sessionlist.Candidate, now time.Time) bool {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return false
	}
	if c.InstancePath == "" {
		return false
	}
	res, err := activity.Scan(sessionlist.TranscriptPath(enginebase.HomeDir(), c.InstancePath, c.SessionID, ""), activity.MaxRead)
	if err != nil {
		return false
	}
	ledger, known := sessionLedger(c.WorkspaceRoot, c.SessionID)
	if !known {
		return false
	}
	return activity.PersonTyped(res, now, ledger...)
}
