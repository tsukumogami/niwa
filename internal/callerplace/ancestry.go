// Package callerplace places niwa's caller: whether it runs in an agent
// session, and which one, from facts the caller didn't choose. It holds the
// ancestor walk and the caller key lookup dispatch reads (Ancestry,
// KeySession), the controlling-terminal check (Terminal), the composition of
// the three into an attribution (Place), its fallback to an agent's own
// session record (PlaceWithSessionRecord), what a caller's claim leaves of one
// (Narrow), and the dispatch subtree under a session (Subtree). Find and
// WhoseAct say whose act a launch or a grant change is.
//
// Every one of them reads only the names of the variables an ancestor started
// with, never a value. For Place any failure places the caller as an agent or
// unknown, never as a person. WhoseAct's default is the person: only a
// detected agent makes the act an agent's.
package callerplace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
)

// Agent ancestry: whether niwa runs inside an agent session, read from its
// process ancestors rather than its own environment.
//
// A caller can unset every variable an agent sets, and a Codex session sets
// none of those the walk looks for (Find reads the one it does set), so either
// one read as a plain terminal. Its ancestors are not the
// caller's to change: the agent process that ran the command is still above
// it, and the shell the agent started still holds the agent's variables in
// the environment it started with.

// Verdict is what the walk found.
type Verdict int

const (
	// AncestryNone: every ancestor was read and none is an agent.
	AncestryNone Verdict = iota
	// AncestryAgent: an ancestor is an agent process, or started with an
	// agent's variable set.
	AncestryAgent
	// AncestryUnknown: the ancestors couldn't be read (a platform without the
	// process information, a process that vanished mid-walk, a tree deeper
	// than the walk goes, a pid that may have been reused, the caller's own
	// process whose environment couldn't be read).
	AncestryUnknown
)

// AncestryVerdict is the verdict and, for the reasons dispatch prints, what
// decided it.
type AncestryVerdict struct {
	Verdict Verdict
	Detail  string
}

// ProcInfo is what the walk reads about one process. EnvNames holds only the
// names of the variables the process started with: no reader keeps, logs or
// even returns a value.
type ProcInfo struct {
	PPid int
	// Start is when the process started, in the platform's own units. Only
	// the order matters: a parent never starts after its child, so a parent
	// that did is a reused pid.
	Start    uint64
	Argv0    string
	Comm     string
	Exe      string
	EnvNames []string
	// Withheld: the kernel withholds this process's environment from every
	// process of the caller's user (see withheldFromSameUser in the platform
	// reader). Its names are absent, as another user's are; the walk still
	// checks its command name and argv[0] and goes on above it.
	Withheld bool
	// EnvUnreadable: the process is the caller's own to read, or one withheld
	// whose command name and line are hidden too, and its environment
	// couldn't be read. The walk reads it as unknown.
	EnvUnreadable bool
}

// agentSignals is what marks an ancestor as an agent: its executable, its
// command name or its argv[0] is an agent binary, its executable sits under
// an agent's versioned install directory, or it started with one of these
// names set.
type agentSignals struct {
	binaries    map[string]bool
	installDirs []string
	envNames    map[string]bool
}

// agentInstallDirs are the trailing directories of an agent's versioned
// install, relative to wherever the install lives. Claude Code's native
// install keeps one binary per version, named for the version
// (`.../claude/versions/2.1.346`), so its executable's name matches no
// binary and only its argv[0] says claude, and argv[0] is the process's to
// rewrite. The executable's path is not.
var agentInstallDirs = []string{filepath.Join("claude", "versions")}

// MaxAncestryDepth bounds the walk. A tree deeper than this reads as
// unknown.
const MaxAncestryDepth = 128

// readAncestry is the walk Ancestry runs. Tests replace it through
// StubAncestry.
var readAncestry = func() AncestryVerdict {
	return walkAncestry(os.Getpid(), walkReader(), os.Getppid, processSignals())
}

// readWholeAncestry is the walk Find runs: Ancestry's, but it goes on above a
// process whose environment alone couldn't be read. StubAncestry replaces it
// too.
var readWholeAncestry = func() AncestryVerdict {
	return walkWholeAncestry(os.Getpid(), walkReader(), os.Getppid, processSignals())
}

