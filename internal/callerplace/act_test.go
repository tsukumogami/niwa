package callerplace

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// foundIn is what Find gathers for a caller placeEnv stubs, called by cron.
func foundIn(t *testing.T, root string, env map[string]string, anc func() AncestryVerdict, tty bool) Found {
	t.Helper()
	placeEnv(t, env, anc, tty)
	prev := asker
	asker = func() string { return "cron" }
	t.Cleanup(func() { asker = prev })
	return Find(root)
}

// TestWhoseAct: the act is the person's unless an agent session was detected,
// and a person's evidence says what niwa found.
func TestWhoseAct(t *testing.T) {
	key := strings.Repeat("a", 64)
	root := keyedRoot(t, key)
	const unread = "process 5's environment couldn't be read"
	none, agentUp := verdict(AncestryNone, ""), verdict(AncestryAgent, "process 5 is claude")
	for _, tc := range []struct {
		name string
		env  map[string]string
		anc  func() AncestryVerdict
		tty  bool
		want attribution.Attribution
	}{
		{"a terminal, no agent", nil, none, true, attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}},
		{"no terminal, no agent", nil, none, false, attribution.Attribution{Kind: attribution.Person, Evidence: "no controlling terminal, no agent detected; asked by cron"}},
		{"a terminal, a process unread", nil, verdict(AncestryUnknown, unread), true, attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent detected; asked by cron; " + unread}},
		{"no terminal, a process unread", nil, verdict(AncestryUnknown, unread), false, attribution.Attribution{Kind: attribution.Person, Evidence: "no controlling terminal, no agent detected; asked by cron; " + unread}},
		{"empty variables", map[string]string{"CLAUDECODE": "", config.CallerKeyEnv: ""}, none, true, attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}},
		{"empty variables, an agent above", map[string]string{"CLAUDECODE": "", config.CallerKeyEnv: ""}, agentUp, true, attribution.Attribution{Kind: attribution.Agent, Evidence: "process 5 is claude"}},
		{"an agent above", nil, agentUp, true, attribution.Attribution{Kind: attribution.Agent, Evidence: "process 5 is claude"}},
		{"an agent variable", map[string]string{"CLAUDECODE": "1"}, none, true, attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}},
		{"Codex's variable, no terminal", map[string]string{CodexThreadEnv: "t"}, none, false, attribution.Attribution{Kind: attribution.Agent, Evidence: "CODEX_THREAD_ID is set"}},
		{"Codex's variable, a process unread", map[string]string{CodexThreadEnv: "t"}, verdict(AncestryUnknown, unread), true, attribution.Attribution{Kind: attribution.Agent, Evidence: "CODEX_THREAD_ID is set"}},
		{"Codex's variable, codex above", map[string]string{CodexThreadEnv: "t"}, verdict(AncestryAgent, "process 5 is codex"), true, attribution.Attribution{Kind: attribution.Agent, Evidence: "process 5 is codex"}},
		{"Codex's variable, empty", map[string]string{CodexThreadEnv: ""}, none, true, attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}},
		{"a caller key of one session", map[string]string{config.CallerKeyEnv: key}, none, false, attribution.Attribution{Kind: attribution.Agent, Session: placeSession, Evidence: EvidenceCallerKey}},
		{"a caller key of none", map[string]string{config.CallerKeyEnv: "nope"}, none, true, attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceUnmatchedKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := WhoseAct(foundIn(t, root, tc.env, tc.anc, tc.tty))
			if got != tc.want {
				t.Errorf("act = %+v\nwant %+v", got, tc.want)
			}
			if err := got.Check(workspace.ValidSessionID); err != nil {
				t.Errorf("the act can't stand in a record: %v", err)
			}
		})
	}
}

// The variable's name alone comes back, the first by name when there are more,
// and an empty one counts as held.
func TestOwnAgentVariable(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"none", map[string]string{"PATH": "/bin"}, ""},
		{"Claude Code's", map[string]string{"CLAUDECODE": "1"}, "CLAUDECODE"},
		{"an empty one", map[string]string{"CLAUDECODE": ""}, "CLAUDECODE"},
		{"Codex's", map[string]string{CodexThreadEnv: "t"}, CodexThreadEnv},
		{"the caller key", map[string]string{config.CallerKeyEnv: "secret"}, config.CallerKeyEnv},
		{"more than one", map[string]string{config.CallerKeyEnv: "secret", CodexThreadEnv: "t", "CLAUDECODE": "1"}, "CLAUDECODE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			placeEnv(t, tc.env, verdict(AncestryNone, ""), true)
			if got := OwnAgentVariable(); got != tc.want {
				t.Errorf("OwnAgentVariable() = %q, want %q", got, tc.want)
			}
		})
	}
}

