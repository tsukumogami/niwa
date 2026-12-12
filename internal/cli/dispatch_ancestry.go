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
// even returns a value.
type procInfo struct {
	PPid     int
	Argv0    string
	Exe      string
	EnvNames []string
}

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
// parent. A process whose parent can't be read ends the walk as unknown; a
// field the reader couldn't get (another user's environment, say) is just
// absent, since an agent ancestor running as this user always has them.
func walkAncestry(pid int, read func(int) (procInfo, error), sig agentSignals) callerAncestry {
	for depth := 0; depth < maxAncestryDepth; depth++ {
		if pid <= 0 {
			return callerAncestry{Verdict: ancestryNone}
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
		if pid == 1 {
			return callerAncestry{Verdict: ancestryNone}
		}
		pid = info.PPid
	}
	return callerAncestry{Verdict: ancestryUnknown, Detail: fmt.Sprintf("the process tree is deeper than %d levels", maxAncestryDepth)}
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
