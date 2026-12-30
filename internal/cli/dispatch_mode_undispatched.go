package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The process reads placeUnkeyedCaller makes. Variables so a test can give it
// a process tree and a sessions directory of its own.
var (
	modeCapProc = callerplace.ReadProc
	// The programs come from the system's own directories, never from the
	// caller's PATH: macOS answers through lsof, and the caller could name one
	// of its own.
	modeCapCwd = func(root string, pid int) (string, error) {
		p, err := removal.NewProcessEnv("/usr/sbin:/usr/bin:/sbin:/bin", root).ReadProcess(context.Background(), pid)
		return p.Cwd, err
	}
	modeCapSessionsDir = func() string {
		dir, err := callerplace.AccountClaudeDir(callerplace.AccountHome, os.Getenv)
		if err != nil {
			return ""
		}
		return filepath.Join(dir, "sessions")
	}
)

// The kinds of session placeUnkeyedCaller takes, as Claude Code records them.
const (
	kindInteractive = "interactive"
	kindBackground  = "bg"
)

// claudeRecord is what placeUnkeyedCaller reads from the record Claude Code
// keeps for a running process.
type claudeRecord struct {
	SessionID string `json:"sessionId"`
	JobID     string `json:"jobId"`
	Kind      string `json:"kind"`
	Cwd       string `json:"cwd"`
	ProcStart string `json:"procStart"`
}

// callerOrigin is what niwa can show about how the calling agent session
// started. The zero value is a chat no dispatch started.
type callerOrigin struct {
	// unknown is what ties the session to a dispatch niwa can't settle on, or
	// what stopped niwa looking. It counts as default.
	unknown string
	// unplaced is why niwa can't say who started a session that shows no sign
	// of a dispatch. Nothing limits it, and dispatch says so.
	unplaced string
}

// placeUnkeyedCaller says how the calling agent session started. The caller
// is one no caller key identifies: a chat a person opened, which no dispatch
// holds to a mode, or a dispatched session that lost what identifies it,
// which one does. An empty unknown lifts the permission mode cap, so it is
// returned only when every check below passes, and anything unread or missing
// is a reason.
//
// The checks are about the processes above niwa, not the variables a caller
// sets: a dispatched session that clears or changes its own is still the
// process its session record names. Every session up to the top of the tree
// has to be one no session mapping and no launch record names, and has to run
// outside every instance a dispatch made. The job id finds a dispatched
// session whose session id changed since its launch (cleared, forked, or
// resumed), and so does the directory, which is still its instance's.
//
// With only interactive sessions there, nothing dispatched is above the
// caller. A background session is unplaced at best: Claude Code starts those
// from its own daemon, so nothing above one says which session asked for it.
// So is a Codex chat (placeCodexCaller). A chat niwa can't tie to a dispatch
// isn't limited.
func placeUnkeyedCaller(records *dispatchRecords, caller callerSession) callerOrigin {
	switch {
	case caller.Key != "" || os.Getenv(config.CallerKeyEnv) != "":
		return callerOrigin{unknown: "its caller key matches no session niwa can read"}
	case os.Getenv(config.DispatchModeEnv) != "":
		return callerOrigin{unknown: config.DispatchModeEnv + " is set, as it is in a dispatched session"}
	case caller.Marker == "" && caller.Var == "":
		return placeCodexCaller(records)
	case caller.Marker == "" || caller.Var == "":
		return callerOrigin{unknown: missingVariables}
	case caller.RecordElsewhere:
		return callerOrigin{unknown: "its job directory is outside the agent's own records"}
	}
	nearest, ok := callerplace.NearestSessionRecordID()
	if !ok {
		return callerOrigin{unknown: "no Claude Code session record names the calling session"}
	}
	if nearest != caller.Var {
		return callerOrigin{unknown: "its session variable and Claude Code's session record name different sessions"}
	}
	sessions, why := claudeAncestors()
	if why != "" {
		return callerOrigin{unknown: why}
	}
	if len(sessions) == 0 || sessions[0].SessionID != nearest {
		return callerOrigin{unknown: "Claude Code's session records changed while niwa read them"}
	}
	roots, why := modeCapRoots(records.root)
	if why != "" {
		return callerOrigin{unknown: why}
	}
	for _, s := range sessions {
		if why := dispatchedTrace(records, roots, s); why != "" {
			return callerOrigin{unknown: why}
		}
	}
	if slices.ContainsFunc(sessions, func(s claudeRecord) bool { return s.Kind == kindBackground }) {
		return callerOrigin{unplaced: "it is a background session, or runs under one, and nothing records which session started it"}
	}
	return callerOrigin{}
}

