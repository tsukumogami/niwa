package callerplace

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	placeSession = "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1"
	claudeExe    = "/home/u/.local/share/claude/versions/2.1.346"
)

// placeEnv stubs every seam Place reads: the caller's own environment, the
// walk and the terminal. Nothing is set in the test process's environment.
func placeEnv(t *testing.T, env map[string]string, anc func() AncestryVerdict, tty bool) {
	t.Helper()
	prevEnv, prevTerm := lookupEnv, terminal
	lookupEnv = func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
	terminal = func() bool { return tty }
	restore := StubAncestry(anc)
	t.Cleanup(func() {
		lookupEnv, terminal = prevEnv, prevTerm
		restore()
	})
}

func verdict(v Verdict, detail string) func() AncestryVerdict {
	return func() AncestryVerdict { return AncestryVerdict{Verdict: v, Detail: detail} }
}

// walkOver runs the real walk over tree, starting at fakeSelf.
func walkOver(tree fakeTree) func() AncestryVerdict {
	return func() AncestryVerdict { return walkAncestry(fakeSelf, tree.read, tree.ppidOf, processSignals()) }
}

// keyedRoot is a workspace root whose one dispatch-written mapping records
// key's hash.
func keyedRoot(t *testing.T, key string) string {
	t.Helper()
	root := t.TempDir()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: placeSession, Origin: workspace.MappingOriginDispatch, CallerKeySHA256: KeyHash(key)}); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestPlace_Table covers every row of the placement table: an agent
// (identified or not) when the caller's own environment or its ancestors
// mark one; unknown when nothing marks an agent but an ancestor couldn't be
// read or there is no controlling terminal; a person only with every
// ancestor read, none an agent, and a terminal.
func TestPlace_Table(t *testing.T) {
	key := strings.Repeat("a", 64)
	root := keyedRoot(t, key)
	for _, tc := range []struct {
		name     string
		env      map[string]string
		anc      func() AncestryVerdict
		tty      bool
		want     attribution.Kind
		session  string
		evidence string
	}{
		{"caller key of one mapping", map[string]string{config.CallerKeyEnv: key}, verdict(AncestryAgent, "process 5 is claude"), true, attribution.Agent, placeSession, EvidenceCallerKey},
		{"caller key decides whatever the walk says", map[string]string{config.CallerKeyEnv: key}, verdict(AncestryNone, ""), true, attribution.Agent, placeSession, EvidenceCallerKey},
		{"caller key of no mapping", map[string]string{config.CallerKeyEnv: strings.Repeat("b", 64)}, verdict(AncestryNone, ""), true, attribution.Agent, "", EvidenceUnmatchedKey},
		{"malformed caller key", map[string]string{config.CallerKeyEnv: "nope"}, verdict(AncestryNone, ""), true, attribution.Agent, "", EvidenceUnmatchedKey},
		{"empty caller key", map[string]string{config.CallerKeyEnv: ""}, verdict(AncestryNone, ""), true, attribution.Agent, "", EvidenceUnmatchedKey},
		{"an agent variable in its own environment", map[string]string{"CLAUDECODE": "1"}, verdict(AncestryNone, ""), true, attribution.Agent, "", "CLAUDECODE is set"},
		{"variables stripped, agent ancestor", nil, verdict(AncestryAgent, "process 5 is claude"), true, attribution.Agent, "", "process 5 is claude"},
		{"unreadable ancestors with a terminal", nil, verdict(AncestryUnknown, "process 5 couldn't be read"), true, attribution.Unknown, "", "process 5 couldn't be read"},
		{"unreadable ancestors without a terminal", nil, verdict(AncestryUnknown, "process 5 couldn't be read"), false, attribution.Unknown, "", "process 5 couldn't be read"},
		{"no agent ancestor, no terminal", nil, verdict(AncestryNone, ""), false, attribution.Unknown, "", EvidenceNoTerminal},
		{"no agent ancestor, a terminal", nil, verdict(AncestryNone, ""), true, attribution.Person, "", EvidenceTerminalNoAgent},
		{"agent ancestor without a terminal", nil, verdict(AncestryAgent, "process 5 is codex"), false, attribution.Agent, "", "process 5 is codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			placeEnv(t, tc.env, tc.anc, tc.tty)
			got := Place(root)
			if got.Kind != tc.want || got.Session != tc.session || got.Evidence != tc.evidence {
				t.Errorf("Place = %+v, want kind %s, session %q, evidence %q", got, tc.want, tc.session, tc.evidence)
			}
		})
	}
}

// TestPlace_NeverPersonWithoutEveryCondition: a person placement needs all
// three conditions; dropping any one never gives a person.
func TestPlace_NeverPersonWithoutEveryCondition(t *testing.T) {
	root := t.TempDir()
	for _, v := range []Verdict{AncestryNone, AncestryAgent, AncestryUnknown} {
		for _, tty := range []bool{false, true} {
			for _, env := range []map[string]string{nil, {"CLAUDECODE": "1"}} {
				placeEnv(t, env, verdict(v, "x"), tty)
				got := Place(root)
				wantPerson := v == AncestryNone && tty && env == nil
				if got.IsPerson() != wantPerson {
					t.Errorf("verdict %v, terminal %v, env %v: Place = %+v", v, tty, env, got)
				}
			}
		}
	}
}

