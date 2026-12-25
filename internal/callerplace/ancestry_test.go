package callerplace

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// fakeTree is a process table for walkAncestry: pid to its info. A pid not in
// it can't be read. The walk starts at fakeSelf, whose parent is 10.
type fakeTree map[int]ProcInfo

const fakeSelf = 100

func (f fakeTree) read(pid int) (ProcInfo, error) {
	if p, ok := f[pid]; ok {
		return p, nil
	}
	return ProcInfo{}, errors.New("no such process")
}

// with adds the caller's own process under 10 to the tree.
func (f fakeTree) with() fakeTree {
	out := fakeTree{fakeSelf: {PPid: 10, Start: 1000}}
	for k, v := range f {
		out[k] = v
	}
	return out
}

// ppidOf is the walk's re-check of the caller's parent: unchanged.
func (f fakeTree) ppidOf() int { return f[fakeSelf].PPid }

func TestWalkAncestry(t *testing.T) {
	sig := processSignals()
	const claudeExe = "/home/u/.local/share/claude/versions/2.1.346"
	for _, tc := range []struct {
		name   string
		tree   fakeTree
		want   Verdict
		detail string
	}{
		{"terminal up to init", fakeTree{10: {PPid: 5, Argv0: "-bash"}, 5: {PPid: 1, Argv0: "sshd"}, 1: {Argv0: "/sbin/init"}}, AncestryNone, ""},
		{"claude ancestor by argv0", fakeTree{10: {PPid: 5, Argv0: "bash"}, 5: {PPid: 1, Argv0: "claude", Exe: claudeExe}, 1: {}}, AncestryAgent, "process 5 is claude"},
		{"codex ancestor by exe", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Exe: "/opt/tools/codex"}, 1: {}}, AncestryAgent, "process 5 is codex"},
		{"claude ancestor by command name", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Comm: "claude"}, 1: {}}, AncestryAgent, "process 5 is claude"},
		// Claude Code's native install names its binary for the version, so
		// with argv[0] rewritten only the executable's directory says claude.
		{"claude by its versioned install, argv0 rewritten", fakeTree{10: {PPid: 5, Argv0: "bash"}, 5: {PPid: 1, Argv0: "worker", Comm: "2.1.346", Exe: claudeExe}, 1: {}}, AncestryAgent, "process 5 is claude"},
		// A binary replaced on disk while it runs reads "<path> (deleted)".
		{"codex replaced on disk", fakeTree{10: {PPid: 1, Exe: "/opt/tools/codex (deleted)"}, 1: {}}, AncestryAgent, "process 10 is codex"},
		{"versioned install replaced on disk", fakeTree{10: {PPid: 1, Argv0: "x", Exe: claudeExe + " (deleted)"}, 1: {}}, AncestryAgent, "process 10 is claude"},
		{"a versions directory of something else", fakeTree{10: {PPid: 1, Exe: "/opt/node/versions/20.1.0"}, 1: {}}, AncestryNone, ""},
		{"shell started with the agent marker", fakeTree{10: {PPid: 5, EnvNames: []string{"HOME", "CLAUDECODE"}}, 5: {PPid: 1}, 1: {}}, AncestryAgent, "process 10 started with CLAUDECODE set"},
		{"shell started with a caller key", fakeTree{10: {PPid: 1, EnvNames: []string{config.CallerKeyEnv}}, 1: {}}, AncestryAgent, "started with " + config.CallerKeyEnv + " set"},
		{"a parent that can't be read", fakeTree{10: {PPid: 5}}, AncestryUnknown, "process 5 couldn't be read"},
		{"a loop deeper than the walk", fakeTree{10: {PPid: 11}, 11: {PPid: 10}}, AncestryUnknown, "deeper than"},
		{"a reparented orphan", fakeTree{10: {PPid: 0}}, AncestryNone, ""},
		// The caller's own process whose environment couldn't be read.
		{"an own ancestor with an unreadable environment", fakeTree{10: {PPid: 5}, 5: {PPid: 1, EnvUnreadable: true}, 1: {}}, AncestryUnknown, "process 5's environment couldn't be read"},
		// A withheld ancestor (systemd --user, sshd's session process) is
		// skipped like another user's.
		{"withheld ancestors are skipped", fakeTree{10: {PPid: 5, Argv0: "-bash"}, 5: {PPid: 4, Argv0: "sshd-session", Withheld: true}, 4: {PPid: 1, Argv0: "/lib/systemd/systemd", Withheld: true}, 1: {}}, AncestryNone, ""},
		// Skipping never stops the walk: a claude above a withheld process
		// is still found.
		{"a withheld process between the caller and claude", fakeTree{10: {PPid: 5, Argv0: "nodump"}, 5: {PPid: 4, Argv0: "wrapper", Withheld: true}, 4: {PPid: 1, Argv0: "claude"}, 1: {}}, AncestryAgent, "process 4 is claude"},
		// A withheld process is checked by name before it is skipped.
		{"a withheld process named claude", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Argv0: "claude", Withheld: true}, 1: {}}, AncestryAgent, "process 5 is claude"},
		{"a withheld process with comm claude", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Comm: "claude", Withheld: true}, 1: {}}, AncestryAgent, "process 5 is claude"},
		// Withheld with its command name and line hidden too: nothing about
		// it can be checked.
		{"a withheld process with its names hidden", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Withheld: true, EnvUnreadable: true}, 1: {}}, AncestryUnknown, "environment couldn't be read"},
		// A parent that started after its child is a reused pid: the real
		// parent exited and its pid went to an unrelated process.
		{"a parent started after its child", fakeTree{10: {PPid: 5, Start: 900}, 5: {PPid: 1, Start: 950}, 1: {}}, AncestryUnknown, "process 5 started after its child 10"},
		{"a reused pid as the caller's parent", fakeTree{10: {PPid: 1, Start: 2000}, 1: {}}, AncestryUnknown, "process 10 started after its child 100"},
		// A program opened from the desktop has at most one ordinary process of
		// the same user between it and the system's own, such as the Finder or
		// what opens the login items. It starts with no variables.
		{"opened by an ordinary process", fakeTree{10: {PPid: 1, Argv0: "/System/opener", Comm: "opener", Exe: "/System/opener"}, 1: {Argv0: "/sbin/launchd", Withheld: true}}, AncestryNone, ""},
		{"opened by a process with an agent's variable", fakeTree{10: {PPid: 1, Argv0: "/System/opener", Comm: "opener", Exe: "/System/opener", EnvNames: []string{"CLAUDECODE"}}, 1: {Argv0: "/sbin/launchd", Withheld: true}}, AncestryAgent, "process 10 started with CLAUDECODE set"},
		{"opened by a process whose environment can't be read", fakeTree{10: {PPid: 1, Argv0: "/System/opener", Comm: "opener", Exe: "/System/opener", EnvUnreadable: true}, 1: {Argv0: "/sbin/launchd", Withheld: true}}, AncestryUnknown, "process 10's environment couldn't be read"},
		// In a container the agent itself can be the first process.
		{"claude as the first process", fakeTree{10: {PPid: 1, Argv0: "bash"}, 1: {Argv0: "claude"}}, AncestryAgent, "process 1 is claude"},
		{"a parent started with its child", fakeTree{10: {PPid: 5, Start: 900}, 5: {PPid: 1, Start: 900}, 1: {}}, AncestryNone, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := tc.tree.with()
			got := walkAncestry(fakeSelf, tree.read, tree.ppidOf, sig)
			if got.Verdict != tc.want || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("verdict = %v (%s), want %v saying %q", got.Verdict, got.Detail, tc.want, tc.detail)
			}
		})
	}
}

