package callerplace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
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
// Where the record is read from is never the caller's to choose. The
// directory comes from the account's home as the system's user database
// gives it, not from HOME or CLAUDE_CONFIG_DIR in niwa's own environment,
// which the caller sets: a caller could otherwise point niwa at a record it
// wrote in its own working tree. When either variable names anywhere else,
// the fallback doesn't apply at all, so a Claude Code that keeps its
// configuration outside ~/.claude gets no record placement. The .claude and
// sessions directories and the record are opened without following a
// symlink and must belong to the current user. An account the user
// database can't answer for (on Linux, one outside /etc/passwd, since niwa
// is built without cgo) gets no record placement either.
//
// The walk to the claude process also reads the variable names each process
// on the way started with, and refuses one that carries a caller key. That
// check is best-effort: in a background session the key reaches each
// command through the settings document's environment and need not be in
// any ancestor's, so a caller that unsets it can pass the walk. The guard is
// recordSession's: a mapping that holds a caller key hash never matches a
// record, so a keyed session is placed by its key or not at all.
//
// Trust limit: that record is a file the caller's own user can write, as is
// every record niwa itself keeps. An agent that rewrites ~/.claude/sessions,
// or plants a record there for a pid it controls, can claim any keyless
// dispatched session in the workspace, and with it that session's dispatch
// subtree. The gate's protected paths cover that directory, so an agent tool
// call can't write it, but a process the user runs outside the gate can. A caller
// key can't be forged that way, which is why
// this is a fallback for keyless sessions only: a session whose mapping holds
// a key hash is placed by its key alone, never by a record. The placement's
// evidence starts with EvidenceSessionRecordPrefix, so whatever acts on one
// can tell it from a key's. niwa doesn't choose every use: the library's
// CallerStanding gives this placement to any program, whose guide says that
// this evidence is the weaker.
//
// A manager that ran /clear runs a new session id that no mapping names, so
// its record places nobody and it stays an agent niwa can't identify.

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
		return nearestAgentProcess(os.Getpid(), walkReader(), os.Getppid, "claude", config.CallerKeyEnv)
	}
	// claudeSessionsDir is Claude Code's sessions directory, "" when there
	// is none to read.
	claudeSessionsDir = func() string { return accountSessionsDir(accountHome, os.Getenv) }
	// unmarkedAgentProcess is the pid of the nearest claude process above
	// niwa, found by a walk on which no process started with any of
	// unmarkedEnvs.
	unmarkedAgentProcess = func() (int, bool) {
		return nearestAgentProcess(os.Getpid(), walkReader(), os.Getppid, "claude", unmarkedEnvs...)
	}
	// procStartOf is the start of process pid as the walk reads it, which a
	// session record's procStart must name.
	procStartOf = func(pid int) (uint64, bool) {
		info, err := walkReader()(pid)
		if err != nil {
			return 0, false
		}
		return info.Start, true
	}
)

// unmarkedEnvs are the variables no process on the walk to the bound root
// session's claude process may have started with: the caller key and the
// dispatch mode, which a dispatched session's processes carry.
var unmarkedEnvs = []string{config.CallerKeyEnv, config.DispatchModeEnv}

// NearestSessionRecordID is the session id in the Claude Code session record
// of the nearest claude process above niwa, read from the account's sessions
// directory under the same checks as PlaceWithSessionRecord's, or none. The
// walk to that process refuses one on the way that started with the caller
// key or the dispatch mode. It names the session running the command
// without any variable the caller sets choosing it; the record is still a
// file the caller's own user can write, which is why the gate protects the
// sessions directory.
func NearestSessionRecordID() (string, bool) {
	sid, _, ok := NearestSessionRecord()
	return sid, ok
}

