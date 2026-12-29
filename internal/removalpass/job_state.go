package removalpass

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// ObservedAgentMapping reports whether a session mapping's agent is the one
// whose job state niwa reads. The pass asks its over question only of such
// sessions, since stopped is read from that job state.
func ObservedAgentMapping(name string) bool {
	ag, err := agent.ParseAgent(name)
	return err == nil && ag == agent.AgentClaude
}

// jobStateFileFor is the path of the session's job state.json, or "" when the
// session has no job entry.
func jobStateFileFor(jobsDir, sessionID string) string {
	dir := removal.JobDirFor(jobsDir, sessionID)
	if dir == "" {
		return ""
	}
	return jobEntryFile(dir)
}

// jobEntryFile is the file of the job entry in the folder dir.
func jobEntryFile(dir string) string {
	return filepath.Join(dir, "state.json")
}

// InstanceHasLiveJob reports whether any present Claude Code job is rooted
// inside instancePath -- i.e. a live session is currently working there. It is
// the reaper's mapping-INDEPENDENT liveness guard, distinct from sessionLive
// (which keys on a mapping's session_id): the backstop acts on UNMAPPED
// instances, so it has no session id to feed sessionLive, yet an unmapped
// instance can still be alive (a long-lived worker, or one whose mapping is
// absent). A dispatched worker launches with cmd.Dir == its instance
// directory, so its job-state cwd records exactly that path; this scans every
// job entry and returns true when any job's cwd equals instancePath or is
// nested under it.
//
// It exists to stop the reaper -- especially the name+TTL backstop -- from
// destroying an instance a running session lives in, which is what deleted the
// caller's own instance mid-dispatch. An empty jobsDir (HOME unresolved) or an
// unreadable jobs tree yields false: with no evidence of a live job the guard
// does not spare, so the caller falls back to its other eligibility gates
// (name, TTL, mapping) -- it never widens what is reaped, only narrows it.
//
// The guard is removal.InstanceHasLiveJob, which the removal rule's liveness
// reading applies.
func InstanceHasLiveJob(jobsDir, instancePath string) bool {
	return removal.InstanceHasLiveJob(jobsDir, instancePath)
}

// PathWithin reports whether path is at or below base; see removal.PathWithin.
func PathWithin(path, base string) bool {
	return removal.PathWithin(path, base)
}

// SessionDeleted reports whether c is a Claude Code session whose job entry
// is plainly gone: the jobs root reads, and no entry there is c's. An entry
// is c's candidate when its name is a prefix of c's id (Claude Code names job
// directories with a leading slice of the id, or the whole id); other names
// are ignored. A candidate is c's unless it decodes to another session's id,
// so one that can't be decoded is still c's, and a jobs root that can't be
// read tells nothing, so a read fault never marks a session deleted and never
// costs a keep. A Codex session, or one whose agent niwa doesn't know, is never
// deleted: niwa can't tell its deletion from idleness.
func SessionDeleted(jobsDir string, c sessionlist.Candidate) bool {
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude || jobsDir == "" {
		return false
	}
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if name == "" || !strings.HasPrefix(c.SessionID, name) {
			continue
		}
		js, ok := jobstate.Decode(filepath.Join(jobsDir, name, "state.json"))
		if !ok || js.SessionID == "" || js.SessionID == c.SessionID {
			return false
		}
		// A prefix entry that records another session's id isn't c's.
	}
	return true
}
