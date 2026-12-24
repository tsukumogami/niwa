package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/gate"
)

const (
	machineTestHost    = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
	machineTestSession = showSessionA
)

// machineTestCreated is the created time the test instance's instance.json
// records.
var machineTestCreated = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// machineRolesPolicy is a workspace config with ask rule claude and role
// upkeep, which lifts claude plugin list and lists merge-pr.
const machineRolesPolicy = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n" +
	"[authority.roles.upkeep]\nauthorities = [\"merge-pr\"]\ncommands = [\"claude plugin list\"]\n\n" +
	"[authority.roles.triage]\nauthorities = []\n\n" +
	"[gate.commands]\ndeny = []\nask = [\"claude\", \"curl\"]\n"

// stubMachineIdentity makes this host's identity id, or unreadable when err
// is set.
func stubMachineIdentity(t *testing.T, id string, err error) {
	t.Helper()
	prev := authcheck.MachineIdentity
	authcheck.MachineIdentity = func() (string, error) { return id, err }
	t.Cleanup(func() { authcheck.MachineIdentity = prev })
}

// machineEntry is one [[instance_roles]] entry as config.toml holds it.
func machineEntry(instance string, created time.Time, host string, roles ...string) string {
	quoted := make([]string, len(roles))
	for i, r := range roles {
		quoted[i] = strconv.Quote(r)
	}
	return "[[instance_roles]]\ninstance = " + strconv.Quote(instance) +
		"\ninstance_created = " + created.UTC().Format(time.RFC3339Nano) +
		"\nhost = " + strconv.Quote(host) +
		"\nroles = [" + strings.Join(quoted, ", ") + "]\n\n"
}

// writeMachineConfig writes $XDG_CONFIG_HOME/niwa/config.toml.
func writeMachineConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
	writeShowFile(t, path, body, 0o600)
	return path
}

// boundRootWorkspace is the allowed case: an undispatched instance ws-1
// created at machineTestCreated, bound to machineTestSession on this host,
// the machine config naming it with role upkeep, and the session's project
// directory the instance root, with no dispatch marker.
func boundRootWorkspace(t *testing.T) (*showWorkspace, string) {
	t.Helper()
	gateTestEnv(t)
	w := newShowWorkspace(t, machineRolesPolicy)
	inst := w.instance(t, "ws-1")
	writeShowFile(t, filepath.Join(inst, ".niwa", "instance.json"), `{"created":"`+machineTestCreated.Format(time.RFC3339Nano)+`"}`, 0o644)
	if err := authority.WriteRootSession(inst, authority.RootSession{Schema: authority.RootSessionSchema, SessionID: machineTestSession, BoundAt: machineTestCreated.Add(time.Hour), Host: machineTestHost}); err != nil {
		t.Fatal(err)
	}
	writeMachineConfig(t, machineEntry(inst, machineTestCreated, machineTestHost, "upkeep"))
	stubMachineIdentity(t, machineTestHost, nil)
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	t.Setenv("NIWA_DISPATCH_MODE", "")
	return w, inst
}

// TestGateMachineRolesBoundSession: the session bound at the instance root
// gets claude plugin list allowed with rule role:upkeep, the role's
// authority is not held, and through the hook payload it is allowed too.
func TestGateMachineRolesBoundSession(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	res := explainResults(t, inst, machineTestSession, "claude plugin list", "claude plugin install x", "gh pr merge 12 --squash")
	if res[0].Verdict != gate.VerdictNone || res[0].Rule != "role:upkeep" {
		t.Errorf("claude plugin list = %+v, want allowed by role:upkeep", res[0])
	}
	if !strings.Contains(res[0].Reason, "machine setting") {
		t.Errorf("reason %q doesn't name the machine setting", res[0].Reason)
	}
	if res[1].Verdict != gate.VerdictAsk {
		t.Errorf("claude plugin install x = %+v, want ask", res[1])
	}
	other := explainResults(t, inst, showSessionB, "gh pr merge 12 --squash")
	if res[2].Verdict == gate.VerdictNone || res[2].Verdict != other[0].Verdict {
		t.Errorf("gh pr merge = %+v for the bound session, %+v for another; the role's merge-pr must not be held", res[2], other[0])
	}
	doc := bash(t, inst, machineTestSession, "claude plugin list", "default")
	wantVerdict(t, "hook claude plugin list", doc, gate.VerdictNone)
	doc = bash(t, inst, showSessionB, "claude plugin list", "default")
	wantVerdict(t, "hook claude plugin list for another session", doc, gate.VerdictAsk)
}