const (
	missingVariables = "it runs in an agent session whose variables are missing, so niwa can't tell which"
	unreadAncestor   = "niwa can't read every process above the calling session"
	startedInside    = "it was started from inside another agent session"
	otherAgentAbove  = "another agent's session is above the calling session"

	// codexThreadEnv is the thread a calling Codex session names. A session
	// mapping records a dispatched one's.
	codexThreadEnv = callerplace.CodexThreadEnv
)

// placeCodexCaller says how a calling Codex session started. Codex keeps no
// record of a running process, so such a chat is unplaced at best, never
// proven a person's. What ties one to a dispatch is what its own process
// holds, which the commands it runs can't change: the variables it started
// with, a caller key among them, and the folder it runs in. The thread it
// names must be one no mapping and no launch record holds. Anything unread,
// or another agent's session above it, counts as unknown.
func placeCodexCaller(records *dispatchRecords) callerOrigin {
	roots, why := modeCapRoots(records.root)
	if why != "" {
		return callerOrigin{unknown: why}
	}
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentCodex)
	child, err := modeCapProc(os.Getpid())
	if !ok || err != nil {
		return callerOrigin{unknown: unreadAncestor}
	}
	thread := os.Getenv(codexThreadEnv)
	marks, _ := agentMarks()
	found := false
	for pid, depth := child.PPid, 0; pid > 0 && pid != testhook.AncestryStopPID(); depth++ {
		info, err := modeCapProc(pid)
		if err != nil || depth >= callerplace.MaxAncestryDepth || info.EnvUnreadable || info.Start > child.Start {
			return callerOrigin{unknown: unreadAncestor}
		}
		if callerplace.RunsClaude(info) {
			if !found {
				return callerOrigin{unknown: missingVariables}
			}
			return callerOrigin{unknown: otherAgentAbove}
		}
		if runsBinary(info, map[string]bool{spec.Binary: true}) {
			found = true
			if info.Withheld {
				return callerOrigin{unknown: "niwa can't read the variables its Codex process started with"}
			}
			cwd, err := modeCapCwd(records.root, pid)
			if err != nil || !filepath.IsAbs(cwd) {
				return callerOrigin{unknown: "niwa can't read the folder its Codex process runs in"}
			}
			if !workspace.ValidSessionID(thread) {
				return callerOrigin{unknown: missingVariables}
			}
			if why := dispatchedTrace(records, roots, claudeRecord{SessionID: thread, Cwd: cwd}); why != "" {
				return callerOrigin{unknown: why}
			}
		}
		if found && slices.ContainsFunc(info.EnvNames, func(n string) bool { return marks[n] }) {
			return callerOrigin{unknown: startedInside}
		}
		child, pid = info, info.PPid
	}
	if !found {
		return callerOrigin{unknown: missingVariables}
	}
	return callerOrigin{unplaced: "it is a Codex session, and nothing records who started it"}
}

// runsBinary reports whether info is a process running one of names.
func runsBinary(info callerplace.ProcInfo, names map[string]bool) bool {
	for _, name := range []string{info.Argv0, info.Comm, strings.TrimSuffix(info.Exe, " (deleted)")} {
		if name != "" && names[filepath.Base(name)] {
			return true
		}
	}
	return false
}

