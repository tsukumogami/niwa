package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// rolesBase is a base config holding one bad role entry per reason beside
// good ones, and a role_liftable list with bad entries of its own.
const rolesBase = `
[gate.commands]
ask = ["claude", "niwa", "gh pr checks", "gh run list"]
deny = ["claude danger"]
role_liftable = ["claude mcp list", "make test", "claude danger x", "gh pr view 7", "niwa apply", "echo $X"]

[gate.commands.authority]
"gh pr view" = "merge-pr"

[authority]
ceiling = ["merge-pr"]

[authority.roles.upkeep]
authorities = []
commands = [
  "claude plugin list",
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
  'gh "pr" checks',
  "cat ~/x",
  "gh pr checks;ls",
  "foo #bar",
  "git status",
  "gh run list",
]
`

// rolesOverlay redefines a base role, sets role_liftable and declares a
// new role whose entries test the liftable list.
const rolesOverlay = `
[gate.commands]
role_liftable = ["claude doctor"]

[authority.roles.upkeep]
authorities = []
commands = ["claude doctor"]

[authority.roles.fleet]
authorities = ["merge-pr"]
commands = [
  "claude mcp list",
  "claude MCP list",
  "claude mcp list --json",
  "claude doctor",
  "claude danger x",
  "niwa apply",
  "make test",
]
`

func diag(sev, layer, role, cmd, reason string) authority.RoleDiagnostic {
	return authority.RoleDiagnostic{Severity: sev, Layer: layer, Role: role, Command: cmd, Reason: reason}
}

// stripRule drops the rule each diagnostic names, for comparing the rest.
func stripRule(ds []authority.RoleDiagnostic) []authority.RoleDiagnostic {
	out := make([]authority.RoleDiagnostic, len(ds))
	for i, d := range ds {
		d.Rule = ""
		out[i] = d
	}
	return out
}