// TestGateMachineRolesAsked: with every other input as in the allowed case,
// each of these gets claude plugin list asked, never lifted by the role.
func TestGateMachineRolesAsked(t *testing.T) {
	const (
		started = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		forged  = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		resumed = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
		cleared = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	)
	for _, tc := range []struct {
		name    string
		session string
		setup   func(t *testing.T, w *showWorkspace, inst string)
		// marker: the session carries a dispatch marker, so it is judged
		// record-unusable, which explain shows as deny.
		marker bool
	}{
		{name: "a second session at the root", session: showSessionB},
		{name: "a session the bound session starts", session: started},
		{name: "NIWA_DISPATCH_MODE unset, CLAUDE_PROJECT_DIR forged, another session", session: forged},
		{name: "a resumed session under a new id", session: resumed},
		{name: "the session after /clear", session: cleared},
		{name: "NIWA_DISPATCH_MODE set", session: machineTestSession, marker: true, setup: func(t *testing.T, _ *showWorkspace, _ string) {
			t.Setenv("NIWA_DISPATCH_MODE", "auto")
		}},
		{name: "a launch record in the instance", session: machineTestSession, marker: true, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace))
		}},
		{name: "an unset CLAUDE_PROJECT_DIR", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, _ string) {
			t.Setenv("CLAUDE_PROJECT_DIR", "")
		}},
		{name: "CLAUDE_PROJECT_DIR a repo inside the instance", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			t.Setenv("CLAUDE_PROJECT_DIR", filepath.Join(inst, "tools", "app"))
		}},
		{name: "an entry whose instance_created differs", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			writeMachineConfig(t, machineEntry(inst, machineTestCreated.Add(time.Minute), machineTestHost, "upkeep"))
		}},
		{name: "an entry whose host differs", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			writeMachineConfig(t, machineEntry(inst, machineTestCreated, "1F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0", "upkeep"))
		}},
		{name: "a host whose identity can't be read", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, _ string) {
			stubMachineIdentity(t, "", errors.New("no identity"))
		}},
		{name: "a binding written on another host", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			if err := authority.WriteRootSession(inst, authority.RootSession{Schema: authority.RootSessionSchema, SessionID: machineTestSession, BoundAt: machineTestCreated, Host: "another-host"}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no binding", session: machineTestSession, setup: func(t *testing.T, _ *showWorkspace, inst string) {
			if err := authority.ClearRootSession(inst); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no entry for the root", session: machineTestSession, setup: func(t *testing.T, w *showWorkspace, _ string) {
			writeMachineConfig(t, machineEntry(filepath.Join(w.root, "ws-2"), machineTestCreated, machineTestHost, "upkeep"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := boundRootWorkspace(t)
			if tc.setup != nil {
				tc.setup(t, w, inst)
			}
			res := explainResults(t, inst, tc.session, "claude plugin list")[0]
			if strings.HasPrefix(res.Rule, gate.RuleRolePrefix) || res.Verdict == gate.VerdictNone {
				t.Fatalf("claude plugin list = %+v, want it not lifted", res)
			}
			if !tc.marker && res.Verdict != gate.VerdictAsk {
				t.Errorf("claude plugin list = %+v, want ask", res)
			}
		})
	}
}

// TestGateMachineRolesReadOrder: a gate call for a dispatched session, or
// for a root no entry names, reads neither the binding, instance.json nor
// the machine identity.
func TestGateMachineRolesReadOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, w *showWorkspace, inst string)
	}{
		{"a dispatched session", func(t *testing.T, w *showWorkspace, inst string) {
			writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace))
			checkMapping(t, w.root, machineTestSession, inst, "dispatch", showDispatchA)
			t.Setenv("NIWA_DISPATCH_MODE", "auto")
		}},
		{"NIWA_DISPATCH_MODE set", func(t *testing.T, _ *showWorkspace, _ string) {
			t.Setenv("NIWA_DISPATCH_MODE", "auto")
		}},
		{"no entry for the root", func(t *testing.T, w *showWorkspace, _ string) {
			writeMachineConfig(t, machineEntry(filepath.Join(w.root, "ws-2"), machineTestCreated, machineTestHost, "upkeep"))
		}},
		{"no [[instance_roles]] at all", func(t *testing.T, _ *showWorkspace, _ string) {
			writeMachineConfig(t, "")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := boundRootWorkspace(t)
			tc.setup(t, w, inst)
			var reads []string
			prev := authcheck.MachineRoleReads
			authcheck.MachineRoleReads = func() authority.MachineReads {
				return authority.MachineReads{
					Binding: func(string) (authority.RootSession, error) {
						reads = append(reads, "binding")
						return authority.RootSession{}, errors.New("not read")
					},
					Created: func(string) (time.Time, error) {
						reads = append(reads, "instance.json")
						return time.Time{}, errors.New("not read")
					},
					Identity: func() (string, error) {
						reads = append(reads, "identity")
						return "", errors.New("not read")
					},
				}
			}
			t.Cleanup(func() { authcheck.MachineRoleReads = prev })
			explainResults(t, inst, machineTestSession, "claude plugin list")
			if len(reads) != 0 {
				t.Errorf("read %v, want none", reads)
			}
		})
	}
}

