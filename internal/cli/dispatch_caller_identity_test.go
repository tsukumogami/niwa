package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Everything dispatch reads to identify a caller in an agent session is set
// by the caller. These tests pin the routes by which a caller could choose
// its own cap, and that each one holds the child to none, while an
// operator's plain-terminal dispatch and a session dispatch really started
// keep their caps.

const (
	// victimSessionID is a session niwa dispatched holding merge-pr, whose
	// identity a caller tries to take.
	victimSessionID  = "c4c4c4c4-4444-4444-8444-c4c4c4c4c4c4"
	victimDispatchID = "d5d5d5d5-5555-4555-8555-d5d5d5d5d5d5"
	// madeUpSessionID is a well-formed session id no mapping names.
	madeUpSessionID = "f6f6f6f6-6666-4666-8666-f6f6f6f6f6f6"
)

// grantedVictimInstance installs the instance the victim session runs in:
// its dispatch's record holds merge-pr, and the dispatch-written mapping
// names the victim session. It returns the instance's path.
func grantedVictimInstance(t *testing.T, root string) string {
	t.Helper()
	inst := installedInstance(t, root, "test-ws-victim", "")
	writeShowRecord(t, inst, showRecord(victimDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	m := workspace.SessionMapping{SessionID: victimSessionID, InstancePath: inst, Origin: workspace.MappingOriginDispatch, DispatchID: victimDispatchID, Ephemeral: true, CallerKeySHA256: callerKeyHash(victimCallerKey)}
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
	return inst
}

// victimCallerKey is the caller key the victim session was dispatched with.
// Only the victim's own tests set it; a forger doesn't hold it.
const victimCallerKey = "7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a"

// requireHoldsNone checks a dispatch asking for merge-pr was refused because
// the dispatcher holds none, saying why in want and naming the way out.
func requireHoldsNone(t *testing.T, f *dispatchFakes, stderr string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the dispatch launched with --grant merge-pr: the caller isn't stripped and chose its own cap; want it held to none\n%s", stderr)
	}
	for _, s := range []string{"the dispatcher holds none", want, "interactive chat at the workspace root", "from a terminal outside any agent session"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("refusal %q does not say %q", err, s)
		}
	}
	if strings.Contains(err.Error(), victimDispatchID) {
		t.Errorf("refusal %q names the victim's dispatch: the caller was capped by it", err)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
	}
}

// A well-formed session id with no dispatch-written mapping, at the
// workspace root inside an agent session, holds none: in the variable alone,
// and in a record under the agent's own record root.
func TestDispatchCallerIdentity_MadeUpIDHoldsNone(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(t *testing.T, root string)
	}{
		{"in the variable", "no session record under the agent's record root names the calling session", func(t *testing.T, root string) {
			agentSessionEnv(t, "")
			t.Setenv("CLAUDE_CODE_SESSION_ID", madeUpSessionID)
		}},
		{"in a record under the record root", "wasn't started by niwa dispatch", func(t *testing.T, root string) {
			agentSessionEnv(t, callerRecordDir(t, madeUpSessionID, root))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, "")
			tc.setup(t, root)
			dispatchGrants = []string{"merge-pr"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireHoldsNone(t, f, stderr, err, tc.want)
		})
	}
}

// The same caller asking for no named authority still dispatches, with no
// grant, its parent session recorded as stripped and a warning that says so.
func TestDispatchCallerIdentity_MadeUpIDRecordedAsStripped(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	agentSessionEnv(t, callerRecordDir(t, madeUpSessionID, root))
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	if len(rec.Grant) != 0 || rec.ParentSessionSource != "stripped" || rec.ParentSessionID != "" {
		t.Errorf("record grant %v, parent session %q (%s); want no grant and the parent recorded as stripped", rec.Grant, rec.ParentSessionID, rec.ParentSessionSource)
	}
	if rec.RootShare != nil {
		t.Errorf("record carries the root share %+v; a caller held to none has a dispatcher cap, not the root share", rec.RootShare)
	}
	if !strings.Contains(stderr, "isn't verified") || !strings.Contains(stderr, "holds no named authority") {
		t.Errorf("no warning that the calling session isn't verified:\n%s", stderr)
	}
}

// A made-up id gets no tool server beyond what a stripped caller gets: a
// server it names is refused, as for a stripped caller.
func TestDispatchCallerIdentity_MadeUpIDHoldsNoToolServer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{"stripped", func(t *testing.T, _ string) { agentSessionEnv(t, "") }},
		{"made-up id", func(t *testing.T, root string) { agentSessionEnv(t, callerRecordDir(t, madeUpSessionID, root)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, twoServerWorkspace, "")
			approveBoth(t)
			tc.setup(t, root)
			dispatchMCPServers = []string{"s1"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("the dispatch launched with --mcp-server s1\n%s", stderr)
			}
			if !strings.Contains(err.Error(), "the dispatcher holds no tool server") {
				t.Errorf("refusal %q does not say the dispatcher holds no tool server", err)
			}
			if f.launchCalled != 0 {
				t.Errorf("launched %d times", f.launchCalled)
			}
		})
	}
}

