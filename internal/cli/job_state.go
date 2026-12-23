package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
)

// jobState is the subset of ~/.claude/jobs/<id>/state.json niwa reads. The dir
// name is the session-id prefix; the full SessionID inside confirms the match.
//
// Everything here is Claude Code's own harness surface rather than a
// general-purpose reader, and its consumers are the paths that are Claude
// Code's by declaration:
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
// it moved to session_records.go, which is driven by the agent's own
// declaration of where its records sit and what shape they are.
//
// The reaper's liveness rule (sessionLive) keys on the job ENTRY existing, not
// on any field inside it, so no field here feeds liveness (DESIGN Decision 6).
// Which agents that rule applies to is decided before it is called, from the
// agent recorded on the session mapping.
//
// The type, its lenient read and the liveness rule live in internal/jobstate
// and internal/removal, where the removal rule's liveness reading uses them;
// the names here are this package's aliases and wrappers over them.
//
// state.json is an undocumented internal Claude Code file, so absent fields
// decode to their zero value and every reader fails safe on a miss.
type jobState = jobstate.State

// defaultJobsDir returns the Claude Code jobs directory as Claude Code resolves
// it: $CLAUDE_CONFIG_DIR/jobs when the variable is set, ~/.claude/jobs
// otherwise (removal.ResolveJobsRoot). A root that can't be resolved -- no
// home directory, or a CLAUDE_CONFIG_DIR that isn't a clean absolute path --
// yields an empty string, which callers treat as "no job state" (fail safe),
// so it never aborts.
func defaultJobsDir() string {
	home, _ := os.UserHomeDir()
	return jobsDirFor(home)
}

// jobsDirFor is defaultJobsDir for a given home directory: the session
// watcher passes the home it keeps its record under, and still reads the
// jobs where Claude Code writes them when CLAUDE_CONFIG_DIR is set.
func jobsDirFor(home string) string {
	root, err := removal.ResolveJobsRoot(os.LookupEnv, home)
	if err != nil {
		return ""
	}
	return root
}

// statusRecordsDirFor is Claude Code's per-process status record directory,
// <harness home>/sessions, beside the jobs root jobsDirFor resolves: under
// CLAUDE_CONFIG_DIR when it is set, under home's .claude otherwise. It is ""
// when the jobs root can't be resolved, which the watcher reads as every
// record unreadable.
func statusRecordsDirFor(home string) string {
	root := jobsDirFor(home)
	if root == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(root), "sessions")
}

// observedAgent is the agent the session watcher reads liveness for. Dispatch
// hands the watcher only sessions it launched through Claude Code's launch
// description (watchDispatchedSession), so every watched session is that
// agent's, read through the same liveness rule the reaper uses.
const observedAgent = string(agent.AgentClaude)

// observedAgentMapping reports whether a session mapping's agent is the one
// whose job state niwa reads. The pass asks its over question only of such
// sessions, since stopped is read from that job state.
func observedAgentMapping(name string) bool {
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
	return filepath.Join(dir, "state.json")
}

// sessionLive reports whether the session identified by sessionID still exists
// as a Claude Code background session, evaluated as of now. This is the reaper's
// liveness rule (DESIGN Decision 6, R11): a session is LIVE exactly while its
// job ENTRY at <jobsDir>/<session-id>/state.json is present, and DEAD only once
// that entry is gone.
//
// Entry-present is a faithful proxy for "the session still exists in the Agent
// View" -- it covers both a running session and an idle-but-resumable one (it
// finished a task or was suspended but is still listed and re-openable). Entry-
// gone is a faithful proxy for "the developer deleted the session." Liveness
// deliberately does NOT look at the job `state`, at `firstTerminalAt`, or at an
// idle TTL: each of those is true of a live idle-but-resumable session, so
// keying on any of them would reap an instance whose session is still resumable
// (the reaped-on-completion / reaped-on-idle bug this rule fixes).
//
// A session is LIVE (returns true) when:
//   - a job-state file for the session exists and decodes, and
//   - its sessionId (when recorded) matches sessionID.
//
// It is DEAD (returns false) when the job entry is gone or the recorded
// sessionId is for a different session. An empty jobsDir (HOME unresolved)
// yields false: without a jobs dir there is no liveness evidence, so the caller
// falls back to the ephemeral-marker-only safety (it still never reaps a
// non-ephemeral instance). The `now` parameter is retained for signature
// stability with the reaper's injected clock; the entry-present rule does not
// consult it.
//
// The rule is removal.SessionListed, which the removal rule's liveness reading
// applies.
func sessionLive(jobsDir, sessionID string, now time.Time) bool {
	return removal.SessionListed(jobsDir, sessionID)
}

// instanceHasLiveJob reports whether any present Claude Code job is rooted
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
func instanceHasLiveJob(jobsDir, instancePath string) bool {
	return removal.InstanceHasLiveJob(jobsDir, instancePath)
}

// pathWithin reports whether path is at or below base; see removal.PathWithin.
func pathWithin(path, base string) bool {
	return removal.PathWithin(path, base)
}

// readJobState locates the job-state file for sessionID under jobsDir and
// decodes it, ok=false on any miss or decode failure; see jobstate.Find.
func readJobState(jobsDir, sessionID string) (jobState, bool) {
	return jobstate.Find(jobsDir, sessionID)
}