// claudeAncestors is the session record of every Claude Code process above
// niwa, the nearest first, or why they can't all be read as sessions that
// might be a person's.
//
// Above a background session sit the processes Claude Code hosts it in, which
// have no session record. Every background session on the machine shares them,
// so variables one of them started with say nothing about this session.
func claudeAncestors() ([]claudeRecord, string) {
	dir := modeCapSessionsDir()
	if dir == "" {
		return nil, "niwa can't find Claude Code's session records"
	}
	marks, others := agentMarks()
	child, err := modeCapProc(os.Getpid())
	if err != nil {
		return nil, unreadAncestor
	}
	var out []claudeRecord
	background := false
	// The functional test build ends the walk at the suite's own process, as
	// callerplace does; the pid is 0 in a release build, which never matches.
	for pid, depth := child.PPid, 0; pid > 0 && pid != testhook.AncestryStopPID(); depth++ {
		info, err := modeCapProc(pid)
		if err != nil || depth >= callerplace.MaxAncestryDepth || info.EnvUnreadable || info.Start > child.Start {
			return nil, unreadAncestor
		}
		if runsBinary(info, others) {
			return nil, otherAgentAbove
		}
		if callerplace.RunsClaude(info) {
			rec, err := readClaudeRecord(dir, pid)
			if _, statErr := os.Lstat(claudeRecordPath(dir, pid)); err != nil && background && errors.Is(statErr, fs.ErrNotExist) {
				child, pid = info, info.PPid
				continue
			}
			if err != nil {
				return nil, "a Claude Code process above the calling session has no session record niwa can use"
			}
			if rec.Kind != kindInteractive && (rec.Kind != kindBackground || rec.JobID == "") {
				return nil, "it is, or runs under, a session that Claude Code doesn't record as a chat"
			}
			background = background || rec.Kind == kindBackground
			out = append(out, rec)
		}
		// Below the nearest session every command carries that session's own
		// variables. From it upward, one of them means an agent session
		// started this one, even where that session has since exited.
		// Claude Code starts a resumed background session with its own job
		// directory set, so that variable isn't one of them there.
		if len(out) > 0 && slices.ContainsFunc(info.EnvNames, func(n string) bool {
			return marks[n] && !(background && n == claudeJobDirEnv)
		}) {
			return nil, startedInside
		}
		child, pid = info, info.PPid
	}
	return out, ""
}

// claudeJobDirEnv names a background session's own job directory.
const claudeJobDirEnv = "CLAUDE_JOB_DIR"

// agentMarks is the variables an agent session gives the commands it runs,
// and the binaries of the agents that aren't Claude Code.
func agentMarks() (names, others map[string]bool) {
	names = map[string]bool{config.CallerKeyEnv: true, config.DispatchModeEnv: true}
	others = map[string]bool{}
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		if ag != agent.AgentClaude && spec.Binary != "" {
			others[spec.Binary] = true
		}
		l := spec.Lineage
		for _, n := range append([]string{l.ParentSessionEnv, l.SessionRecordEnv}, l.SessionMarkerEnv...) {
			if n != "" {
				names[n] = true
			}
		}
	}
	return names, others
}

// claudeRecordPath is where Claude Code keeps process pid's session record.
func claudeRecordPath(dir string, pid int) string {
	return filepath.Join(dir, fmt.Sprintf("%d.json", pid))
}

// readClaudeRecord reads the record of process pid. ProcessSession checks
// that it is this process's and not an earlier one's with the same pid; it
// takes a record with no start time at its word, which is refused here.
func readClaudeRecord(dir string, pid int) (claudeRecord, error) {
	sid, err := callerplace.ProcessSession(dir, pid)
	if err != nil {
		return claudeRecord{}, err
	}
	f, err := os.OpenFile(claudeRecordPath(dir, pid), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return claudeRecord{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, callerplace.MaxSessionRecordBytes+1))
	if err != nil {
		return claudeRecord{}, err
	}
	var rec claudeRecord
	if len(data) > callerplace.MaxSessionRecordBytes {
		return claudeRecord{}, errors.New("the session record is too large")
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return claudeRecord{}, err
	}
	if sid == "" || rec.SessionID != sid || strings.TrimSpace(rec.ProcStart) == "" || !filepath.IsAbs(rec.Cwd) {
		return claudeRecord{}, errors.New("the session record is incomplete or another process's")
	}
	return rec, nil
}