// NearestSessionRecord is NearestSessionRecordID, and when it finds no id
// because the record has no procStart (missing, null, empty or only
// whitespace), noProcStart is set, so a refusal built on it can name the
// field with EvidenceNoProcStart.
func NearestSessionRecord() (sid string, noProcStart, ok bool) {
	pid, ok := unmarkedAgentProcess()
	if !ok {
		return "", false, false
	}
	start, ok := procStartOf(pid)
	if !ok {
		return "", false, false
	}
	sid, err := readSessionRecord(claudeSessionsDir(), pid, start)
	if err != nil || !workspace.ValidSessionID(sid) {
		return "", errors.Is(err, errNoProcStart), false
	}
	return sid, false, true
}

// accountHome is the current account's home directory from the system's user
// database. It reads no environment variable.
func accountHome() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// AccountHome is the current account's home directory from the system's
// user database. It reads no environment variable.
func AccountHome() (string, error) { return accountHome() }

// AccountClaudeDir is <home>/.claude for the home home returns, or an error
// saying why there is none to read: no absolute home, or HOME or
// CLAUDE_CONFIG_DIR, as getenv reads them, naming a directory other than
// that home or its .claude. Either variable is the caller's to set, so a
// reader that must not be pointed at a file someone else placed refuses a
// mismatch rather than following it.
func AccountClaudeDir(home func() (string, error), getenv func(string) string) (string, error) {
	h, err := home()
	if err != nil {
		return "", fmt.Errorf("the account's home can't be read from the user database: %w", err)
	}
	if !filepath.IsAbs(h) {
		return "", errors.New("the user database gives the account no absolute home")
	}
	h = filepath.Clean(h)
	if v := getenv("HOME"); v != "" && filepath.Clean(v) != h {
		return "", errors.New("HOME names a directory other than the account's home")
	}
	dir := filepath.Join(h, ".claude")
	if v := strings.TrimSpace(getenv(claudeconfig.EnvVar)); v != "" && filepath.Clean(v) != dir {
		return "", fmt.Errorf("%s names a directory other than the account's .claude", claudeconfig.EnvVar)
	}
	return dir, nil
}

// accountSessionsDir is <home>/.claude/sessions for the home home returns,
// or "" when AccountClaudeDir finds none.
func accountSessionsDir(home func() (string, error), getenv func(string) string) string {
	dir, err := AccountClaudeDir(home, getenv)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "sessions")
}

// StubSessionRecord makes PlaceWithSessionRecord read pid as the nearest
// claude process and sessionsDir as Claude Code's sessions directory, for
// tests. A pid of 0 finds no claude process. The process started at the
// time StubRecordProcStart gives, which the record's procStart must name.
func StubSessionRecord(pid int, sessionsDir string) (restore func()) {
	prevProc, prevUnmarked, prevDir, prevStart := agentProcess, unmarkedAgentProcess, claudeSessionsDir, procStartOf
	agentProcess = func() (int, bool) { return pid, pid > 0 }
	unmarkedAgentProcess = func() (int, bool) { return pid, pid > 0 }
	claudeSessionsDir = func() string { return sessionsDir }
	procStartOf = func(int) (uint64, bool) { return stubProcStart, true }
	return func() {
		agentProcess, unmarkedAgentProcess, claudeSessionsDir, procStartOf = prevProc, prevUnmarked, prevDir, prevStart
	}
}

// PlaceWithSessionRecord is Place, except that an agent Place can't identify
// and that set no caller key is identified through its Claude Code session
// record when the record names exactly one keyless session niwa dispatch
// started under root. A caller key that matches nothing stays unidentified:
// a session that carries a key is placed by it alone.
func PlaceWithSessionRecord(root string) attribution.Attribution {
	return PlaceWithSessionRecordIn(root, func() ([]workspace.SessionMapping, error) { return workspace.ListSessionMappings(root) })
}