// ancestryStop is the process a walk stops at, or 0 for none.
var ancestryStop int

// StopAncestryAt makes every walk end at process pid. A pid of 0 or less stops
// none. Only niwa's own functional test build calls it, once as the command
// starts, so no build tag or environment variable of a program that uses niwa
// as a library can shorten a walk.
func StopAncestryAt(pid int) { ancestryStop = pid }

// walkReader is the process reader a walk uses. Only the functional test
// build sets a stop: the walk ends at the suite's own process, as if it were
// the top of the tree.
func walkReader() func(int) (ProcInfo, error) {
	stop := ancestryStop
	if stop <= 0 {
		return ReadProc
	}
	return func(pid int) (ProcInfo, error) {
		if pid == stop {
			return ProcInfo{}, nil
		}
		return ReadProc(pid)
	}
}

// Ancestry walks this process's ancestors: none, agent, or unknown, with the
// detail dispatch prints.
func Ancestry() AncestryVerdict { return readAncestry() }

// EnvAncestry walks this process's ancestors for one started with any of
// names set, reading names only, as Ancestry does. It looks for nothing
// else: an agent binary among the ancestors is no match. niwa watch decide
// uses it to find a staged session above a command run through a wrapper
// that dropped the staged-session variable.
func EnvAncestry(names ...string) AncestryVerdict {
	sig := agentSignals{envNames: make(map[string]bool, len(names))}
	for _, n := range names {
		sig.envNames[n] = true
	}
	return walkAncestry(os.Getpid(), walkReader(), os.Getppid, sig)
}

// StubAncestry makes Ancestry and Find's own walk return what f returns until
// the returned function restores them. A test binary that runs from inside an agent
// session uses it so its own ancestors don't decide what it tests.
func StubAncestry(f func() AncestryVerdict) (restore func()) { return StubWalks(f, f) }

// StubWalks is StubAncestry with what each walk returns: Ancestry's, and
// Find's, which goes on above a process whose environment couldn't be read.
func StubWalks(ancestry, find func() AncestryVerdict) (restore func()) {
	prev, prevWhole := readAncestry, readWholeAncestry
	readAncestry, readWholeAncestry = ancestry, find
	return func() { readAncestry, readWholeAncestry = prev, prevWhole }
}