// jobEntryGone reports whether jobsDir positively lists no job entry for
// sessionID, for the worktree sweep's job-keyed rule (reap_worktrees.go). It
// looks where readJobState looks, at each directory whose name is a prefix of
// the id, and an entry recorded for another session is not this one's. Unlike
// sessionLive it tells "gone" from "can't tell": a jobs directory that is
// unset, missing or can't be read, and an entry whose state can't be read,
// are never gone, since the worktree would be removed on exactly the evidence
// that couldn't be checked.
func jobEntryGone(jobsDir, sessionID string) bool {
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
		js, ok := decodeJobState(filepath.Join(jobsDir, name, "state.json"))
		if !ok || js.SessionID == "" || js.SessionID == sessionID {
			return false
		}
	}
	return true
}

// decodeJobState reads and decodes a single job-state file. ok=false on any
// read or parse failure.
func decodeJobState(path string) (jobState, bool) {
	return jobstate.Decode(path)
}

// jobDirsOfInstance is every job directory whose session ran in the instance
// or below it, for niwa watch discard. An entry whose state can't be read
// names no directory and is passed over.
func jobDirsOfInstance(jobsRoot, instance string) []string {
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		dir := filepath.Join(jobsRoot, e.Name())
		if js, ok := decodeJobState(filepath.Join(dir, "state.json")); ok && rootedAt(js.Cwd, instance) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// jobTaskKinds is inFlight.kinds; see jobstate.TaskKinds.
type jobTaskKinds = jobstate.TaskKinds

// jobStateOwnerUID is the uid a job-state file must belong to for the checked
// read. A package variable so tests can check the ownership refusal.
var jobStateOwnerUID = os.Getuid

// readJobStateChecked is the job-state read for commands about to act on a
// session (retask, and watch's continuation). The lenient readers above stay
// as they are, because the reaper's liveness rule depends on them; this one
// treats state.json as data a compromised worker could have shaped.
//
// The checks themselves live in internal/jobstate, a leaf the session watcher
// can import without importing this package: the entry is located the way
// readJobState locates it, the job directory must be a real directory, and
// state.json is opened without following a symlink and without blocking on a
// FIFO, then must be a regular file owned by the current user, size capped,
// whose sessionId is non-empty and equals sessionID.
//
// A missing entry returns an error for which errors.Is(err, fs.ErrNotExist) is
// true; every other failure does not, so a caller can tell "the job entry is
// gone" from "the job state can't be trusted".
func readJobStateChecked(jobsDir, sessionID string) (jobState, error) {
	js, _, err := readJobStateFileChecked(jobsDir, sessionID)
	return js, err
}

// readJobStateFileChecked is readJobStateChecked returning the raw file as
// well, for readers of fields jobState doesn't carry.
func readJobStateFileChecked(jobsDir, sessionID string) (jobState, []byte, error) {
	entry, err := jobstate.ReadChecked(jobsDir, sessionID, jobStateOwnerUID())
	if err != nil {
		return jobState{}, nil, err
	}
	var js jobState
	if err := json.Unmarshal(entry.Data, &js); err != nil {
		// The decoder's message can quote the file's content, so it is not
		// passed on.
		return jobState{}, nil, fmt.Errorf("%s is not a valid job state", entry.Path)
	}
	return js, entry.Data, nil
}

// readSavedOptions returns the option argv Claude Code saved for the session
// (state.json's respawnFlags), which a flagless `claude --bg --resume` wake
// re-applies. It reads through readJobStateChecked and accepts only a flat
// array of strings; an absent or null field, or any other shape, is an error.
// The key and shape are as Claude Code 2.1.314 writes them for a dispatched
// worker (e.g. --permission-mode, --name, --settings, --model with their
// values); a change in either fails here rather than being guessed at.
//
// The saved options include the --settings document, which carries
// environment values, so no error from here includes an option's value.
func readSavedOptions(jobsDir, sessionID string) ([]string, error) {
	_, data, err := readJobStateFileChecked(jobsDir, sessionID)
	if err != nil {
		return nil, err
	}
	var doc struct {
		RespawnFlags json.RawMessage `json:"respawnFlags"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, errors.New("the job state's saved options could not be decoded")
	}
	raw := strings.TrimSpace(string(doc.RespawnFlags))
	if raw == "" || raw == "null" {
		return nil, errors.New("the job state records no saved options")
	}
	var elems []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &elems); err != nil {
		return nil, errors.New("the job state's saved options are not an array")
	}
	opts := make([]string, 0, len(elems))
	for i, e := range elems {
		trimmed := strings.TrimSpace(string(e))
		if !strings.HasPrefix(trimmed, `"`) {
			return nil, fmt.Errorf("saved option %d is not a string", i)
		}
		var s string
		if err := json.Unmarshal([]byte(trimmed), &s); err != nil {
			return nil, fmt.Errorf("saved option %d is not a string", i)
		}
		opts = append(opts, s)
	}
	return opts, nil
}

// jobEntryName returns the name a Claude Code session's job entry records now,
// for niwa sessions' current_name: state.json's name member, which Claude
// Code sets from the launch's --name and updates when a person renames the
// session with /rename. The entry is read through readJobStateFileChecked,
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
	_, data, err := readJobStateFileChecked(jobsDir, sessionID)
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

// sessionDeleted reports whether c is a Claude Code session whose job entry
// is plainly gone: the jobs root reads, and no entry there is c's. An entry
// is c's candidate when its name is a prefix of c's id (Claude Code names job
// directories with a leading slice of the id, or the whole id); other names
// are ignored. A candidate is c's unless it decodes to another session's id,
// so one that can't be decoded is still c's, and a jobs root that can't be
// read tells nothing, so a read fault never marks a session deleted and never
// costs a keep. A Codex session, or one whose agent niwa doesn't know, is never
// deleted: niwa can't tell its deletion from idleness.
func sessionDeleted(jobsDir string, c sessionCandidate) bool {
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
