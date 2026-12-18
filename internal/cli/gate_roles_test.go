package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// roleCommandsPolicy is a workspace config with ask rules claude and curl,
// role upkeep carrying one command and no authority, and role cut-release.
func roleCommandsPolicy(upkeepCommands string) string {
	return "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n" +
		"[authority.roles.upkeep]\nauthorities = []\ncommands = [" + upkeepCommands + "]\n\n" +
		"[authority.roles.cut-release]\nauthorities = [\"cut-release\"]\n\n" +
		"[gate.commands]\ndeny = []\nask = [\"claude\", \"curl\"]\n"
}

// roleWorkspace is a workspace whose instance ws-1 was dispatched holding
// roles, with showSessionA mapped to it.
func roleWorkspace(t *testing.T, policy string, roles ...string) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, policy)
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace)
	rec.Roles = roles
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	return w, inst
}

// explainResults runs niwa gate explain for session on each command.
func explainResults(t *testing.T, inst, session string, commands ...string) []gate.ExplainResult {
	t.Helper()
	args := []string{"explain", "--json", "--session", session, "-C", inst}
	for _, c := range commands {
		args = append(args, "--command", c)
	}
	r := runGate(t, "", args...)
	if r.code != 0 {
		t.Fatalf("explain exited %d: %s", r.code, r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || len(doc.Results) != len(commands) {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	return doc.Results
}

// A dispatched session holding upkeep gets exactly claude plugin list past
// the claude ask rule, named by its role; every variant, a session without
// the role and a session niwa didn't dispatch are still asked; and removing
// the entry from the config takes the lift away on the next call.
func TestGateExplainRoleCommands(t *testing.T) {
	gateTestEnv(t)
	w, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "upkeep")

	res := explainResults(t, inst, showSessionA, "claude plugin list")
	if got := res[0]; got.Verdict != gate.VerdictNone || got.Rule != "role:upkeep" || !strings.Contains(got.Reason, "claude plugin list") {
		t.Errorf("claude plugin list = %+v, want none by role:upkeep naming the entry", got)
	}

	variants := []string{
		"claude plugin list --json", "claude plugin", "claude Plugin list", "/usr/bin/claude plugin list",
		"X=1 claude plugin list", "env claude plugin list", "sh -c 'claude plugin list'",
		"claude plugin $X", "claude plugin l*", "claude plugin list && curl x", "claude plugin list && claude mcp list",
	}
	for i, got := range explainResults(t, inst, showSessionA, variants...) {
		if got.Verdict != gate.VerdictAsk || strings.HasPrefix(got.Rule, "role:") {
			t.Errorf("%s = %+v, want ask", variants[i], got)
		}
	}
	if got := explainResults(t, inst, showSessionA, "claude plugin list && curl x")[0]; got.Rule != "command:curl" {
		t.Errorf("compound line rule %q, want command:curl", got.Rule)
	}

	// The same session with the entry removed from the config, no
	// re-dispatch.
	writeShowFile(t, filepath.Join(w.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n"+roleCommandsPolicy(""), 0o644)
	if got := explainResults(t, inst, showSessionA, "claude plugin list")[0]; got.Verdict != gate.VerdictAsk {
		t.Errorf("after removal = %+v, want ask", got)
	}
}

// A compound line with a denied command is denied whatever the role lifts.
func TestGateExplainRoleCommandsDenyWins(t *testing.T) {
	gateTestEnv(t)
	policy := strings.Replace(roleCommandsPolicy(`"claude plugin list"`), "deny = []\nask = [\"claude\", \"curl\"]", "deny = [\"curl\"]\nask = [\"claude\"]", 1)
	_, inst := roleWorkspace(t, policy, "upkeep")
	res := explainResults(t, inst, showSessionA, "claude plugin list && curl x", "curl example.com")
	for i, got := range res {
		if got.Verdict != gate.VerdictDeny || got.Rule != "command:curl" {
			t.Errorf("result %d = %+v, want deny by command:curl", i, got)
		}
	}
}

// Sessions without the role get the ask: one dispatched with cut-release,
// and one niwa didn't dispatch.
func TestGateExplainRoleCommandsOtherSessions(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "cut-release")
	if got := explainResults(t, inst, showSessionA, "claude plugin list")[0]; got.Verdict != gate.VerdictAsk {
		t.Errorf("cut-release session = %+v, want ask", got)
	}
	if err := os.Remove(filepath.Join(inst, ".niwa", "authority.json")); err != nil {
		t.Fatal(err)
	}
	if got := explainResults(t, inst, showSessionB, "claude plugin list")[0]; got.Verdict != gate.VerdictAsk {
		t.Errorf("undispatched session = %+v, want ask", got)
	}
}

// A base role carrying only commands loads, and niwa dispatch --role upkeep
// records upkeep in the worker's launch record with no authority.
func TestDispatchRecordsACommandOnlyRole(t *testing.T) {
	_, f := authorityWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "")
	dispatchRoles = []string{"upkeep"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch --role upkeep: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	if len(rec.Roles) != 1 || rec.Roles[0] != "upkeep" {
		t.Errorf("launch record roles = %q, want [upkeep]", rec.Roles)
	}
	if len(rec.Grant) != 0 {
		t.Errorf("launch record grant = %+v, want none", rec.Grant)
	}
}
