package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// diagBase is a base config holding one bad role entry per reason beside
// good ones, and a role_liftable list with bad entries of its own.
const diagBase = `
[gate.commands]
ask = ["claude", "niwa", "gh run list"]
deny = ["claude danger"]
role_liftable = ["claude mcp list", "claude danger x", "gh pr view 7", "niwa apply"]

[gate.commands.authority]
"gh pr view" = "merge-pr"

[authority]
ceiling = ["merge-pr"]

[authority.roles.upkeep]
authorities = []
commands = [
  "claude plugin list",
  "gh run list",
  "claude danger now",
  "niwa release add",
  "gh pr view 1",
  "niwa apply",
  "NIWA apply",
  "niwa Apply --no-pull",
  "niwa create",
  "niwa init",
  "niwa reset",
  "echo $X",
  "ls *",
  "cat ~/x",
  "foo #bar",
  "git status",
]
`

// diagOverlay redefines upkeep, sets role_liftable and declares fleet.
const diagOverlay = `
[gate.commands]
role_liftable = ["claude doctor"]

[authority.roles.upkeep]
authorities = []
commands = ["claude doctor"]

[authority.roles.fleet]
authorities = []
commands = ["claude mcp list", "claude MCP list", "claude doctor", "claude danger x", "niwa apply"]
`

// diagWant is each diagnostic the two configs give, as
// severity/layer/role/command/reason.
var diagWant = []string{
	"error/base//claude danger x/deny-covered",
	"error/base//gh pr view 7/authority-covered",
	"error/base//niwa apply/apply-pipeline",
	"error/base/upkeep/claude danger now/deny-covered",
	"error/base/upkeep/niwa release add/deny-covered",
	"error/base/upkeep/gh pr view 1/authority-covered",
	"error/base/upkeep/niwa apply/apply-pipeline",
	"error/base/upkeep/NIWA apply/apply-pipeline",
	"error/base/upkeep/niwa Apply --no-pull/apply-pipeline",
	"error/base/upkeep/niwa create/apply-pipeline",
	"error/base/upkeep/niwa init/apply-pipeline",
	"error/base/upkeep/niwa reset/apply-pipeline",
	"error/base/upkeep/echo $X/shell-syntax",
	"error/base/upkeep/ls */shell-syntax",
	"error/base/upkeep/cat ~/x/shell-syntax",
	"error/base/upkeep/foo #bar/shell-syntax",
	"warning/base/upkeep/git status/uncovered",
	"warning/overlay///role-liftable-in-overlay",
	"warning/overlay/upkeep//base-role-redefined",
	"warning/overlay/fleet/claude MCP list/not-liftable",
	"warning/overlay/fleet/claude doctor/not-liftable",
	"error/overlay/fleet/claude danger x/deny-covered",
	"error/overlay/fleet/niwa apply/apply-pipeline",
}

// writeAuthorityOverlay records body as the workspace overlay of the
// workspace at root, under the XDG_CONFIG_HOME the test set.
func writeAuthorityOverlay(t *testing.T, root, body string) {
	t.Helper()
	if err := workspace.SaveState(root, &workspace.InstanceState{OverlayURL: authorityOverlayURL}); err != nil {
		t.Fatal(err)
	}
	dir, err := config.OverlayDir(authorityOverlayURL)
	if err != nil {
		t.Fatal(err)
	}
	writeShowFile(t, filepath.Join(dir, "workspace-overlay.toml"), body, 0o644)
}

type policyDiagDoc struct {
	Roles []struct {
		Name     string     `json:"name"`
		Layer    string     `json:"layer"`
		Commands [][]string `json:"commands"`
	} `json:"roles"`
	RoleDiagnostics []struct {
		Severity string `json:"severity"`
		Layer    string `json:"layer"`
		Role     string `json:"role"`
		Command  string `json:"command"`
		Reason   string `json:"reason"`
		Rule     string `json:"rule"`
	} `json:"role_diagnostics"`
}