// Every bad entry gives exactly one diagnostic with the reason and severity
// the design's table names, the good entries stay, and the load doesn't
// fail.
func TestRoleResolverDiagnostics(t *testing.T) {
	res := parseWorkspace(t, rolesBase)
	o := parseOverlayBody(t, rolesOverlay)
	p, warnings, err := AuthorityPolicy(res.Config, o, nil)
	if err != nil {
		t.Fatalf("AuthorityPolicy: %v", err)
	}
	const (
		e, w     = authority.SeverityError, authority.SeverityWarning
		base, o_ = authority.RoleLayerBase, authority.RoleLayerOverlay
	)
	want := []authority.RoleDiagnostic{
		diag(e, base, "", "claude danger x", authority.ReasonDenyCovered),
		diag(e, base, "", "gh pr view 7", authority.ReasonAuthorityCovered),
		diag(e, base, "", "niwa apply", authority.ReasonApplyPipeline),
		diag(e, base, "", "echo $X", authority.ReasonShellSyntax),
		diag(e, base, "upkeep", "claude danger now", authority.ReasonDenyCovered),
		diag(e, base, "upkeep", "niwa release add", authority.ReasonDenyCovered),
		diag(e, base, "upkeep", "gh pr view 1", authority.ReasonAuthorityCovered),
		diag(e, base, "upkeep", "niwa apply", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "NIWA apply", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "niwa Apply --no-pull", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "niwa create", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "niwa init", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "niwa reset", authority.ReasonApplyPipeline),
		diag(e, base, "upkeep", "echo $X", authority.ReasonShellSyntax),
		diag(e, base, "upkeep", "ls *", authority.ReasonShellSyntax),
		diag(e, base, "upkeep", `gh "pr" checks`, authority.ReasonShellSyntax),
		diag(e, base, "upkeep", "cat ~/x", authority.ReasonShellSyntax),
		diag(e, base, "upkeep", "gh pr checks;ls", authority.ReasonShellSyntax),
		diag(e, base, "upkeep", "foo #bar", authority.ReasonShellSyntax),
		diag(w, base, "upkeep", "git status", authority.ReasonUncovered),
		diag(w, o_, "", "", authority.ReasonRoleLiftableInOverlay),
		diag(w, o_, "upkeep", "", authority.ReasonBaseRoleRedefined),
		diag(w, o_, "fleet", "claude MCP list", authority.ReasonNotLiftable),
		diag(w, o_, "fleet", "claude mcp list --json", authority.ReasonNotLiftable),
		diag(w, o_, "fleet", "claude doctor", authority.ReasonNotLiftable),
		diag(e, o_, "fleet", "claude danger x", authority.ReasonDenyCovered),
		diag(e, o_, "fleet", "niwa apply", authority.ReasonApplyPipeline),
		diag(w, o_, "fleet", "make test", authority.ReasonUncovered),
	}
	got := stripRule(p.RoleDiagnostics)
	for _, d := range want {
		n := 0
		for _, g := range got {
			if g == d {
				n++
			}
		}
		if n != 1 {
			t.Errorf("diagnostic %+v appears %d times, want once", d, n)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d diagnostics, want %d:\n%+v", len(got), len(want), got)
	}

	if c := p.ResolvedRoles["upkeep"].Commands; !reflect.DeepEqual(c, [][]string{{"claude", "plugin", "list"}, {"gh", "run", "list"}}) {
		t.Errorf("upkeep commands = %q, want the base role's good entries alone", c)
	}
	if r := p.ResolvedRoles["upkeep"]; r.Layer != authority.RoleLayerBase {
		t.Errorf("upkeep layer = %q, want base", r.Layer)
	}
	fleet, ok := p.ResolvedRoles["fleet"]
	if !ok || fleet.Layer != authority.RoleLayerOverlay || !reflect.DeepEqual(fleet.Commands, [][]string{{"claude", "mcp", "list"}}) {
		t.Errorf("fleet = %+v, want the overlay role with claude mcp list alone", fleet)
	}
	if !reflect.DeepEqual(p.Roles["fleet"], []authority.Authority{authority.MergePR}) {
		t.Errorf("fleet authorities = %v", p.Roles["fleet"])
	}
	for _, line := range warnings {
		if strings.Contains(line, "has no effect") {
			t.Errorf("the overlay roles tombstone still prints: %q", line)
		}
	}
	for _, d := range p.RoleDiagnostics {
		if !slices.Contains(warnings, d.String()) {
			t.Errorf("diagnostic %q is not among the warnings", d.String())
		}
	}
}

// A diagnostic names the rule that covered the entry: the deny rule, the
// built-in deny rule or the authority rule.
func TestRoleResolverNamesTheCoveringRule(t *testing.T) {
	p, _, err := AuthorityPolicy(parseWorkspace(t, rolesBase).Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]string{}
	for _, d := range p.RoleDiagnostics {
		if d.Role == "upkeep" {
			rules[d.Command] = d.Rule
		}
	}
	for cmd, want := range map[string]string{
		"claude danger now": "claude danger",
		"niwa release add":  "niwa release add",
		"gh pr view 1":      "gh pr view",
	} {
		if rules[cmd] != want {
			t.Errorf("%s: rule %q, want %q", cmd, rules[cmd], want)
		}
	}
	for _, d := range p.RoleDiagnostics {
		if d.Command == "gh pr view 1" && !strings.Contains(d.String(), "gh pr view") {
			t.Errorf("authority-covered line %q does not name the rule", d.String())
		}
	}
}

// With no overlay, a base role entry outside role_liftable still lifts.
func TestRoleResolverBaseRolesIgnoreLiftable(t *testing.T) {
	p, _, err := AuthorityPolicy(parseWorkspace(t, rolesBase).Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(p.ResolvedRoles["upkeep"].Commands, func(w []string) bool {
		return reflect.DeepEqual(w, []string{"gh", "run", "list"})
	}) {
		t.Errorf("upkeep commands = %q, want gh run list kept", p.ResolvedRoles["upkeep"].Commands)
	}
}

// A personal config can't add a role, a liftable entry or a machine
// assignment: the keys are ignored with a warning naming each.
func TestGlobalOverrideIgnoresAuthorityKeys(t *testing.T) {
	o, err := ParseGlobalConfigOverride([]byte(`
[global]
instance_roles = []

[global.authority.roles.x]
commands = ["claude plugin list"]

[global.gate.commands]
role_liftable = ["claude plugin list"]

[workspaces.ws.authority]
level = "autonomous"

[workspaces.ws.gate.commands]
ask = ["x"]

[[workspaces.ws.instance_roles]]
roles = ["x"]
`))
	if err != nil {
		t.Fatalf("ParseGlobalConfigOverride: %v", err)
	}
	for _, key := range []string{
		"global.authority", "global.gate", "global.instance_roles",
		"workspaces.ws.authority", "workspaces.ws.gate", "workspaces.ws.instance_roles",
	} {
		n := 0
		for _, w := range o.Warnings {
			if strings.Contains(w, key+" ") || strings.HasSuffix(w, key) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("warnings %q name %s %d times, want once", o.Warnings, key, n)
		}
	}
}
