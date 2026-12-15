package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// Agent ancestry: whether `niwa dispatch` runs inside an agent session,
// read from its process ancestors rather than its own environment.
//
// A caller can unset every variable an agent sets, and a Codex session sets
// none, so either one read as a plain terminal, the operator's own dispatch.
// Its ancestors are not the caller's to change: the agent process that ran
// the command is still above it, and the shell the agent started still holds
// the agent's variables in the environment it started with.

// ancestryVerdict is what the walk found.
type ancestryVerdict int

const (
	// ancestryNone: every ancestor was read and none is an agent.
	ancestryNone ancestryVerdict = iota
	// ancestryAgent: an ancestor is an agent process, or started with an
	// agent's variable set.
	ancestryAgent
	// ancestryUnknown: the ancestors couldn't be read (a platform without the
	// process information, a process that vanished mid-walk, a tree deeper
	// than the walk goes). Dispatch counts it as an agent session.
	ancestryUnknown
)

// callerAncestry is the verdict and, for the reasons dispatch prints, what
// decided it.
type callerAncestry struct {
	Verdict ancestryVerdict
	Detail  string
}

// procInfo is what the walk reads about one process. EnvNames holds only the
// names of the variables the process started with: no reader keeps, logs or
// even returns a value. Env says whether EnvNames is what the process
// started with.
type procInfo struct {
	PPid     int
	Argv0    string
	Exe      string
	EnvNames []string
	Env      envReading
}

// envReading is whether a reader got a process's starting environment.
type envReading int

const (
	// envRead: EnvNames is the process's starting environment, which may be
	// empty. The zero value, so a reader that says nothing else read it.
	envRead envReading = iota
	// envForeign: another user's process, whose environment isn't readable
	// and isn't needed: an agent, and the shell it starts, run as this user.
	envForeign
	// envUnreadable: this user's process, but its environment couldn't be
	// read. macOS withholds a platform binary's environment (/bin/bash,
	// /bin/zsh, Terminal.app) and returns it as empty, which can't be told
	// from a process started with none, so its reader reports an empty one
	// from this user's process this way too.
	envUnreadable
)

// agentSignals is what marks an ancestor as an agent: its executable or its
// argv[0] is an agent binary, or it started with one of these names set.
type agentSignals struct {
	binaries map[string]bool
	envNames map[string]bool
}

// maxAncestryDepth bounds the walk. A tree deeper than this reads as unknown.
const maxAncestryDepth = 128

// readCallerAncestry walks this process's ancestors. Tests replace it; the
// cli test binary's TestMain sets it to report no agent, so a test run from
// inside an agent session reads as a plain terminal unless a test says
// otherwise.
var readCallerAncestry = func() callerAncestry {
	read := readProcInfo
	if stop := testhook.AncestryStopPID(); stop > 0 {
		// Only the functional test build sets a stop: the walk ends at the
		// suite's own process, as if it were the top of the tree.
		read = func(pid int) (procInfo, error) {
			if pid == stop {
				return procInfo{}, nil
			}
			return readProcInfo(pid)
		}
	}
	return walkAncestry(os.Getppid(), read, agentProcessSignals())
}

// agentProcessSignals gathers every launchable agent's binary and session
// variables, plus the caller key's name.
func agentProcessSignals() agentSignals {
	s := agentSignals{binaries: map[string]bool{}, envNames: map[string]bool{config.CallerKeyEnv: true}}
	for _, ag := range agent.All() {
		spec, ok := dispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		if spec.Binary != "" {
			s.binaries[spec.Binary] = true
		}
		l := spec.Lineage
		for _, n := range append([]string{l.ParentSessionEnv, l.SessionRecordEnv}, l.SessionMarkerEnv...) {
			if n != "" {
				s.envNames[n] = true
			}
		}
	}
	return s
}

// walkAncestry reads each ancestor from pid up to the first process with no
// parent. A process whose parent can't be read ends the walk as unknown.
// Another user's environment is skipped, since an agent ancestor and the
// shell it starts run as this user. This user's process whose environment
// couldn't be read may be an agent's shell holding the agent's variables, so
// it is never read as an environment without them: the walk goes on, an
// agent above it still reads as an agent, and otherwise the walk ends as
// unknown, naming the nearest such process.
func walkAncestry(pid int, read func(int) (procInfo, error), sig agentSignals) callerAncestry {
	unreadable := ""
	top := func() callerAncestry {
		if unreadable != "" {
			return callerAncestry{Verdict: ancestryUnknown, Detail: unreadable}
		}
		return callerAncestry{Verdict: ancestryNone}
	}
	for depth := 0; depth < maxAncestryDepth; depth++ {
		if pid <= 0 {
			return top()
		}
		info, err := read(pid)
		if err != nil {
			return callerAncestry{Verdict: ancestryUnknown, Detail: fmt.Sprintf("process %d couldn't be read (%v)", pid, err)}
		}
		for _, name := range []string{info.Argv0, info.Exe} {
			if base := filepath.Base(name); name != "" && sig.binaries[base] {
				return callerAncestry{Verdict: ancestryAgent, Detail: fmt.Sprintf("process %d is %s", pid, base)}
			}
		}
		for _, n := range info.EnvNames {
			if sig.envNames[n] {
				return callerAncestry{Verdict: ancestryAgent, Detail: fmt.Sprintf("process %d started with %s set", pid, n)}
			}
		}
		if info.Env == envUnreadable && unreadable == "" {
			unreadable = fmt.Sprintf("process %d (%s) runs as this user but niwa can't read the environment it started with, so it may hold an agent's variables%s", pid, procName(info), unreadableEnvHint)
		}
		if pid == 1 {
			return top()
		}
		pid = info.PPid
	}
	return callerAncestry{Verdict: ancestryUnknown, Detail: fmt.Sprintf("the process tree is deeper than %d levels", maxAncestryDepth)}
}

// procName is the executable's base name, else argv[0]'s, for a reason.
func procName(info procInfo) string {
	for _, name := range []string{info.Exe, info.Argv0} {
		if name != "" {
			return filepath.Base(name)
		}
	}
	return "unnamed"
}

// envNamesOf returns the name of each NUL-separated NAME=value entry in
// block. Only the part before '=' is kept; the value is never copied out.
func envNamesOf(block []byte) []string {
	var names []string
	start := 0
	for i := 0; i <= len(block); i++ {
		if i < len(block) && block[i] != 0 {
			continue
		}
		entry := block[start:i]
		start = i + 1
		for j, c := range entry {
			if c == '=' {
				if j > 0 {
					names = append(names, string(entry[:j]))
				}
				break
			}
		}
	}
	return names
}