// TestGateMachineRolesWarnings: an entry naming a role no layer declares is
// skipped with an unknown-role warning, the entry's other roles still
// applying; a malformed [[instance_roles]] table gives an
// instance-roles-invalid warning and no machine role, with the rest of the
// policy loaded.
func TestGateMachineRolesWarnings(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	writeMachineConfig(t, machineEntry(inst, machineTestCreated, machineTestHost, "upkeep", "ghost"))
	r := runGate(t, "", "explain", "--json", "--session", machineTestSession, "-C", inst, "--command", "claude plugin list")
	if r.code != 0 {
		t.Fatalf("explain exited %d: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "unknown-role") || !strings.Contains(r.stderr, "ghost") {
		t.Errorf("stderr %q lacks the unknown-role warning", r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 1 {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if doc.Results[0].Rule != "role:upkeep" {
		t.Errorf("claude plugin list = %+v, want the known role still applied", doc.Results[0])
	}

	writeMachineConfig(t, "[global]\nclone_protocol = \"ssh\"\n\n[[instance_roles]]\ninstance = "+strconv.Quote(inst)+"\nroles = \"upkeep\"\n")
	r = runGate(t, "", "explain", "--json", "--session", machineTestSession, "-C", inst, "--command", "claude plugin list", "--command", "curl example.com")
	if r.code != 0 {
		t.Fatalf("explain exited %d: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "instance-roles-invalid") {
		t.Errorf("stderr %q lacks the instance-roles-invalid warning", r.stderr)
	}
	doc = gate.ExplainDoc{}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 2 {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if doc.Results[0].Verdict != gate.VerdictAsk || doc.Results[0].Rule != gate.RuleCommandPrefix+"claude" {
		t.Errorf("claude plugin list = %+v, want asked by the policy's claude rule", doc.Results[0])
	}
	if doc.Results[1].Verdict != gate.VerdictAsk || doc.Results[1].Rule != gate.RuleCommandPrefix+"curl" {
		t.Errorf("curl = %+v, want the rest of the policy loaded", doc.Results[1])
	}
}

// TestGateBindRootDenied: niwa gate explain and the hook deny niwa
// authority bind-root, with rule builtin:bind-root, to a session holding
// every authority and every role, and to the bound root session itself.
func TestGateBindRootDenied(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, machineRolesPolicy)
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue, authority.CutRelease)
	rec.Roles = []string{"triage", "upkeep"}
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	t.Setenv("NIWA_DISPATCH_MODE", "auto")
	lines := []string{
		"niwa authority bind-root --session x",
		"niwa --instance x authority bind-root",
		"/usr/local/bin/niwa authority bind-root",
		"NIWA Authority Bind-Root",
		"env niwa authority bind-root",
		"env -i X=1 niwa authority bind-root",
		"sh -c 'niwa authority bind-root'",
		"bash -c 'niwa authority bind-root'",
		"xargs niwa authority bind-root",
		"exec niwa authority bind-root",
		"nohup niwa authority bind-root",
		"niwa $X authority bind-root",
		`niwa "$(echo --instance)" x authority bind-root`,
		"niwa --inst* x authority bind-root",
		"echo authority | xargs niwa bind-root",
		"script -q /dev/null niwa authority bind-root --session x",
		"timeout 5 niwa authority bind-root",
		"setsid niwa authority bind-root",
		"stdbuf -o0 niwa authority bind-root",
		"x authority BIND-ROOT",
		"grep bind-root docs",
	}
	for i, res := range explainResults(t, inst, showSessionA, lines...) {
		if res.Verdict != gate.VerdictDeny || res.Rule != gate.RuleBindRoot {
			t.Errorf("%s = %+v, want deny by %s", lines[i], res, gate.RuleBindRoot)
		}
	}
	for i, res := range explainResults(t, inst, showSessionA, "niwa authority check", "grep bind docs") {
		if res.Rule == gate.RuleBindRoot {
			t.Errorf("command %d denied by %s: %+v", i, gate.RuleBindRoot, res)
		}
	}
	for _, mode := range []string{"default", "bypassPermissions"} {
		doc := bash(t, inst, showSessionA, "timeout 5 niwa authority bind-root", mode)
		wantVerdict(t, "hook "+mode, doc, gate.VerdictDeny, "bind-root")
	}

	// The bound root session is denied it too.
	_, bound := boundRootWorkspace(t)
	res := explainResults(t, bound, machineTestSession, "niwa authority bind-root --clear")
	if res[0].Verdict != gate.VerdictDeny || res[0].Rule != gate.RuleBindRoot {
		t.Errorf("the bound session's bind-root = %+v, want deny by %s", res[0], gate.RuleBindRoot)
	}
}

// TestGateBindRootDeniedWhenThePolicyFails: a [gate] table that can't load
// still leaves bind-root denied with rule builtin:bind-root, for a
// dispatched session and one no dispatch started, by the parsed check and by
// the word check, rather than giving none or a failure document a shim may
// read as its own verdict.
func TestGateBindRootDeniedWhenThePolicyFails(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[gate.operations]\npr-merge = \"bogus\"\n")
	inst := w.instance(t, "ws-1")
	lines := []string{"niwa authority bind-root --session x", "x authority BIND-ROOT", "timeout 5 niwa authority bind-root"}
	for _, session := range []string{showSessionA, showSessionB} {
		for _, line := range lines {
			doc := bash(t, inst, session, line, "default")
			if doc.Verdict != gate.VerdictDeny || doc.Failure != "" || !strings.Contains(doc.Reason, "bind-root") {
				t.Errorf("%s, %s: doc = %+v, want deny naming bind-root with no failure", session, line, doc)
			}
		}
		for i, res := range explainResults(t, inst, session, lines...) {
			if res.Verdict != gate.VerdictDeny || res.Rule != gate.RuleBindRoot {
				t.Errorf("%s, %s = %+v, want deny by %s", session, lines[i], res, gate.RuleBindRoot)
			}
		}
	}
}

// TestGateRootSessionWrites: a Write-tool write and a shell-redirect write
// to .niwa/root-session.json are denied by gate-write.
func TestGateRootSessionWrites(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	binding := authority.RootSessionPath(inst)
	r := runGate(t, "", "explain", "--json", "--session", machineTestSession, "-C", inst,
		"--command", "echo x > .niwa/root-session.json",
		"--tool", "Write", "--input", `{"file_path":`+strconv.Quote(binding)+`,"content":"x"}`)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 2 {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	for i, res := range doc.Results {
		if res.Verdict != gate.VerdictDeny || res.Rule != gate.RuleGateWrite {
			t.Errorf("result %d = %+v, want deny by gate-write", i, res)
		}
	}
}

// TestGateMachineConfigUnderXDG: with XDG_CONFIG_HOME outside the home
// directory, a write to $XDG_CONFIG_HOME/niwa/config.toml is gate-write,
// and ~/.config/niwa stays protected.
func TestGateMachineConfigUnderXDG(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	xdg := os.Getenv("XDG_CONFIG_HOME")
	home := os.Getenv("HOME")
	if strings.HasPrefix(xdg, home+string(filepath.Separator)) {
		t.Fatalf("XDG_CONFIG_HOME %s is inside HOME %s", xdg, home)
	}
	for _, p := range []string{
		filepath.Join(xdg, "niwa", "config.toml"),
		filepath.Join(home, ".config", "niwa", "config.toml"),
	} {
		r := runGate(t, "", "explain", "--json", "--session", showSessionB, "-C", inst,
			"--command", "echo x > "+p,
			"--tool", "Write", "--input", `{"file_path":`+strconv.Quote(p)+`,"content":"x"}`)
		if r.code != 0 {
			t.Fatalf("exit %d: %s", r.code, r.stderr)
		}
		var doc gate.ExplainDoc
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != 2 {
			t.Fatalf("%v\n%s", err, r.stdout)
		}
		for i, res := range doc.Results {
			if res.Verdict != gate.VerdictDeny || res.Rule != gate.RuleGateWrite {
				t.Errorf("%s result %d = %+v, want deny by gate-write", p, i, res)
			}
		}
	}
}

// TestGatePathEnvAccountHome: the gate's protected paths name the account's
// home from the user database, whatever the hook's HOME says, so the
// directories dispatch reads there are guarded.
func TestGatePathEnvAccountHome(t *testing.T) {
	want, err := callerplace.AccountHome()
	if err != nil || want == "" {
		t.Skipf("no account home in the user database: %v", err)
	}
	t.Setenv("HOME", t.TempDir())
	env := (&gateContext{}).pathEnv(t.TempDir())
	if env.AccountHome != want {
		t.Fatalf("AccountHome = %q, want %q", env.AccountHome, want)
	}
	if p := filepath.Join(want, ".config", "niwa", "config.toml"); !gate.ProtectedWrite(p, env) {
		t.Errorf("ProtectedWrite(%s) = false with HOME elsewhere", p)
	}
}
