package sessionlist

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// JobState is the subset of ~/.claude/jobs/<id>/state.json niwa reads. The dir
// name is the session-id prefix; the full SessionID inside confirms the match.
//
// Everything here is Claude Code's own harness surface rather than a
// general-purpose reader, and its consumers are the paths that are Claude
// Code's by declaration, all but the last in internal/cli:
//   - the SessionStart guard (instance_from_hook.go) keys on Template == "bg"
//     to confirm a dispatched background worker. Ephemeral-session provisioning
//     rides that hook, and the capability is declared unavailable for every
//     agent that has no such hook.
//   - the reaper's entry-present liveness rule and `niwa watch`'s review
//     continuation, both of which read a Claude Code job entry.
//   - the worktree hooks and sweep: the WorktreeCreate hook records whether
//     the session that asked for a worktree had a job entry, and the reap's
//     worktree sweep keeps that worktree while the entry is listed.
//   - niwa sessions' current_name, the name the entry records now
//     (jobEntryName), read from the entry its exists is read from.
//
// The dispatch capture path no longer reads this file. Correlating a launched
// worker to its instance is one behavior for whichever agent was launched, so
// it moved to internal/cli's session_records.go, which is driven by the
// agent's own declaration of where its records sit and what shape they are.
//
// The reaper's liveness rule (sessionLive in internal/cli) keys on the job
// ENTRY existing, not on any field inside it, so no field here feeds liveness
// (DESIGN Decision 6). Which agents that rule applies to is decided before it
// is called, from the agent recorded on the session mapping.
//
// The type, its lenient read and the liveness rule live in internal/jobstate
// and internal/removal, where the removal rule's liveness reading uses them;
// the names here are this package's aliases and wrappers over them.
//
// state.json is an undocumented internal Claude Code file, so absent fields
// decode to their zero value and every reader fails safe on a miss.
type JobState = jobstate.State

// ObservedAgent is the agent the session watcher reads liveness for. Dispatch
// hands the watcher only sessions it launched through Claude Code's launch
// description (watchDispatchedSession in internal/cli), so every watched
// session is that agent's, read through the same liveness rule the reaper
// uses.
const ObservedAgent = string(agent.AgentClaude)

// JobEntryGone reports whether jobsDir positively lists no job entry for
// sessionID, for the worktree sweep's job-keyed rule (reap_worktrees.go in
// internal/cli). It looks where that package's readJobState looks, at each
// directory whose name is a prefix of the id, and an entry recorded for
// another session is not this one's. Unlike sessionLive it tells "gone" from
// "can't tell": a jobs directory that is unset, missing or can't be read, and
// an entry whose state can't be read, are never gone, since the worktree would
// be removed on exactly the evidence that couldn't be checked.
func JobEntryGone(jobsDir, sessionID string) bool {
	if jobsDir == "" {
		return false
	}
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == "" || len(name) > len(sessionID) || sessionID[:len(name)] != name {
			continue
		}
		js, ok := DecodeJobState(filepath.Join(jobsDir, name, "state.json"))
		if !ok || js.SessionID == "" || js.SessionID == sessionID {
			return false
		}
	}
	return true
}

// DecodeJobState reads and decodes a single job-state file. ok=false on any
// read or parse failure.
func DecodeJobState(path string) (JobState, bool) {
	return jobstate.Decode(path)
}

// JobStateOwnerUID is the uid a job-state file must belong to for the checked
// read. A package variable so tests can check the ownership refusal.
var JobStateOwnerUID = os.Getuid

// ReadJobStateFileChecked reads sessionID's job entry under jobsDir and
// refuses a file its owner or its form makes unsafe to trust. It returns the
// raw file too, for readers of fields JobState doesn't carry.
func ReadJobStateFileChecked(jobsDir, sessionID string) (JobState, []byte, error) {
	entry, err := jobstate.ReadChecked(jobsDir, sessionID, JobStateOwnerUID())
	if err != nil {
		return JobState{}, nil, err
	}
	var js JobState
	if err := json.Unmarshal(entry.Data, &js); err != nil {
		// The decoder's message can quote the file's content, so it is not
		// passed on.
		return JobState{}, nil, fmt.Errorf("%s is not a valid job state", entry.Path)
	}
	return js, entry.Data, nil
}

// jobEntryName returns the name a Claude Code session's job entry records now,
// for niwa sessions' current_name: state.json's name member, which Claude
// Code sets from the launch's --name and updates when a person renames the
// session with /rename. The entry is read through ReadJobStateFileChecked,
// since its content is data the session could have shaped. Who set the name
// (the entry's nameSource) isn't read: the word a rename leaves there hasn't
// been observed.
//
// It is "" for a session of any other agent (a Codex session keeps no such
// name) or of an agent niwa doesn't know, when jobsDir is "", when the entry is
// gone or fails the checked read, and when name is missing, not a string or
// empty. The caller cleans what it returns.
func jobEntryName(agentName, jobsDir, sessionID string) string {
	if a, err := agent.ParseAgent(agentName); err != nil || a != agent.AgentClaude || jobsDir == "" {
		return ""
	}
	_, data, err := ReadJobStateFileChecked(jobsDir, sessionID)
	if err != nil {
		return ""
	}
	var doc struct {
		Name json.RawMessage `json:"name"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return ""
	}
	var name string
	if err := json.Unmarshal(doc.Name, &name); err != nil {
		return ""
	}
	return name
}