// PlaceWithSessionRecordIn is PlaceWithSessionRecord on the mappings list
// gives, for a caller without a caller key that has read them already.
func PlaceWithSessionRecordIn(root string, list func() ([]workspace.SessionMapping, error)) attribution.Attribution {
	a := Place(root)
	if a.Kind != attribution.Agent || a.Identified() || a.Evidence == EvidenceUnmatchedKey || root == "" {
		return a
	}
	pid, ok := agentProcess()
	if !ok {
		return a
	}
	start, ok := procStartOf(pid)
	if !ok {
		return a
	}
	id, err := recordSessionRead(root, list, claudeSessionsDir(), pid, start)
	if id != "" {
		return attribution.Attribution{Kind: attribution.Agent, Session: id, Evidence: fmt.Sprintf("%s%d", EvidenceSessionRecordPrefix, pid)}
	}
	if errors.Is(err, errNoProcStart) {
		a.Evidence = withNoProcStart(a.Evidence)
	}
	return a
}

// errNoProcStart is readSessionRecord's error for a record with no
// procStart, a null one, or one that is empty or only whitespace.
var errNoProcStart = errors.New("the session record has no procStart field")

// EvidenceNoProcStart is the note PlaceWithSessionRecord adds to an agent's
// evidence when the caller's Claude Code session record has no procStart.
// Such a record places nobody, so stop, cleanup, retire and the rest refuse
// the caller as one niwa can't place; the note says why, which would
// otherwise be silent if Claude Code stopped writing the field.
const EvidenceNoProcStart = "its Claude Code session record has no procStart field"

// withNoProcStart is evidence with EvidenceNoProcStart after it, cut so the
// whole stays within attribution.MaxEvidenceBytes.
func withNoProcStart(evidence string) string {
	const sep = "; "
	room := attribution.MaxEvidenceBytes - len(sep) - len(EvidenceNoProcStart)
	if len(evidence) > room {
		evidence = strings.ToValidUTF8(evidence[:room], "")
	}
	if evidence == "" {
		return EvidenceNoProcStart
	}
	return evidence + sep + EvidenceNoProcStart
}

// recordSession is the session the record of process pid names, when that
// is exactly one session niwa dispatch started under root with no caller key
// and the launch record of its dispatch names the same session; "" otherwise.
func recordSession(root, sessionsDir string, pid int, start uint64) string {
	list := func() ([]workspace.SessionMapping, error) { return workspace.ListSessionMappings(root) }
	sid, _ := recordSessionRead(root, list, sessionsDir, pid, start)
	return sid
}

// recordSessionRead is recordSession on the mappings list gives, with the
// error reading the record gave, when it gave one.
func recordSessionRead(root string, list func() ([]workspace.SessionMapping, error), sessionsDir string, pid int, start uint64) (string, error) {
	sid, err := readSessionRecord(sessionsDir, pid, start)
	if err != nil {
		return "", err
	}
	if !workspace.ValidSessionID(sid) {
		return "", nil
	}
	mappings, err := list()
	if err != nil {
		return "", nil
	}
	var found *workspace.SessionMapping
	for i, m := range mappings {
		if m.SessionID != sid {
			continue
		}
		if m.CallerKeySHA256 != "" || found != nil {
			return "", nil
		}
		if m.Origin != workspace.MappingOriginDispatch || m.DispatchID == "" {
			continue
		}
		found = &mappings[i]
	}
	if found == nil {
		return "", nil
	}
	rec, err := workspace.ReadLaunchRecordChecked(root, found.DispatchID)
	if err != nil || rec.SessionID != sid {
		return "", nil
	}
	return sid, nil
}

// sessionRecordFields are the fields of the session record this reader
// decodes.
type sessionRecordFields struct {
	PID       json.RawMessage `json:"pid"`
	SessionID json.RawMessage `json:"sessionId"`
	ProcStart json.RawMessage `json:"procStart"`
}