// TestWalkAncestry_CallerItselfIsNotClassified: the caller's own process is
// read for its parent and start time only; its variables are the caller's
// to change, and Place reads them directly.
func TestWalkAncestry_CallerItselfIsNotClassified(t *testing.T) {
	tree := fakeTree{fakeSelf: {PPid: 1, Start: 10, Argv0: "claude", EnvNames: []string{"CLAUDECODE"}}, 1: {}}
	if got := walkAncestry(fakeSelf, tree.read, tree.ppidOf, processSignals()); got.Verdict != AncestryNone {
		t.Errorf("verdict = %v (%s), want none", got.Verdict, got.Detail)
	}
	if got := walkAncestry(fakeSelf, fakeTree{}.read, func() int { return 0 }, processSignals()); got.Verdict != AncestryUnknown {
		t.Errorf("an unreadable caller reads %v, want unknown", got.Verdict)
	}
}

// TestWalkAncestry_ParentChangedDuringWalk: a caller reparented while the
// walk ran may have had its tree spliced, so the walk gives unknown.
func TestWalkAncestry_ParentChangedDuringWalk(t *testing.T) {
	// The walk ends at process 1, or at one with no parent.
	for _, top := range []fakeTree{{10: {PPid: 1}, 1: {}}, {10: {PPid: 0}}} {
		tree := top.with()
		got := walkAncestry(fakeSelf, tree.read, func() int { return 1 }, processSignals())
		if got.Verdict != AncestryUnknown || !strings.Contains(got.Detail, "changed from 10 to 1") {
			t.Errorf("verdict = %v (%s), want unknown naming the change", got.Verdict, got.Detail)
		}
	}
}

// TestEnvNamesOf: only names come out of an environment block, never a value.
func TestEnvNamesOf(t *testing.T) {
	block := []byte("A=1\x00NIWA_CALLER_KEY=secretvalue\x00=bad\x00noequals\x00B=x=y\x00")
	got := envNamesOf(block)
	if want := []string{"A", "NIWA_CALLER_KEY", "B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
	for _, n := range got {
		if strings.Contains(n, "secret") {
			t.Errorf("a value leaked into the names: %q", n)
		}
	}
}

// TestStubAncestry: the stub decides Ancestry until it is restored.
func TestStubAncestry(t *testing.T) {
	restore := StubAncestry(func() AncestryVerdict { return AncestryVerdict{Verdict: AncestryAgent, Detail: "stub"} })
	if got := Ancestry(); got.Detail != "stub" {
		t.Errorf("Ancestry = %+v, want the stub", got)
	}
	restore()
	if got := Ancestry(); got.Detail == "stub" {
		t.Error("the stub outlived its restore")
	}
}
