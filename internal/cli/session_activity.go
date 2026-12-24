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
//
// Beside the person's activity it reports the latest unattributed turn, one
// an outside-resume entry claimed (activity.Unattributed), as
// last_unattributed_at, or the reason it can't tell as unattributed_reason:
// the same reason as the person's when there is no transcript to read.
//
// It is lastPersonTurn in the facts document's form.
func sessionActivity(c sessionCandidate, now time.Time) clidoc.Activity {
	return activityDoc(lastPersonTurn(c, now))
}

// lastPersonTurn is scanPersonTurn without the scan, for callers that need
// only the times. sessionActivity and the removal keep's activity window read
// it.
func lastPersonTurn(c sessionCandidate, now time.Time) (person, unattributed activity.Activity) {
	person, unattributed, _ = scanPersonTurn(c, now)
	return person, unattributed
}

// scanPersonTurn is the one read of when a person last typed in session c,
// or answered a permission prompt there, at now, with the latest
// unattributed turn the same read found beside it and the scan it judged,
// which is empty when there was no transcript to read. The callers of
// lastPersonTurn, the wake pass's quiet period and wake limit, and the
// observer's facts all go through it, so none of them can disagree with
// another on what counts as a person typing. The wake pass, and the observer
// when it decides about a stopped or stalled session, also take a beyond-read
// answer as none when activity.QuietBeyondRead settles it. A turn the
// session-state ledger claims, a wake or a retask among them, is never a
// person's.
//
// An agent other than Claude reads unknown with agent-unsupported; a
// transcript that isn't there or can't be read, unknown with no-transcript;
// both for the unattributed turn too.
func scanPersonTurn(c sessionCandidate, now time.Time) (person, unattributed activity.Activity, res activity.Result) {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		u := activity.Activity{State: activity.StateUnknown, Reason: clidoc.ActivityReasonAgentUnsupported}
		return u, u, activity.Result{}
	}
	res, ok := scanSessionTranscript(c)
	if !ok {
		u := activity.Activity{State: activity.StateUnknown, Reason: clidoc.ActivityReasonNoTranscript}
		return u, u, activity.Result{}
	}
	st, err := workspace.ReadSessionState(c.WorkspaceRoot, c.SessionID)
	known := err == nil || errors.Is(err, fs.ErrNotExist)
	person, unattributed = resolveActivity(res, now, st, known)
	return person, unattributed, res
}

// activityDoc is the facts document's form of a person's activity a and the
// latest unattributed turn u.
func activityDoc(a, u activity.Activity) clidoc.Activity {
	var doc clidoc.Activity
	switch a.State {
	case activity.StateAt:
		doc = clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		doc = clidoc.Activity{State: clidoc.ActivityNone}
	default:
		doc = clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
	}
	switch u.State {
	case activity.StateAt:
		doc.LastUnattributedAt = u.At.UTC().Format(time.RFC3339)
	case activity.StateNone:
	default:
		doc.UnattributedReason = u.Reason
	}
	return doc
}

// scanSessionTranscript scans c's Claude Code transcript, at the path stop and
// retask use. ok is false when c has no instance or the transcript isn't
// there or can't be read.
func scanSessionTranscript(c sessionCandidate) (activity.Result, bool) {
	if c.InstancePath == "" {
		return activity.Result{}, false
	}
	res, err := c.transcripts.scan(sessionTranscriptPath(userHomeDir(), c.InstancePath, c.SessionID, ""))
	if err != nil {
		return activity.Result{}, false
	}
	return res, true
}

// resolveActivity is the activity a scan shows at now, given the session's
// state st (its ledger and checkpoint): the person's, and the latest
// unattributed turn's. known is false when the state file is there and fails
// its strict read: st is then empty, no turn can be told from niwa's, and
// only a person's permission answer that no human-labelled turn follows
// stands; a human-labelled turn could then be unattributed too, so the
// unattributed fact is unknown with ambiguous-claim whenever one is in reach.
//
// A complete ledger, one holding fewer of niwa's own entries than it keeps, that holds no
// outside-resume entry says no turn of the session is unattributed, however
// far back the read reached: every unattributed turn is claimed through such
// an entry.
//
// The person's activity also says how late a person may have been active in an
// entry it doesn't count (Activity.MaybeAt), a checkpoint's answer included.
func resolveActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool) (person, unattributed activity.Activity) {
	person, unattributed = countedActivity(res, now, st, known)
	person.MaybeAt = activity.MaybeNewer(res, person, now, activityLedger(st)...)
	return person, unattributed
}

