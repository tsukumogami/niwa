package callerplace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Placing a session dispatched before caller keys.
//
// niwa dispatch has minted a caller key for every worker since 2026-12-11. A
// manager dispatched before then carries none, so Place leaves it an agent
// niwa can't identify, and commands that act only inside the caller's own
// dispatch subtree refuse it. Its records already name it, though: the
// session mapping dispatch wrote (origin dispatch, a dispatch id, no key
// hash) and the launch record for that dispatch, which names the same Claude
// session. What it lacks is a way to say which of them is calling.
//
// Claude Code writes a record for each of its processes,
// <config dir>/sessions/<pid>.json, holding the session id that process
// runs. The nearest claude process above niwa is the session that ran the
// command, so its record names the caller's session.
//
// Trust limit: that record is a file the caller's own user can write, as is
// every record niwa itself keeps. An agent that rewrites it, or plants one
// for a pid it controls, can claim any keyless dispatched session in the
// workspace, and with it that session's dispatch subtree. A caller key can't
// be forged that way, which is why this is a fallback for keyless sessions
// only: a session whose mapping holds a key hash is placed by its key alone,
// never by a record, and PlaceWithSessionRecord is used only by the commands
// that stop or remove a caller's own workers.

// MaxSessionRecordBytes bounds the read. Real records are a few hundred
// bytes.
const MaxSessionRecordBytes = 64 << 10

// EvidenceSessionRecordPrefix starts the evidence of a caller placed by its
// Claude Code session record; the process id follows.
const EvidenceSessionRecordPrefix = "Claude Code session record of process "

// Seams PlaceWithSessionRecord reads through. Tests replace them through
// StubSessionRecord.
var (
	// agentProcess is the pid of the nearest claude process above niwa.
	agentProcess = func() (int, bool) {
		return nearestAgentProcess(os.Getpid(), walkReader(), "claude")
	}
	// claudeSessionsDir is Claude Code's sessions directory, "" when there
	// is none to read.
	claudeSessionsDir = func() string {
		home, _ := os.UserHomeDir()
		dir := claudeconfig.Dir(home, os.Getenv)
		if dir == "" {
			return ""
		}
		return filepath.Join(dir, "sessions")
	}
)

// StubSessionRecord makes PlaceWithSessionRecord read pid as the nearest
// claude process and sessionsDir as Claude Code's sessions directory, for
// tests. A pid of 0 finds no claude process.
func StubSessionRecord(pid int, sessionsDir string) (restore func()) {
	prevProc, prevDir := agentProcess, claudeSessionsDir
	agentProcess = func() (int, bool) { return pid, pid > 0 }
	claudeSessionsDir = func() string { return sessionsDir }
	return func() { agentProcess, claudeSessionsDir = prevProc, prevDir }
}

// PlaceWithSessionRecord is Place, except that an agent Place can't identify
// and that set no caller key is identified through its Claude Code session
// record when the record names exactly one keyless session niwa dispatch
// started under root. A caller key that matches nothing stays unidentified:
// a session that carries a key is placed by it alone.
func PlaceWithSessionRecord(root string) attribution.Attribution {
	a := Place(root)
	if a.Kind != attribution.Agent || a.Identified() || a.Evidence == EvidenceUnmatchedKey || root == "" {
		return a
	}
	pid, ok := agentProcess()
	if !ok {
		return a
	}
	if id := recordSession(root, claudeSessionsDir(), pid); id != "" {
		return attribution.Attribution{Kind: attribution.Agent, Session: id, Evidence: fmt.Sprintf("%s%d", EvidenceSessionRecordPrefix, pid)}
	}
	return a
}

// recordSession is the session the record of process pid names, when that
// is exactly one session niwa dispatch started under root with no caller key
// and the launch record of its dispatch names the same session; "" otherwise.
func recordSession(root, sessionsDir string, pid int) string {
	sid, err := readSessionRecord(sessionsDir, pid)
	if err != nil || !workspace.ValidSessionID(sid) {
		return ""
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return ""
	}
	var found *workspace.SessionMapping
	for i, m := range mappings {
		if m.SessionID != sid {
			continue
		}
		if m.CallerKeySHA256 != "" || found != nil {
			return ""
		}
		if m.Origin != workspace.MappingOriginDispatch || m.DispatchID == "" {
			continue
		}
		found = &mappings[i]
	}
	if found == nil {
		return ""
	}
	rec, err := workspace.ReadLaunchRecordChecked(root, found.DispatchID)
	if err != nil || rec.SessionID != sid {
		return ""
	}
	return sid
}

// sessionRecordFields are the fields of the session record this reader
// decodes.
type sessionRecordFields struct {
	PID       json.RawMessage `json:"pid"`
	SessionID json.RawMessage `json:"sessionId"`
}

// readSessionRecord reads <sessionsDir>/<pid>.json and returns the session
// id it holds. The file is opened without following a symlink and without
// blocking on a FIFO, and must be a regular file owned by the current user
// and no larger than MaxSessionRecordBytes. A pid field, when present, must
// be pid.
func readSessionRecord(sessionsDir string, pid int) (string, error) {
	if sessionsDir == "" || pid <= 0 {
		return "", errors.New("no Claude Code sessions directory or process id")
	}
	path := filepath.Join(sessionsDir, fmt.Sprintf("%d.json", pid))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("%s is not owned by the current user", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSessionRecordBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxSessionRecordBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", path, MaxSessionRecordBytes)
	}
	var r sessionRecordFields
	if err := json.Unmarshal(data, &r); err != nil {
		return "", fmt.Errorf("%s is not a valid session record", path)
	}
	if len(r.PID) > 0 && string(r.PID) != "null" {
		var p int
		if json.Unmarshal(r.PID, &p) != nil || p != pid {
			return "", fmt.Errorf("%s names another process", path)
		}
	}
	var sid string
	if json.Unmarshal(r.SessionID, &sid) != nil || sid == "" {
		return "", fmt.Errorf("%s records no session id", path)
	}
	return sid, nil
}

// nearestAgentProcess walks self's ancestors, with the same pid-reuse checks
// as the ancestry walk, to the first one running binary. It reads no
// environment. Any ancestor that can't be read, or that may be a reused pid,
// ends it with none found.
func nearestAgentProcess(self int, read func(int) (ProcInfo, error), binary string) (int, bool) {
	sig := agentSignals{binaries: map[string]bool{binary: true}, installDirs: agentInstallDirs}
	child, err := read(self)
	if err != nil {
		return 0, false
	}
	pid := child.PPid
	for depth := 0; depth < MaxAncestryDepth && pid > 1; depth++ {
		info, err := read(pid)
		if err != nil || info.Start > child.Start {
			return 0, false
		}
		if sig.agentBinary(info) == binary {
			return pid, true
		}
		child, pid = info, info.PPid
	}
	return 0, false
}