// niwa authority policy exits 0 with every bad entry in the config, lists
// each diagnostic once in its document and its text, prints each on
// stderr, and shows each role's commands after filtering.
func TestAuthorityPolicyRoleDiagnostics(t *testing.T) {
	setupPolicyWorkspace(t, policyFixture{workspace: diagBase, overlay: diagOverlay})

	stdout, stderr, err := runPolicy(t, true)
	if code := exitCode(t, err); code != 0 {
		t.Fatalf("exit %d: %v\n%s", code, err, stderr)
	}
	var doc policyDiagDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, stdout)
	}
	var got []string
	for _, d := range doc.RoleDiagnostics {
		got = append(got, strings.Join([]string{d.Severity, d.Layer, d.Role, d.Command, d.Reason}, "/"))
	}
	for _, w := range diagWant {
		if n := countOf(got, w); n != 1 {
			t.Errorf("role_diagnostics carry %s %d times, want once", w, n)
		}
	}
	if len(got) != len(diagWant) {
		t.Errorf("role_diagnostics = %q, want %d entries", got, len(diagWant))
	}
	roles := map[string][][]string{}
	layers := map[string]string{}
	for _, r := range doc.Roles {
		roles[r.Name], layers[r.Name] = r.Commands, r.Layer
	}
	if c := roles["upkeep"]; len(c) != 2 || strings.Join(c[0], " ") != "claude plugin list" || strings.Join(c[1], " ") != "gh run list" {
		t.Errorf("upkeep commands = %q, want claude plugin list and gh run list", c)
	}
	if layers["upkeep"] != "base" || layers["fleet"] != "overlay" {
		t.Errorf("layers = %v", layers)
	}
	if c := roles["fleet"]; len(c) != 1 || strings.Join(c[0], " ") != "claude mcp list" {
		t.Errorf("fleet commands = %q, want claude mcp list alone", c)
	}

	text, textErr, err := runPolicy(t, false)
	if code := exitCode(t, err); code != 0 {
		t.Fatalf("text exit %d: %v", code, err)
	}
	for _, out := range []string{text, textErr} {
		for _, line := range []string{
			`base role upkeep entry "NIWA apply" dropped (error: apply-pipeline)`,
			`base role upkeep entry "gh pr view 1" dropped (error: authority-covered, rule "gh pr view")`,
			`overlay role fleet entry "claude MCP list" dropped (warning: not-liftable)`,
		} {
			if n := strings.Count(out, line); n != 1 {
				t.Errorf("output carries %q %d times, want once:\n%s", line, n, out)
			}
		}
	}
	if !strings.Contains(text, "upkeep: (empty); commands: claude plugin list, gh run list") {
		t.Errorf("text does not list upkeep's commands:\n%s", text)
	}
	if strings.Contains(textErr, "has no effect") {
		t.Errorf("the overlay roles tombstone still prints:\n%s", textErr)
	}
}

func countOf(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

// niwa gate explain, for a session holding the roles, decides every refused
// entry as it would with no role, lifts the good base entry and the
// liftable overlay entry, and prints the diagnostics on stderr.
func TestGateExplainRoleDiagnostics(t *testing.T) {
	gateTestEnv(t)
	w, inst := roleWorkspace(t, diagBase, "upkeep", "fleet")
	writeAuthorityOverlay(t, w.root, diagOverlay)

	refused := []string{
		"claude danger now", "niwa release add", "gh pr view 1", "niwa apply", "NIWA apply",
		"niwa Apply --no-pull", "niwa create", "niwa init", "niwa reset",
		"claude MCP list", "claude doctor", "claude danger x",
	}
	for i, got := range explainResults(t, inst, showSessionA, refused...) {
		if strings.HasPrefix(got.Rule, "role:") || got.Verdict == gate.VerdictNone {
			t.Errorf("%s = %+v, want the verdict with no role", refused[i], got)
		}
	}
	lifted := explainResults(t, inst, showSessionA, "claude plugin list", "gh run list", "claude mcp list")
	for i, want := range []string{"role:upkeep", "role:upkeep", "role:fleet"} {
		if got := lifted[i]; got.Verdict != gate.VerdictNone || got.Rule != want {
			t.Errorf("lift %d = %+v, want none by %s", i, got, want)
		}
	}

	r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--command", "claude plugin list")
	if r.code != 0 {
		t.Fatalf("explain exited %d: %s", r.code, r.stderr)
	}
	for _, line := range []string{
		`base role upkeep entry "niwa create" dropped (error: apply-pipeline)`,
		`overlay role upkeep ignored (warning: base-role-redefined)`,
	} {
		if !strings.Contains(r.stderr, line) {
			t.Errorf("explain stderr lacks %q:\n%s", line, r.stderr)
		}
	}
}

// niwa dispatch --role compares role names byte for byte: Upkeep is not
// upkeep.
func TestDispatchRefusesRoleInAnotherCase(t *testing.T) {
	_, f := authorityWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "")
	dispatchRoles = []string{"Upkeep"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("dispatch --role Upkeep succeeded:\n%s", stderr)
	}
	if !strings.Contains(err.Error()+stderr, "Upkeep") {
		t.Errorf("refusal %v does not name the role", err)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times after the refusal", f.provisionCalled)
	}
}

// niwa dispatch --role accepts a role the overlay declares and records it.
func TestDispatchRecordsAnOverlayRole(t *testing.T) {
	root, f := authorityWorkspace(t, diagBase, "")
	writeAuthorityOverlay(t, root, diagOverlay)
	dispatchRoles = []string{"fleet"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch --role fleet: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); !slices.Equal(rec.Roles, []string{"fleet"}) {
		t.Errorf("launch record roles = %q, want [fleet]", rec.Roles)
	}
}

// Every niwa command whose run reaches the apply pipeline carries the
// pipeline annotation, so a role entry naming it is refused.
func TestApplyPipelineAnnotations(t *testing.T) {
	annotated := map[string]bool{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[applyPipelineAnnotation] == "true" {
			annotated[c.CommandPath()] = true
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
	for _, name := range []string{"apply", "create", "init", "reset"} {
		if !annotated["niwa "+name] {
			t.Errorf("niwa %s reaches the apply pipeline but lacks the %s annotation", name, applyPipelineAnnotation)
		}
	}
	got := applyPipelineCommandNames()
	for _, name := range []string{"apply", "create", "init", "reset"} {
		if !slices.Contains(got, name) {
			t.Errorf("applyPipelineCommandNames() = %q, missing %s", got, name)
		}
	}
}
