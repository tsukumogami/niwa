package cli

import (
	"errors"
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
func sessionActivity(c sessionCandidate, now time.Time) clidoc.Activity {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAgentUnsupported}
	}
	noTranscript := clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript}
	if c.InstancePath == "" {
		return noTranscript
	}
	res, err := activity.Scan(sessionattach.TranscriptPath(userHomeDir(), c.InstancePath, c.SessionID), activity.MaxRead)
	if err != nil {
		return noTranscript
	}
	ledger, ledgerKnown := sessionLedger(c.WorkspaceRoot, c.SessionID)
	a := activity.Resolve(res, now, ledger...)
	if a.State == activity.StateAt && !ledgerKnown {
		// Without the ledger no human-labelled turn can be told from niwa's,
		// but a person's answer to a permission prompt is never niwa's: it
		// stands unless such a turn is later.
		typed := activity.Resolve(activity.Result{Turns: res.Turns, Whole: res.Whole}, now)
		answered := activity.Resolve(activity.Result{Answers: res.Answers, Whole: true}, now)
		if answered.State == activity.StateAt && (typed.State != activity.StateAt || !typed.At.After(answered.At)) {
			a = answered
		} else {
			a = activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
		}
	}
	switch a.State {
	case activity.StateAt:
		return clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		return clidoc.Activity{State: clidoc.ActivityNone}
	}
	return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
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
