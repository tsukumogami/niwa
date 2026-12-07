package cli

import (
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// Kept apart from session_facts.go so the agent naming excusal covers only
// the transcript read: one agent's harness writes the origin labels it reads.

// sessionActivity is when a person last typed in the session, read from the
// origin labels of its Claude Code transcript at the path stop and retask
// use. Only Claude sessions have labels to read: Codex, or an agent niwa
// doesn't know, reads unknown with agent-unsupported. A transcript that isn't
// there, or that the scan refuses (a symlink, a FIFO, a directory) or can't
// read, reads unknown with no-transcript, never none: none says niwa read the
// whole transcript and found no person's turn.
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
	a := activity.Resolve(res, now)
	switch a.State {
	case activity.StateAt:
		return clidoc.Activity{State: clidoc.ActivityAt, At: a.At.UTC().Format(time.RFC3339)}
	case activity.StateNone:
		return clidoc.Activity{State: clidoc.ActivityNone}
	}
	return clidoc.Activity{State: clidoc.ActivityUnknown, Reason: a.Reason}
}