// modeCapRoots is every workspace whose stores could name a dispatched
// session: the dispatch's own, and those the account's machine config
// registers. The config is read under the account's home, never where the
// caller's variables point. When it can't be read, a workspace it registers
// could hold the caller's record, and why says so. A missing one registers
// none.
func modeCapRoots(root string) (roots []string, why string) {
	roots = []string{root}
	home, err := dispatchAccountHome()
	if err != nil || !filepath.IsAbs(home) {
		return nil, "niwa can't find the account's home directory, so it can't tell which workspaces to look in"
	}
	path := filepath.Join(home, ".config", "niwa", "config.toml")
	gc, err := config.LoadGlobalConfigFrom(path)
	if err != nil || gc == nil {
		return nil, fmt.Sprintf("niwa can't read %s, which names the workspaces to look in", path)
	}
	for _, e := range gc.Registry {
		if filepath.IsAbs(e.Root) && !slices.Contains(roots, e.Root) {
			roots = append(roots, e.Root)
		}
	}
	return roots, ""
}

// listInstanceRootMappings is a variable so a test can take that workspace's
// .niwa away between finding the instance and reading the records.
var listInstanceRootMappings = workspace.ListSessionMappings

// dispatchedTrace says what ties s to a dispatch, or what stopped niwa
// looking, and "" when nothing does. For the dispatch's own workspace it goes
// by records. For any other registered one a missing .niwa is a workspace
// without records, except where the session runs in one of its instances.
func dispatchedTrace(records *dispatchRecords, roots []string, s claudeRecord) string {
	own, err := filepath.EvalSymlinks(records.root)
	if err != nil {
		return "niwa can't resolve the workspace root"
	}
	isOwn := func(root string) bool {
		resolved, err := filepath.EvalSymlinks(root)
		return err == nil && resolved == own
	}
	found, in, err := workspace.FindInstanceUnder(records.root, s.Cwd)
	if err != nil {
		return "niwa can't resolve the directory the calling session runs in"
	}
	if in {
		_, recorded, err := workspace.ReadAuthorityRecord(found.Instance)
		list := records.list
		if !isOwn(found.WorkspaceRoot) {
			list = func() ([]workspace.SessionMapping, error) { return listInstanceRootMappings(found.WorkspaceRoot) }
		}
		mappings, mapErr := list()
		_, mapped := dispatchmode.Naming(mappings, found.Instance)
		if err != nil || recorded || mapErr != nil || mapped || removalpass.IsDispatchInstanceName(filepath.Base(found.Instance)) {
			return "it runs in an instance niwa dispatch made"
		}
		if !isOwn(found.WorkspaceRoot) && !slices.Contains(roots, found.WorkspaceRoot) {
			roots = append(slices.Clone(roots), found.WorkspaceRoot)
		}
	}
	names := func(sessionID, handle string) bool {
		return sessionID == s.SessionID || s.JobID != "" && (handle == s.JobID || strings.HasPrefix(sessionID, s.JobID))
	}
	for _, root := range roots {
		var mappings []workspace.SessionMapping
		var unread []error
		var err error
		if isOwn(root) {
			mappings, err = records.list()
			unread = records.unread()
		} else {
			mappings, unread, err = workspace.ReadSessionStoreOrNone(root)
		}
		if err != nil || len(unread) > 0 {
			return fmt.Sprintf("session mapping %s can't be read, and it may name the calling session", unreadMapping(root, unread))
		}
		for _, m := range mappings {
			if m.Origin != "" && names(m.SessionID, m.Handle) {
				return "a niwa session mapping names it"
			}
		}
		launches, err := workspace.ListLaunchRecords(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("the launch records in %s can't be read, and one may name the calling session", workspace.LaunchDir(root))
		}
		for _, r := range launches {
			if r.Err != nil {
				return fmt.Sprintf("launch record %s can't be read, and it may name the calling session", filepath.Join(workspace.LaunchDir(root), r.Name))
			}
			if names(r.Record.SessionID, "") {
				return "a niwa launch record names it"
			}
		}
	}
	return ""
}

// unreadMapping is the path of the first session mapping under root that
// ReadSessionStore couldn't read, whose error names only the file, or the
// store's own when none is named.
func unreadMapping(root string, unread []error) string {
	dir := workspace.SessionsDir(root)
	entries, err := os.ReadDir(dir)
	if err != nil || len(unread) == 0 {
		return dir
	}
	for _, e := range entries {
		if strings.Contains(unread[0].Error(), " "+e.Name()+": ") {
			return filepath.Join(dir, e.Name())
		}
	}
	return dir
}
