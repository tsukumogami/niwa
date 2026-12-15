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
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Kept apart from session_facts.go so the agent naming excusal covers only
// the transcript read: one agent's harness writes the origin labels it reads.

// sessionActivity is when a person was last active in the session (typed a
// prompt or answered a permission prompt), read from the labels of its Claude
// Code transcript at the path stop and retask use. Only Claude sessions have labels to read: Codex, or an agent niwa
// doesn't know, reads unknown with agent-unsupported. A transcript that isn't
// there, or that the scan refuses (a symlink, a FIFO, a directory) or can't
// read, reads unknown with no-transcript, never none: none says niwa read the
// whole transcript and found no person's turn.
//
// The session-state ledger says when niwa (or an outside observer) put a
// prompt of its own into the transcript, and the turns it claims aren't a
// person's. A session with no state file has no ledger. A state file that's
// there but can't be read hides which turns were niwa's, so any turn that
// would have read as a person's reads unknown with ambiguous-claim instead,
// unless a person's permission answer is the latest activity.
//
// A transcript longer than the read whose tail holds no person's turn or
// answer reads the activity checkpoint a writing command saved, when the tail
// reaches back to it (activity.ApplyCheckpoint), and unknown with beyond-read
// otherwise.
func sessionActivity(c sessionCandidate, now time.Time) clidoc.Activity {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported}
	}
	noTranscript := clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript}
	res, ok := scanSessionTranscript(c)
	if !ok {
		return noTranscript
	}
	st, err := workspace.ReadSessionState(c.WorkspaceRoot, c.SessionID)
	known := err == nil || errors.Is(err, fs.ErrNotExist)
	a := resolveActivity(res, now, st, known)
	switch a.State {
	case activity.StateAt:
		return clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		return clidoc.Activity{State: clidoc.ActivityNone}
	}
	return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
}

// scanSessionTranscript scans c's Claude Code transcript, at the path stop and
// retask use. ok is false when c has no instance or the transcript isn't
// there or can't be read.
func scanSessionTranscript(c sessionCandidate) (activity.Result, bool) {
	if c.InstancePath == "" {
		return activity.Result{}, false
	}
	res, err := activity.Scan(sessionattach.TranscriptPath(userHomeDir(), c.InstancePath, c.SessionID), activity.MaxRead)
	if err != nil {
		return activity.Result{}, false
	}
	return res, true
}

// resolveActivity is the activity a scan shows at now, given the session's
// state st (its ledger and checkpoint). known is false when the state file is
// there and fails its strict read: st is then empty, no turn can be told from
// niwa's, and only a person's permission answer that no human-labelled turn
// follows stands.
func resolveActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool) activity.Activity {
	if !known {
		typed := activity.Resolve(activity.Result{Turns: res.Turns, Whole: res.Whole, Start: res.Start, Size: res.Size}, now)
		answered := activity.Resolve(activity.Result{Answers: res.Answers, Whole: true}, now)
		if answered.State == activity.StateAt && (typed.State != activity.StateAt || !typed.At.After(answered.At)) {
			return answered
		}
		if typed.State == activity.StateAt {
			return activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
		}
		return typed
	}
	ledger := make([]time.Time, 0, len(st.Ledger))
	for _, e := range st.Ledger {
		ledger = append(ledger, e.At)
	}
	a := activity.Resolve(res, now, ledger...)
	if cp := st.Checkpoint; cp != nil {
		a = activity.ApplyCheckpoint(a, res, &activity.Checkpoint{LastPersonAt: cp.LastPersonAt, ScannedSize: cp.ScannedSize})
	}
	return a
}

// refreshActivityCheckpoint saves c's activity checkpoint after a writing
// command's own change: under the session's state lock it scans the
// transcript, resolves the activity with the ledger and the checkpoint already
// saved, and saves the result when it is a time or none. An unknown result
// leaves the old checkpoint. It never fails the command: a session that isn't
// a Claude session or has no transcript is skipped, and a busy lock, an
// unreadable state file or a failed write is one warning line on stderr. A
// state file of a newer schema than this niwa writes is skipped silently.
func refreshActivityCheckpoint(ctx context.Context, c sessionCandidate, stderr io.Writer) {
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
		res, ok := scanSessionTranscript(c)
		if !ok {
			return workspace.Checkpoint{}, false
		}
		now := time.Now()
		a := resolveActivity(res, now, st, true)
		cp := workspace.Checkpoint{ScannedSize: res.Size, At: now}
		switch a.State {
		case activity.StateAt:
			at := a.At
			cp.LastPersonAt = &at
		case activity.StateNone:
		default:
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

// sessionLedger is the times of the session's ledger entries. known is false
// when the state file is there and fails its strict read.
func sessionLedger(root, sessionID string) (times []time.Time, known bool) {
	st, err := workspace.ReadSessionState(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, true
	case err != nil:
		return nil, false
	}
	for _, e := range st.Ledger {
		times = append(times, e.At)
	}
	return times, true
}

// sessionPersonTyped reports whether the turn a command run inside c at now
// runs in was typed by a person: activity.PersonTyped on c's Claude Code
// transcript, with the turns the session-state ledger claims taken out. A
// caller that acts on the answer holds the session's state lock, so the
// ledger can't change between this read and its write. Anything niwa can't be
// sure of is false: an agent other than Claude, a transcript that isn't there
// or can't be read, and a state file that is there but fails its strict read.
func sessionPersonTyped(c sessionCandidate, now time.Time) bool {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return false
	}
	if c.InstancePath == "" {
		return false
	}
	res, err := activity.Scan(sessionattach.TranscriptPath(userHomeDir(), c.InstancePath, c.SessionID), activity.MaxRead)
	if err != nil {
		return false
	}
	ledger, known := sessionLedger(c.WorkspaceRoot, c.SessionID)
	if !known {
		return false
	}
	return activity.PersonTyped(res, now, ledger...)
}
