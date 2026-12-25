package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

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
	return statusRecordsDirBeside(root)
}

// statusRecordsDirBeside is the status record directory of the Claude Code
// home whose jobs root is jobsRoot.
func statusRecordsDirBeside(jobsRoot string) string {
	return filepath.Join(filepath.Dir(jobsRoot), "sessions")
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

// readJobState locates the job-state file for sessionID under jobsDir and
// decodes it, ok=false on any miss or decode failure; see jobstate.Find.
func readJobState(jobsDir, sessionID string) (sessionlist.JobState, bool) {
	return jobstate.Find(jobsDir, sessionID)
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
		if js, ok := sessionlist.DecodeJobState(filepath.Join(dir, "state.json")); ok && rootedAt(js.Cwd, instance) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// jobTaskKinds is inFlight.kinds; see jobstate.TaskKinds.
type jobTaskKinds = jobstate.TaskKinds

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
func readJobStateChecked(jobsDir, sessionID string) (sessionlist.JobState, error) {
	js, _, err := sessionlist.ReadJobStateFileChecked(jobsDir, sessionID)
	return js, err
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
	_, data, err := sessionlist.ReadJobStateFileChecked(jobsDir, sessionID)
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