// Whatever the program is called and however long the reason, a person's
// evidence can stand in a record.
func TestWhoseAct_EvidenceFitsARecord(t *testing.T) {
	for _, f := range []Found{
		{},
		{Asker: "a\nb\x1b[31m\x7f\xff"},
		{Asker: strings.Repeat("字", 100), Unread: strings.Repeat("é", 400)},
		{Terminal: true, Unread: "process 5 couldn't be read (open /proc/5/stat:\nno such process)"},
	} {
		a := WhoseAct(f)
		if err := a.Check(nil); err != nil || !a.IsPerson() || !strings.Contains(a.Evidence, "asked by ") {
			t.Errorf("WhoseAct(%+v) = %+v, %v", f, a, err)
		}
	}
	if a := WhoseAct(Found{}); !strings.Contains(a.Evidence, "a program niwa couldn't name") {
		t.Errorf("evidence = %q", a.Evidence)
	}
}

// Find's walk goes on above a process whose environment alone couldn't be
// read, and ends, still undecided, at one that can't be read at all or whose
// pid may have been reused. Place's walk ends at all three.
func TestWalkWholeAncestry(t *testing.T) {
	hidden := ProcInfo{PPid: 5, Start: 900, EnvUnreadable: true, Comm: "sudo"}
	claude := ProcInfo{PPid: 1, Start: 500, Comm: "claude"}
	first := ProcInfo{Start: 1, Comm: "init"}
	for _, tc := range []struct {
		name   string
		tree   fakeTree
		want   Verdict
		detail string
		place  Verdict
	}{
		{"every process read", fakeTree{10: {PPid: 1, Start: 900}, 1: first}, AncestryNone, "", AncestryNone},
		{"an environment unread, nothing above", fakeTree{10: hidden, 5: {PPid: 1, Start: 500}, 1: first}, AncestryUnknown, "process 10's environment couldn't be read", AncestryUnknown},
		{"two unread, the first is named", fakeTree{10: hidden, 5: {PPid: 1, Start: 500, EnvUnreadable: true}, 1: first}, AncestryUnknown, "process 10's environment couldn't be read", AncestryUnknown},
		{"an agent above an unread environment", fakeTree{10: hidden, 5: claude, 1: first}, AncestryAgent, "process 5 is claude", AncestryUnknown},
		{"an agent's variable above an unread environment", fakeTree{10: hidden, 5: {PPid: 1, Start: 500, EnvNames: []string{"CLAUDECODE"}}, 1: first}, AncestryAgent, "process 5 started with CLAUDECODE set", AncestryUnknown},
		{"an unread environment, then a process that can't be read", fakeTree{10: hidden}, AncestryUnknown, "process 10's environment couldn't be read", AncestryUnknown},
		{"a process that can't be read", fakeTree{10: {PPid: 5, Start: 900}}, AncestryUnknown, "process 5 couldn't be read", AncestryUnknown},
		{"a pid that may have been reused", fakeTree{10: {PPid: 5, Start: 900}, 5: {PPid: 1, Start: 950, Comm: "claude"}, 1: first}, AncestryUnknown, "its pid may have been reused", AncestryUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := tc.tree.with()
			got := walkWholeAncestry(fakeSelf, tree.read, tree.ppidOf, processSignals())
			if got.Verdict != tc.want || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("Find's walk = %+v, want %v with %q", got, tc.want, tc.detail)
			}
			if got := walkAncestry(fakeSelf, tree.read, tree.ppidOf, processSignals()); got.Verdict != tc.place {
				t.Errorf("Place's walk = %+v, want %v", got, tc.place)
			}
		})
	}
}

// The program that asked is this process's parent, read for real.
func TestAsker(t *testing.T) {
	if os.Getenv("NIWA_TEST_ASKER") != "" {
		if got := asker(); got != "sh" && got != "dash" && got != "bash" && got != "busybox" {
			t.Errorf("asker = %q, want the shell that started this", got)
		}
		return
	}
	// The trailing command keeps the shell from handing its process over.
	cmd := exec.Command("/bin/sh", "-c", `"$0" -test.run='^TestAsker$' -test.count=1; s=$?; exit $s`, os.Args[0])
	cmd.Env = append(os.Environ(), "NIWA_TEST_ASKER=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