// TestPlace_StrippedAgent: an agent that unsets every variable it was given
// still runs under its tool shell and the agent process, so it places as an
// agent.
func TestPlace_StrippedAgent(t *testing.T) {
	tree := fakeTree{
		10: {PPid: 5, Argv0: "/bin/bash", EnvNames: []string{"HOME", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"}},
		5:  {PPid: 1, Argv0: "claude", Exe: claudeExe},
		1:  {},
	}.with()
	placeEnv(t, map[string]string{"HOME": "/h"}, walkOver(tree), true)
	if got := Place(t.TempDir()); got.Kind != attribution.Agent {
		t.Errorf("Place = %+v, want an agent", got)
	}
}

// TestPlace_ExecEnvI: `exec env -i niwa ...` in an agent's tool shell
// replaces the shell, so niwa's parent is the agent process itself and its
// own environment is empty. With argv[0] rewritten, the agent is still found
// by its executable's place under the versioned install. Run from a
// subshell instead, the tool shell above still started with the agent's
// variables.
func TestPlace_ExecEnvI(t *testing.T) {
	for name, tree := range map[string]fakeTree{
		"exec in the tool shell": {10: {PPid: 1, Argv0: "2.1.346", Comm: "2.1.346", Exe: claudeExe}, 1: {}},
		"from a subshell":        {10: {PPid: 5, Argv0: "env"}, 5: {PPid: 4, Argv0: "/bin/bash", EnvNames: []string{"CLAUDECODE"}}, 4: {PPid: 1, Argv0: "worker", Exe: claudeExe}, 1: {}},
	} {
		t.Run(name, func(t *testing.T) {
			placeEnv(t, map[string]string{}, walkOver(tree.with()), true)
			if got := Place(t.TempDir()); got.Kind != attribution.Agent {
				t.Errorf("Place = %+v, want an agent", got)
			}
		})
	}
}

// TestPlace_WithheldAncestorsLeaveAPerson: a person at a desktop or ssh
// terminal has ancestors the kernel withholds from them (their own
// systemd --user, sshd's per-user session process). Those are skipped, so
// the person still places as a person.
func TestPlace_WithheldAncestorsLeaveAPerson(t *testing.T) {
	for name, tree := range map[string]fakeTree{
		"desktop terminal": {10: {PPid: 6, Argv0: "-bash"}, 6: {PPid: 4, Argv0: "/usr/libexec/gnome-terminal-server"}, 4: {PPid: 1, Argv0: "/usr/lib/systemd/systemd", Comm: "systemd", Withheld: true}, 1: {Argv0: "/sbin/init"}},
		"ssh session":      {10: {PPid: 6, Argv0: "-bash"}, 6: {PPid: 3, Argv0: "sshd-session: u@pts/0", Comm: "sshd-session", Withheld: true}, 3: {PPid: 1, Argv0: "sshd-session: u [priv]", Withheld: true}, 1: {Argv0: "/sbin/init"}},
	} {
		t.Run(name, func(t *testing.T) {
			placeEnv(t, map[string]string{}, walkOver(tree.with()), true)
			if got := Place(t.TempDir()); got.Kind != attribution.Person {
				t.Errorf("Place = %+v, want a person", got)
			}
		})
	}
}

// TestPlace_EvidenceHoldsNoValue: the evidence names what placed the caller,
// never a value from an environment.
func TestPlace_EvidenceHoldsNoValue(t *testing.T) {
	key := strings.Repeat("c", 64)
	for _, env := range []map[string]string{
		{config.CallerKeyEnv: key},
		{config.CallerKeyEnv: "secret-not-a-key"},
		{"CLAUDECODE": "secret-value"},
	} {
		placeEnv(t, env, verdict(AncestryNone, ""), true)
		got := Place(keyedRoot(t, key))
		if strings.Contains(got.Evidence, "secret") || strings.Contains(got.Evidence, key) {
			t.Errorf("evidence %q holds a value", got.Evidence)
		}
	}
}

func TestKeySession(t *testing.T) {
	root := t.TempDir()
	key, copied := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, m := range []workspace.SessionMapping{
		{SessionID: "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: KeyHash(key)},
		// A mapping copied under another id identifies nobody.
		{SessionID: "a2a2a2a2-2222-4222-8222-a2a2a2a2a2a2", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: KeyHash(copied)},
		{SessionID: "a3a3a3a3-3333-4333-8333-a3a3a3a3a3a3", Origin: workspace.MappingOriginDispatch, CallerKeySHA256: KeyHash(copied)},
		// A hook-written mapping never identifies a caller.
		{SessionID: "a4a4a4a4-4444-4444-8444-a4a4a4a4a4a4", CallerKeySHA256: KeyHash(strings.Repeat("c", 64))},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, key, want, reason string }{
		{"matching key", key, "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", ""},
		{"no key", "", "", "no caller key is set"},
		{"malformed key", "ABC", "", "isn't one niwa dispatch mints"},
		{"unknown key", strings.Repeat("d", 64), "", "matches no session"},
		{"key of two mappings", copied, "", "more than one"},
		{"key of a hook mapping", strings.Repeat("c", 64), "", "matches no session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, reason := KeySession(root, tc.key)
			if id != tc.want || !strings.Contains(reason, tc.reason) {
				t.Errorf("= %q, %q; want %q, a reason saying %q", id, reason, tc.want, tc.reason)
			}
		})
	}
}