// countedActivity is resolveActivity from the entries niwa can count.
func countedActivity(res activity.Result, now time.Time, st workspace.SessionState, known bool) (person, unattributed activity.Activity) {
	if !known {
		turnsOnly := res
		turnsOnly.Answers = nil
		typed := activity.Resolve(turnsOnly, now)
		answered := activity.Resolve(activity.Result{Answers: res.Answers, Whole: true}, now)
		unattributed = typed
		if typed.State == activity.StateAt {
			unattributed = activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
		}
		if answered.State == activity.StateAt && (typed.State != activity.StateAt || !typed.At.After(answered.At)) {
			return answered, unattributed
		}
		if typed.State == activity.StateAt {
			return activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}, unattributed
		}
		return typed, unattributed
	}
	ledger := activityLedger(st)
	person = activity.Resolve(res, now, ledger...)
	unattributed = activity.Unattributed(res, now, ledger...)
	if cp := st.Checkpoint; cp != nil {
		saved := &activity.Checkpoint{LastPersonAt: cp.LastPersonAt, LastUnattributedAt: cp.LastUnattributedAt, ScannedSize: cp.ScannedSize}
		person = activity.ApplyCheckpoint(person, res, saved)
		unattributed = activity.ApplyUnattributedCheckpoint(unattributed, res, saved)
	}
	if unattributed.State == activity.StateUnknown && unattributed.Reason == activity.ReasonBeyondRead &&
		workspace.NiwaLedgerEntries(st.Ledger) < workspace.MaxLedgerEntries && !hasOutsideResume(st.Ledger) && st.HookEvictedThrough == nil {
		unattributed = activity.Activity{State: activity.StateNone}
	}
	return person, unattributed
}

// activityLedger is st's ledger as the activity claim reads it, with st's
// HookEvictedThrough, when set, as an EvictedThrough entry last.
func activityLedger(st workspace.SessionState) []activity.Entry {
	entries := make([]activity.Entry, 0, len(st.Ledger)+1)
	for _, e := range st.Ledger {
		entries = append(entries, activity.Entry{
			At:            e.At,
			OutsideResume: e.Kind == workspace.LedgerKindOutsideResume,
			Deliberate:    e.Kind == workspace.LedgerKindRetask || e.Kind == workspace.LedgerKindResume,
		})
	}
	if w := st.HookEvictedThrough; w != nil {
		entries = append(entries, activity.Entry{At: *w, EvictedThrough: true})
	}
	return entries
}

// hasOutsideResume reports whether ledger holds an outside-resume entry.
func hasOutsideResume(ledger []workspace.LedgerEntry) bool {
	for _, e := range ledger {
		if e.Kind == workspace.LedgerKindOutsideResume {
			return true
		}
	}
	return false
}

// refreshActivityCheckpoint saves c's activity checkpoint after a writing
// command's own change: under the session's state lock it scans the
// transcript, resolves the activity and the latest unattributed turn with the
// ledger and the checkpoint already saved, and saves both when each is a time
// or none. An unknown result for either leaves the old checkpoint, since a
// checkpoint vouches for both up to its scanned size. It never fails the command: a session that isn't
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
		a, u := resolveActivity(res, now, st, true)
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
	return activityLedger(st), true
}

// sessionPersonTyped reports whether the turn a command run inside c at now
// runs in was typed by a person: activity.PersonTyped on c's Claude Code
// transcript, with the turns the session-state ledger claims taken out, a
// turn a resume claimed as unattributed included. A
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
	res, err := activity.Scan(sessionTranscriptPath(userHomeDir(), c.InstancePath, c.SessionID, ""), activity.MaxRead)
	if err != nil {
		return false
	}
	ledger, known := sessionLedger(c.WorkspaceRoot, c.SessionID)
	if !known {
		return false
	}
	return activity.PersonTyped(res, now, ledger...)
}
