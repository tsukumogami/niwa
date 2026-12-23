package cli

import (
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
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The process reads undispatchedCaller makes. Variables so a test can give it
// a process tree and a sessions directory of its own.
var (
	modeCapProc        = callerplace.ReadProc
	modeCapSessionsDir = func() string {
		dir, err := callerplace.AccountClaudeDir(callerplace.AccountHome, os.Getenv)
		if err != nil {
			return ""
		}
		return filepath.Join(dir, "sessions")
	}
)

// claudeRecord is what undispatchedCaller reads from the record Claude Code
// keeps for a running process.
type claudeRecord struct {
	SessionID string `json:"sessionId"`
	JobID     string `json:"jobId"`
	Kind      string `json:"kind"`
	Cwd       string `json:"cwd"`
	ProcStart string `json:"procStart"`
}

// undispatchedCaller says why niwa can't show that no dispatch started the
// calling agent session, or "" when it can. The caller is one no caller key
// identifies: an interactive chat a person opened, which no dispatch holds to
// a mode, or a dispatched session that lost what identifies it, which one
// does. A wrong "" lifts the permission mode cap, so it is returned only when
// every check below passes, and anything unread or missing is a reason.
//
// The proof is about the processes above niwa, not the variables a caller
// sets. Every Claude Code process up to the top of the tree has to be an
// interactive session, by Claude Code's own record of it, so a chat started
// from inside a dispatched session is held to that session's mode. Each of
// those sessions has to be one no session mapping and no launch record names,
// and has to run outside every instance a dispatch made. The last is what
// holds a dispatched session whose id changed since its launch (cleared,
// forked, or resumed): its directory is still its instance's.
//
// A background session is never proven, dispatched or not. Claude Code starts
// those from its own daemon, so nothing above one says which session asked
// for it.
//
// The limit is a process a dispatched session detaches from its tree with a
// cleared environment, which then starts a chat of its own: nothing left on
// it says where it came from. The gate's rules are what stop that one.
func undispatchedCaller(root string, caller callerSession) string {
	switch {
	case caller.Key != "" || os.Getenv(config.CallerKeyEnv) != "":
		return "its caller key matches no session niwa can read"
	case os.Getenv(config.DispatchModeEnv) != "":
		return config.DispatchModeEnv + " is set, as it is in a dispatched session"
	case caller.Marker == "" || caller.Var == "":
		return "it runs in an agent session whose variables are missing, so niwa can't tell which"
	case caller.RecordElsewhere:
		return "its job directory is outside the agent's own records"
	}
	nearest, ok := callerplace.NearestSessionRecordID()
	if !ok {
		return "no Claude Code session record names the calling session"
	}
	if nearest != caller.Var {
		return "its session variable and Claude Code's session record name different sessions"
	}
	sessions, why := claudeAncestors()
	if why != "" {
		return why
	}
	if len(sessions) == 0 || sessions[0].SessionID != nearest {
		return "Claude Code's session records changed while niwa read them"
	}
	roots := modeCapRoots(root)
	for _, s := range sessions {
		if why := dispatchedTrace(roots, s); why != "" {
			return why
		}
	}
	return ""
}

// claudeAncestors is the session record of every Claude Code process above
// niwa, the nearest first, or why they don't all read as interactive chats.
func claudeAncestors() ([]claudeRecord, string) {
	const unread = "niwa can't read every process above the calling session"
	dir := modeCapSessionsDir()
	if dir == "" {
		return nil, "niwa can't find Claude Code's session records"
	}
	marks, others := agentMarks()
	child, err := modeCapProc(os.Getpid())
	if err != nil {
		return nil, unread
	}
	var out []claudeRecord
	// The functional test build ends the walk at the suite's own process, as
	// callerplace does; the pid is 0 in a release build, which never matches.
	for pid, depth := child.PPid, 0; pid > 0 && pid != testhook.AncestryStopPID(); depth++ {
		info, err := modeCapProc(pid)
		if err != nil || depth >= callerplace.MaxAncestryDepth || info.EnvUnreadable || info.Start > child.Start {
			return nil, unread
		}
		for _, name := range []string{info.Argv0, info.Comm, strings.TrimSuffix(info.Exe, " (deleted)")} {
			if name != "" && others[filepath.Base(name)] {
				return nil, "another agent's session is above the calling session"
			}
		}
		if callerplace.RunsClaude(info) {
			rec, err := readClaudeRecord(dir, pid)
			if err != nil {
				return nil, "a Claude Code process above the calling session has no session record niwa can use"
			}
			if rec.Kind != "interactive" {
				return nil, "it is, or runs under, a background session, and nothing records which session started one"
			}
			out = append(out, rec)
		}
		// Below the nearest session every command carries that session's own
		// variables. From it upward, one of them means an agent session
		// started this one, even where that session has since exited.
		if len(out) > 0 && slices.ContainsFunc(info.EnvNames, func(n string) bool { return marks[n] }) {
			return nil, "it was started from inside another agent session"
		}
		child, pid = info, info.PPid
	}
	return out, ""
}

// agentMarks is the variables an agent session gives the commands it runs,
// and the binaries of the agents that aren't Claude Code.
func agentMarks() (names, others map[string]bool) {
	names = map[string]bool{config.CallerKeyEnv: true, config.DispatchModeEnv: true}
	others = map[string]bool{}
	for _, ag := range agent.All() {
		spec, ok := dispatchLaunchSpec(ag)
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

// readClaudeRecord reads the record of process pid. ProcessSession checks
// that it is this process's and not an earlier one's with the same pid; it
// takes a record with no start time at its word, which is refused here.
func readClaudeRecord(dir string, pid int) (claudeRecord, error) {
	sid, err := callerplace.ProcessSession(dir, pid)
	if err != nil {
		return claudeRecord{}, err
	}
	f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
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
// caller's variables point; one that can't be read adds none, and the
// session's own workspace is still found from its directory.
func modeCapRoots(root string) []string {
	roots := []string{root}
	home, err := dispatchAccountHome()
	if err != nil || !filepath.IsAbs(home) {
		return roots
	}
	gc, err := config.LoadGlobalConfigFrom(filepath.Join(home, ".config", "niwa", "config.toml"))
	if err != nil || gc == nil {
		return roots
	}
	for _, e := range gc.Registry {
		if filepath.IsAbs(e.Root) && !slices.Contains(roots, e.Root) {
			roots = append(roots, e.Root)
		}
	}
	return roots
}

// dispatchedTrace says what ties s to a dispatch, or what stopped niwa
// looking, and "" when nothing does.
func dispatchedTrace(roots []string, s claudeRecord) string {
	found, in, err := workspace.FindInstance(s.Cwd)
	if err != nil {
		return "niwa can't resolve the directory the calling session runs in"
	}
	if in {
		_, recorded, err := workspace.ReadAuthorityRecord(found.Instance)
		_, mapped, mapErr := dispatchMappingNaming(found.WorkspaceRoot, found.Instance)
		if err != nil || recorded || mapErr != nil || mapped || isDispatchInstanceName(filepath.Base(found.Instance)) {
			return "it runs in an instance niwa dispatch made"
		}
		if !slices.Contains(roots, found.WorkspaceRoot) {
			roots = append(slices.Clone(roots), found.WorkspaceRoot)
		}
	}
	names := func(sessionID, handle string) bool {
		return sessionID == s.SessionID || s.JobID != "" && (handle == s.JobID || strings.HasPrefix(sessionID, s.JobID))
	}
	for _, root := range roots {
		mappings, unread, err := workspace.ReadSessionStore(root)
		if err != nil || len(unread) > 0 {
			return fmt.Sprintf("a session mapping under %s can't be read, and it may name the calling session", root)
		}
		for _, m := range mappings {
			if m.Origin != "" && names(m.SessionID, m.Handle) {
				return "a niwa session mapping names it"
			}
		}
		records, err := workspace.ListLaunchRecords(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("the launch records under %s can't be read, and one may name the calling session", root)
		}
		for _, r := range records {
			if r.Err != nil {
				return fmt.Sprintf("launch record %s under %s can't be read, and it may name the calling session", r.Name, root)
			}
			if names(r.Record.SessionID, "") {
				return "a niwa launch record names it"
			}
		}
	}
	return ""
}