// readSessionRecord reads <sessionsDir>/<pid>.json and returns the session
// id it holds. sessionsDir and its parent (the .claude directory) are each
// opened relative to the one above without following a symlink, and must be
// directories owned by the current user, so neither can be swapped for a
// link to somewhere the caller wrote. The file is opened the same way and
// without blocking on a FIFO, and must be a regular file owned by the
// current user and no larger than MaxSessionRecordBytes. A pid field, when
// present, must be pid, and the procStart field must name start, the walked
// process's start (procStartMatches): a record with no procStart, or one
// left by an earlier process that had the same pid, places nobody.
func readSessionRecord(sessionsDir string, pid int, start uint64) (string, error) {
	if sessionsDir == "" || pid <= 0 {
		return "", errors.New("no Claude Code sessions directory or process id")
	}
	sessionsDir = filepath.Clean(sessionsDir)
	claudeDir := filepath.Dir(sessionsDir)
	top, err := unix.Open(filepath.Dir(claudeDir), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Dir(claudeDir), err)
	}
	defer unix.Close(top)
	cfd, err := openOwnedDir(top, claudeDir)
	if err != nil {
		return "", err
	}
	defer unix.Close(cfd)
	sfd, err := openOwnedDir(cfd, sessionsDir)
	if err != nil {
		return "", err
	}
	defer unix.Close(sfd)
	name := fmt.Sprintf("%d.json", pid)
	path := filepath.Join(sessionsDir, name)
	fd, err := unix.Openat(sfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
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
	var procStart string
	if len(r.ProcStart) == 0 || string(r.ProcStart) == "null" {
		return "", fmt.Errorf("%s: %w", path, errNoProcStart)
	}
	if json.Unmarshal(r.ProcStart, &procStart) == nil && strings.TrimSpace(procStart) == "" {
		// An empty or whitespace-only string names no start, the same as
		// a missing field.
		return "", fmt.Errorf("%s: %w", path, errNoProcStart)
	}
	if json.Unmarshal(r.ProcStart, &procStart) != nil || !procStartMatches(procStart, start) {
		return "", fmt.Errorf("%s names no start or another process's start", path)
	}
	var sid string
	if json.Unmarshal(r.SessionID, &sid) != nil || sid == "" {
		return "", fmt.Errorf("%s records no session id", path)
	}
	return sid, nil
}

// openOwnedDir opens path's last element relative to dirfd, without
// following a symlink, and checks it is a directory owned by the current
// user.
func openOwnedDir(dirfd int, path string) (int, error) {
	fd, err := unix.Openat(dirfd, filepath.Base(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("%s: %w", path, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("%s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Getuid() {
		unix.Close(fd)
		return -1, fmt.Errorf("%s is not a directory owned by the current user", path)
	}
	return fd, nil
}

// nearestAgentProcess walks self's ancestors, with the ancestry walk's
// pid-reuse checks, to the first one running binary. Every process on the
// way, that one included, must have environment names the walk can read and
// none named in keyEnvs: a process started with the caller key means the
// caller runs in a keyed session. That is a best-effort early stop; recordSession's
// refusal of a mapping with a key hash is what keeps a record from placing a
// keyed session (see the package comment). Any ancestor that
// can't be read, or that may be a reused pid, ends it with none found, and so
// does a parent of self that changed while the walk ran (ppid).
func nearestAgentProcess(self int, read func(int) (ProcInfo, error), ppid func() int, binary string, keyEnvs ...string) (int, bool) {
	sig := agentSignals{binaries: map[string]bool{binary: true}, installDirs: agentInstallDirs}
	me, err := read(self)
	if err != nil {
		return 0, false
	}
	child, pid := me, me.PPid
	for depth := 0; depth < MaxAncestryDepth && pid > 1; depth++ {
		info, err := read(pid)
		if err != nil || info.Start > child.Start || info.Withheld || info.EnvUnreadable {
			return 0, false
		}
		for _, n := range info.EnvNames {
			for _, k := range keyEnvs {
				if n == k {
					return 0, false
				}
			}
		}
		if sig.agentBinary(info) == binary {
			if ppid() != me.PPid {
				return 0, false
			}
			return pid, true
		}
		child, pid = info, info.PPid
	}
	return 0, false
}