// A record the caller wrote in a directory of its own, naming a session
// niwa dispatched with merge-pr, isn't read, so the caller holds none rather
// than that session's cap.
func TestDispatchCallerIdentity_ForgedRecordHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := grantedVictimInstance(t, root)
	agentSessionEnv(t, forgedRecordDir(t, victimSessionID, inst))
	dispatchGrants = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireHoldsNone(t, f, stderr, err, "names no session record directory under")
}

// Setting the session variable to another mapped session's id holds the
// caller to none, with no record and beside the caller's own record alike.
func TestDispatchCallerIdentity_AnotherSessionsIDHoldsNone(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		recordDir  func(t *testing.T, root string) string
	}{
		{"no record", "no session record under the agent's record root names the calling session", func(*testing.T, string) string { return "" }},
		{"beside the caller's own record", "can't tell which session is calling", func(t *testing.T, root string) string {
			own := grantlessDispatchedInstance(t, root)
			return callerRecordDir(t, callerSessionID, own)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, "")
			grantedVictimInstance(t, root)
			agentSessionEnv(t, tc.recordDir(t, root))
			t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
			dispatchGrants = []string{"merge-pr"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			requireHoldsNone(t, f, stderr, err, tc.want)
		})
	}
}

// A session niwa really dispatched, whose own record under the record root
// names it and agrees with its variable, is capped by its dispatch: it may
// pass on merge-pr, which its dispatch holds, and not close-issue. The
// mapping is the one dispatch wrote before this check existed, unchanged,
// so a session dispatched earlier keeps its cap.
func TestDispatchCallerIdentity_VerifiedSessionKeepsItsCap(t *testing.T) {
	for _, varSet := range []bool{true, false} {
		for _, grant := range []string{"merge-pr", "close-issue"} {
			name := "variable unset/" + grant
			if varSet {
				name = "variable agrees with the record/" + grant
			}
			t.Run(name, func(t *testing.T) {
				resetParentFrom(t)
				root, f := authorityWorkspace(t, r8aExample, "")
				inst := grantedVictimInstance(t, root)
				agentSessionEnv(t, callerRecordDir(t, victimSessionID, inst))
				t.Setenv(config.CallerKeyEnv, victimCallerKey)
				if varSet {
					t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
				}
				dispatchGrants = []string{grant}
				_, stderr, err := runDispatchCmd(t, "do a thing")
				if grant == "merge-pr" {
					if err != nil {
						t.Fatalf("a verified session dispatched merge-pr, which its dispatch holds: %v\n%s", err, stderr)
					}
					if rec := readRecord(t, f); rec.ParentSessionSource == "stripped" {
						t.Errorf("a verified session's parent was recorded as stripped")
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), "wider than the dispatcher's grant") || !strings.Contains(err.Error(), victimDispatchID) {
					t.Errorf("close-issue: err %v, want the never-wider refusal naming dispatch %s\n%s", err, victimDispatchID, stderr)
				}
			})
		}
	}
}

// An operator's own dispatch from a plain terminal, with none of the
// session variables set, keeps today's behaviour: no dispatcher, so the
// root share caps it and merge-pr launches; and with only the session
// variable set to a mapped session, that session's dispatch caps it.
func TestDispatchCallerIdentity_PlainTerminalUnchanged(t *testing.T) {
	t.Run("nothing set", func(t *testing.T) {
		resetParentFrom(t)
		_, f := authorityWorkspace(t, r8aExample, "")
		plainTerminalEnv(t)
		dispatchGrants = []string{"merge-pr", "close-issue"}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err != nil {
			t.Fatalf("an operator's plain-terminal dispatch: %v\n%s", err, stderr)
		}
		rec := readRecord(t, f)
		if rec.RootShare == nil || rec.ParentSessionSource == "stripped" {
			t.Errorf("record root share %+v, parent session source %q; want the root share applied and no stripped parent", rec.RootShare, rec.ParentSessionSource)
		}
		if strings.Contains(stderr, "isn't verified") || strings.Contains(stderr, "stripped") {
			t.Errorf("a plain terminal was warned about its session:\n%s", stderr)
		}
	})
	t.Run("only the variable, naming a mapped session", func(t *testing.T) {
		resetParentFrom(t)
		root, _ := authorityWorkspace(t, r8aExample, "")
		grantedVictimInstance(t, root)
		plainTerminalEnv(t)
		t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
		dispatchGrants = []string{"close-issue"}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err == nil || !strings.Contains(err.Error(), victimDispatchID) {
			t.Errorf("err %v, want the never-wider refusal naming dispatch %s\n%s", err, victimDispatchID, stderr)
		}
	})
}