// processSignals gathers every launchable agent's binary and session
// variables, plus the caller key's name.
func processSignals() agentSignals {
	s := agentSignals{binaries: map[string]bool{}, installDirs: agentInstallDirs, envNames: map[string]bool{config.CallerKeyEnv: true}}
	for _, ag := range agent.All() {
		spec, ok := agentplan.For(ag).LaunchSpec()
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

// agentBinary is the agent binary info runs, by its argv[0], command name or
// executable, or its executable's place under a versioned install. "" when
// it runs none.
func (s agentSignals) agentBinary(info ProcInfo) string {
	// A binary replaced on disk while it runs reads as "<path> (deleted)".
	exe := strings.TrimSuffix(info.Exe, " (deleted)")
	for _, name := range []string{info.Argv0, info.Comm, exe} {
		if base := filepath.Base(name); name != "" && s.binaries[base] {
			return base
		}
	}
	if exe != "" {
		dir := string(filepath.Separator) + filepath.Dir(exe)
		for _, d := range s.installDirs {
			if strings.HasSuffix(dir, string(filepath.Separator)+d) {
				return filepath.Base(filepath.Dir(d))
			}
		}
	}
	return ""
}

// embeddedTools are the search tools Claude Code runs from its own binary,
// naming the tool in argv[0], as the shell functions it writes to its shell
// snapshots do. A tool missing here counts as Claude Code, so
// a caller that keeps something while one runs errs toward keeping it.
var embeddedTools = map[string]bool{"bfs": true, "rg": true, "ugrep": true}

// RunsClaude reports whether info is a process running Claude Code, by the
// signs the walk knows its binary by. A search tool run from that binary
// isn't one.
func RunsClaude(info ProcInfo) bool {
	if embeddedTools[filepath.Base(info.Argv0)] {
		return false
	}
	return agentSignals{binaries: map[string]bool{"claude": true}, installDirs: agentInstallDirs}.agentBinary(info) == "claude"
}

// walkAncestry reads self, then each ancestor up to the first process with
// no parent. self itself isn't classified: its own environment is the
// caller's to change, and the caller reads it directly.
//
// A process that can't be read, or whose start time is later than its
// child's (its pid was reused after the real parent exited), ends the walk
// as unknown, so two unrelated processes are never read as one line. When
// the walk ends, self's parent must still be the one it started from (ppid),
// or a reparent mid-walk could have spliced the tree.
//
// A withheld ancestor (another user's process, or one the kernel withholds
// from every same-user reader) is checked by its argv[0], command name and
// executable, then skipped: the walk always reads on above it.
func walkAncestry(self int, read func(int) (ProcInfo, error), ppid func() int, sig agentSignals) AncestryVerdict {
	return walk(self, read, ppid, sig, false)
}

// walkWholeAncestry is walkAncestry, except that a process whose environment
// alone couldn't be read doesn't end it: its parent is known, so the walk
// reads on. An agent above it is found, and with none the verdict is unknown,
// naming the first such process. A process that can't be read at all, or
// whose pid may have been reused, has no known parent and still ends the walk.
// Find needs this because what it can't tell counts as the person's: stopping at
// the first such process would miss an agent above it.
func walkWholeAncestry(self int, read func(int) (ProcInfo, error), ppid func() int, sig agentSignals) AncestryVerdict {
	return walk(self, read, ppid, sig, true)
}

// walk is walkAncestry, or walkWholeAncestry when past is set: the walk then
// goes on above a process whose environment alone couldn't be read.
func walk(self int, read func(int) (ProcInfo, error), ppid func() int, sig agentSignals, past bool) AncestryVerdict {
	unread := ""
	// end is the verdict of a walk that found no agent.
	end := func(v AncestryVerdict) AncestryVerdict {
		if unread != "" {
			return AncestryVerdict{Verdict: AncestryUnknown, Detail: unread}
		}
		return v
	}
	me, err := read(self)
	if err != nil {
		return AncestryVerdict{Verdict: AncestryUnknown, Detail: fmt.Sprintf("process %d couldn't be read (%v)", self, err)}
	}
	child, childPid := me, self
	pid := me.PPid
	for depth := 0; depth < MaxAncestryDepth; depth++ {
		if pid <= 0 {
			return end(endOfWalk(me.PPid, ppid))
		}
		info, err := read(pid)
		if err != nil {
			return end(AncestryVerdict{Verdict: AncestryUnknown, Detail: fmt.Sprintf("process %d couldn't be read (%v)", pid, err)})
		}
		if info.Start > child.Start {
			return end(AncestryVerdict{Verdict: AncestryUnknown, Detail: fmt.Sprintf("process %d started after its child %d, so its pid may have been reused", pid, childPid)})
		}
		if bin := sig.agentBinary(info); bin != "" {
			return AncestryVerdict{Verdict: AncestryAgent, Detail: fmt.Sprintf("process %d is %s", pid, bin)}
		}
		if info.EnvUnreadable {
			detail := fmt.Sprintf("process %d's environment couldn't be read", pid)
			if !past {
				return AncestryVerdict{Verdict: AncestryUnknown, Detail: detail}
			}
			if unread == "" {
				unread = detail
			}
		}
		for _, n := range info.EnvNames {
			if sig.envNames[n] {
				return AncestryVerdict{Verdict: AncestryAgent, Detail: fmt.Sprintf("process %d started with %s set", pid, n)}
			}
		}
		if pid == 1 {
			return end(endOfWalk(me.PPid, ppid))
		}
		child, childPid = info, pid
		pid = info.PPid
	}
	return end(AncestryVerdict{Verdict: AncestryUnknown, Detail: fmt.Sprintf("the process tree is deeper than %d levels", MaxAncestryDepth)})
}

// endOfWalk is the verdict of a walk that reached the top with no agent: none,
// unless the caller's parent changed while the walk ran.
func endOfWalk(started int, ppid func() int) AncestryVerdict {
	if now := ppid(); now != started {
		return AncestryVerdict{Verdict: AncestryUnknown, Detail: fmt.Sprintf("the parent process changed from %d to %d during the walk, so a pid may have been reused", started, now)}
	}
	return AncestryVerdict{Verdict: AncestryNone}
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
