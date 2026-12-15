package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// fakeTree is a process table for walkAncestry: pid to its info. A pid not in
// it can't be read.
type fakeTree map[int]procInfo

func (f fakeTree) read(pid int) (procInfo, error) {
	if p, ok := f[pid]; ok {
		return p, nil
	}
	return procInfo{}, errors.New("no such process")
}

func TestWalkAncestry(t *testing.T) {
	sig := agentProcessSignals()
	for _, tc := range []struct {
		name string
		tree fakeTree
		want ancestryVerdict
	}{
		{"terminal up to init", fakeTree{10: {PPid: 5, Argv0: "-bash"}, 5: {PPid: 1, Argv0: "sshd"}, 1: {Argv0: "/sbin/init"}}, ancestryNone},
		{"claude ancestor by argv0", fakeTree{10: {PPid: 5, Argv0: "bash"}, 5: {PPid: 1, Argv0: "claude", Exe: "/home/u/.local/share/claude/versions/2.1.346"}, 1: {}}, ancestryAgent},
		{"codex ancestor by exe", fakeTree{10: {PPid: 5}, 5: {PPid: 1, Exe: "/opt/tools/codex"}, 1: {}}, ancestryAgent},
		{"shell started with the agent marker", fakeTree{10: {PPid: 5, EnvNames: []string{"HOME", "CLAUDECODE"}}, 5: {PPid: 1}, 1: {}}, ancestryAgent},
		{"shell started with a caller key", fakeTree{10: {PPid: 1, EnvNames: []string{config.CallerKeyEnv}}, 1: {}}, ancestryAgent},
		{"a parent that can't be read", fakeTree{10: {PPid: 5}}, ancestryUnknown},
		{"a loop deeper than the walk", fakeTree{10: {PPid: 11}, 11: {PPid: 10}}, ancestryUnknown},
		{"a reparented orphan", fakeTree{10: {PPid: 0}}, ancestryNone},
		// niwa#904: a shell whose environment can't be read may hold the
		// agent's variables, so it never reads as a terminal's.
		{"an unreadable shell up to init", fakeTree{10: {PPid: 1, Argv0: "bash", Env: envUnreadable}, 1: {Env: envForeign}}, ancestryUnknown},
		{"an unreadable orphan", fakeTree{10: {PPid: 0, Env: envUnreadable}}, ancestryUnknown},
		{"an unreadable shell under an agent", fakeTree{10: {PPid: 5, Env: envUnreadable}, 5: {PPid: 1, Argv0: "claude"}, 1: {}}, ancestryAgent},
		{"an unreadable shell under a readable terminal", fakeTree{10: {PPid: 5, Env: envUnreadable}, 5: {PPid: 1, Argv0: "ghostty", EnvNames: []string{"HOME"}}, 1: {}}, ancestryUnknown},
		// The guide's way out on macOS: every same-user process above niwa
		// readable. A readable shell under login and a readable terminal app
		// is a terminal; the same shell under Terminal.app isn't.
		{"a readable shell under login and a readable terminal app", fakeTree{10: {PPid: 5, Argv0: "-zsh", EnvNames: []string{"HOME"}}, 5: {PPid: 4, Argv0: "login", Env: envForeign}, 4: {PPid: 1, Argv0: "/Applications/Ghostty.app/Contents/MacOS/ghostty", EnvNames: []string{"HOME"}}, 1: {Env: envForeign}}, ancestryNone},
		{"a readable shell under login and an unreadable terminal app", fakeTree{10: {PPid: 5, Argv0: "-zsh", EnvNames: []string{"HOME"}}, 5: {PPid: 4, Argv0: "login", Env: envForeign}, 4: {PPid: 1, Exe: "Terminal", Env: envUnreadable}, 1: {Env: envForeign}}, ancestryUnknown},
		{"another user's processes are skipped", fakeTree{10: {PPid: 5, Argv0: "-zsh", EnvNames: []string{"HOME"}}, 5: {PPid: 1, Argv0: "login", Env: envForeign}, 1: {Env: envForeign}}, ancestryNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := walkAncestry(10, tc.tree.read, sig)
			if got.Verdict != tc.want {
				t.Errorf("verdict = %v (%s), want %v", got.Verdict, got.Detail, tc.want)
			}
			if tc.want == ancestryUnknown && strings.Contains(tc.name, "unreadable") && !strings.Contains(got.Detail, "process 10") && !strings.Contains(got.Detail, "process 4 (Terminal)") {
				t.Errorf("detail = %q, want it to name the unreadable process 10", got.Detail)
			}
		})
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

// TestCallerCap_AncestryAtTheRoot: with no agent variable set, the walk
// decides. An agent ancestor or an unreadable tree holds the caller to none;
// a caller key still identifies its session either way.
func TestCallerCap_AncestryAtTheRoot(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	key := strings.Repeat("e", 64)
	if err := workspace.WriteSessionMapping(w.root, workspace.SessionMapping{SessionID: showSessionA, InstancePath: inst, Origin: workspace.MappingOriginDispatch, DispatchID: showDispatchA, Ephemeral: true, CallerKeySHA256: callerKeyHash(key)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		verdict ancestryVerdict
		caller  callerSession
		want    string // "none", "nil" or the dispatch the cap names
		reason  string
	}{
		{"terminal, nothing set", ancestryNone, callerSession{}, "nil", ""},
		{"agent ancestor, variables unset", ancestryAgent, callerSession{}, "none", "this runs in an agent session"},
		{"unreadable ancestors", ancestryUnknown, callerSession{}, "none", "can't read this process's ancestors"},
		{"agent ancestor with the session's key", ancestryAgent, callerSession{Key: key}, showDispatchA, ""},
		{"unreadable ancestors with the session's key", ancestryUnknown, callerSession{Key: key}, showDispatchA, ""},
		{"agent ancestor, a variable naming the session", ancestryAgent, callerSession{Var: showSessionA}, "none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := readCallerAncestry
			readCallerAncestry = func() callerAncestry { return callerAncestry{Verdict: tc.verdict, Detail: "test"} }
			t.Cleanup(func() { readCallerAncestry = prev })
			got := callerCapFor(t, w.root, w.root, tc.caller)
			switch {
			case tc.want == "nil":
				if got != nil {
					t.Errorf("cap = %+v, want none", got)
				}
			case tc.want == "none":
				if got == nil || got.Stripped == "" || !strings.Contains(got.Stripped, tc.reason) {
					t.Errorf("cap = %+v, want held to none saying %q", got, tc.reason)
				}
			default:
				if got == nil || got.Stripped != "" || got.DispatchID != tc.want {
					t.Errorf("cap = %+v, want the cap of dispatch %s", got, tc.want)
				}
			}
		})
	}
}