// inRecordsRoot takes only a directory the given depth below the root.
func TestInRecordsRoot(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "jobs")
	job := filepath.Join(root, "abc")
	deep := filepath.Join(root, "2026", "12", "abc")
	for _, d := range []string{job, deep} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	// A path that cleans to a job directory but, through a symlink the
	// caller made, names a directory of its own: ln points n levels deep in
	// the caller's tree, so n ".." elements after it climb back to the
	// caller's tree physically while lexically they climb to "/".
	escape := escapingJobDir(t, job, home)
	for _, tc := range []struct {
		name, dir, root string
		depth           int
		want            bool
	}{
		{"a job directory", job, root, 1, true},
		{"depth unset reads as one", job, root, 0, true},
		{"the root itself", root, root, 1, false},
		{"deeper than declared", deep, root, 1, false},
		{"at the declared depth", deep, root, 3, true},
		{"elsewhere", t.TempDir(), root, 1, false},
		{"relative", "abc", root, 1, false},
		{"no root", job, "", 1, false},
		{"through a symlinked home", filepath.Join(link, ".claude", "jobs", "abc"), root, 1, true},
		{"dot-dot after a symlink", escape, root, 1, false},
		{"dot-dot that cleans to a job directory", job + "/x/..", root, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inRecordsRoot(tc.dir, tc.root, tc.depth); got != tc.want {
				t.Errorf("inRecordsRoot(%q, %q, %d) = %v, want %v", tc.dir, tc.root, tc.depth, got, tc.want)
			}
		})
	}
}

// A Claude Code session at the workspace root asking for a Codex child is
// read through its own variables, not the child's: picking a harness whose
// launch spec names none doesn't turn the caller into a plain terminal. A
// made-up id holds none, and a verified session is capped by its dispatch,
// as for a Claude child.
func TestDispatchCallerIdentity_CodexChildOfClaudeCaller(t *testing.T) {
	t.Run("made-up id holds none", func(t *testing.T) {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		agentSessionEnv(t, callerRecordDir(t, madeUpSessionID, root))
		dispatchHarness = "codex"
		dispatchGrants = []string{"merge-pr"}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		requireHoldsNone(t, f, stderr, err, "wasn't started by niwa dispatch")
	})
	t.Run("another session's id holds none", func(t *testing.T) {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		grantedVictimInstance(t, root)
		agentSessionEnv(t, "")
		t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
		dispatchHarness = "codex"
		dispatchGrants = []string{"merge-pr"}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		requireHoldsNone(t, f, stderr, err, "no session record under the agent's record root names the calling session")
	})
	t.Run("verified session is capped by its dispatch", func(t *testing.T) {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		inst := grantedVictimInstance(t, root)
		agentSessionEnv(t, callerRecordDir(t, victimSessionID, inst))
		t.Setenv(config.CallerKeyEnv, victimCallerKey)
		dispatchHarness = "codex"
		dispatchGrants = []string{"close-issue"}
		_, stderr, err := runDispatchCmd(t, "do a thing")
		if err == nil || !strings.Contains(err.Error(), "wider than the dispatcher's grant") || !strings.Contains(err.Error(), victimDispatchID) {
			t.Errorf("close-issue for a Codex child: err %v, want the never-wider refusal naming dispatch %s\n%s", err, victimDispatchID, stderr)
		}
		if f.launchCalled != 0 {
			t.Errorf("launched %d times", f.launchCalled)
		}
	})
}

// escapingJobDir returns a path whose lexical clean is job but which the
// kernel resolves to a copy of it in a directory the caller owns, holding a
// state.json there that names the victim session with cwd.
func escapingJobDir(t *testing.T, job, cwd string) string {
	t.Helper()
	links := t.TempDir()
	ln := filepath.Join(links, "ln")
	n := len(strings.Split(strings.Trim(filepath.ToSlash(ln), "/"), "/"))
	attacker := t.TempDir()
	deep := attacker
	for i := 0; i < n; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(deep, ln); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(attacker, strings.TrimPrefix(job, "/"))
	if err := os.MkdirAll(copyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCallerRecord(t, copyDir, victimSessionID, cwd)
	p := ln + strings.Repeat("/..", n) + job
	if filepath.Clean(p) != job {
		t.Fatalf("escape path %q cleans to %q, want %q", p, filepath.Clean(p), job)
	}
	if _, err := os.Stat(p + "/state.json"); err != nil {
		t.Fatalf("escape path doesn't reach the caller's copy: %v", err)
	}
	return p
}

// A CLAUDE_JOB_DIR whose ".." elements, after a symlink the caller made,
// clean to a job directory under the record root while the kernel resolves
// them to a state.json the caller wrote elsewhere, is refused as outside
// the root: it holds none, not the cap of the session that record names.
func TestDispatchCallerIdentity_DotDotEscapeHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := grantedVictimInstance(t, root)
	job := filepath.Join(testCallerRecordsRoot(t), "job-escape")
	if err := os.MkdirAll(job, 0o700); err != nil {
		t.Fatal(err)
	}
	agentSessionEnv(t, escapingJobDir(t, job, inst))
	dispatchGrants = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireHoldsNone(t, f, stderr, err, "names no session record directory under")
}
