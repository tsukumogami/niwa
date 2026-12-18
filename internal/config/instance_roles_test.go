package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
)

// instanceRolesBase declares upkeep, a role a machine entry may name.
const instanceRolesBase = `
[gate.commands]
ask = ["claude"]

[authority]
ceiling = ["merge-pr"]

[authority.roles.upkeep]
authorities = []
commands = ["claude plugin list"]
`

// instanceRolesMachine is a machine config with [global] keys and two
// [[instance_roles]] entries, one naming a role no layer declares.
const instanceRolesMachine = `[global]
clone_protocol = "ssh"

[[instance_roles]]
instance = "/ws/inst-1"
instance_created = 2026-03-04T05:06:07Z
host = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
roles = ["upkeep", "ghost"]

[[instance_roles]]
instance = "/ws/inst-2"
instance_created = "2026-03-04T05:06:08Z"
host = "0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0"
roles = ["upkeep"]
`

// TestAuthorityPolicyInstanceRoles: the machine config's [[instance_roles]]
// entries reach the authority policy; a role no layer declares is skipped
// with an unknown-role warning.
func TestAuthorityPolicyInstanceRoles(t *testing.T) {
	global, err := ParseGlobalConfig([]byte(instanceRolesMachine))
	if err != nil {
		t.Fatal(err)
	}
	p, warnings, err := AuthorityPolicy(parseWorkspace(t, instanceRolesBase).Config, nil, global)
	if err != nil {
		t.Fatalf("AuthorityPolicy: %v", err)
	}
	if len(p.InstanceRoles) != 2 {
		t.Fatalf("entries = %+v", p.InstanceRoles)
	}
	first := p.InstanceRoles[0]
	if first.Instance != "/ws/inst-1" || !first.InstanceCreated.Equal(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)) || !reflect.DeepEqual(first.Roles, []string{"upkeep"}) {
		t.Errorf("first entry = %+v", first)
	}
	if !p.InstanceRoles[1].InstanceCreated.Equal(time.Date(2026, 3, 4, 5, 6, 8, 0, time.UTC)) {
		t.Errorf("second entry = %+v", p.InstanceRoles[1])
	}
	if !hasWarning(warnings, "unknown-role", "ghost") {
		t.Errorf("warnings = %q, want an unknown-role line naming ghost", warnings)
	}
}

// TestAuthorityPolicyInstanceRolesInvalid: a malformed [[instance_roles]]
// table gives an instance-roles-invalid warning and no machine role, and
// the rest of the policy still loads.
func TestAuthorityPolicyInstanceRolesInvalid(t *testing.T) {
	for _, body := range []string{
		"instance_roles = \"upkeep\"\n",
		"[[instance_roles]]\ninstance = \"/ws/inst-1\"\nroles = [\"upkeep\"]\n",
		"[[instance_roles]]\ninstance = 7\ninstance_created = 2026-03-04T05:06:07Z\nhost = \"h\"\nroles = [\"upkeep\"]\n",
		"[instance_roles]\ninstance = \"/ws/inst-1\"\n",
	} {
		global, err := ParseGlobalConfig([]byte(body))
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		p, warnings, err := AuthorityPolicy(parseWorkspace(t, instanceRolesBase).Config, nil, global)
		if err != nil {
			t.Fatalf("%q: AuthorityPolicy: %v", body, err)
		}
		if len(p.InstanceRoles) != 0 {
			t.Errorf("%q: entries = %+v, want none", body, p.InstanceRoles)
		}
		if !hasWarning(warnings, "instance-roles-invalid") {
			t.Errorf("%q: warnings = %q, want instance-roles-invalid", body, warnings)
		}
		if r, ok := p.ResolvedRoles["upkeep"]; !ok || len(r.Commands) != 1 {
			t.Errorf("%q: the base role didn't load: %+v", body, p.ResolvedRoles)
		}
	}
}

func hasWarning(warnings []string, parts ...string) bool {
	for _, w := range warnings {
		all := true
		for _, p := range parts {
			if !strings.Contains(w, p) {
				all = false
			}
		}
		if all {
			return true
		}
	}
	return false
}

// TestSaveGlobalConfigKeepsInstanceRoles: a niwa rewrite of config.toml
// keeps the [[instance_roles]] entries as they were.
func TestSaveGlobalConfigKeepsInstanceRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "niwa", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(instanceRolesMachine), 0o600); err != nil {
		t.Fatal(err)
	}
	before := instanceRolesAt(t, path)
	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Global.CloneProtocol = "https"
	if err := SaveGlobalConfigTo(path, cfg); err != nil {
		t.Fatal(err)
	}
	after := instanceRolesAt(t, path)
	if !reflect.DeepEqual(before, after) || len(after) != 2 {
		t.Errorf("entries after a rewrite = %+v, want %+v", after, before)
	}
}

// instanceRolesAt reads the machine config at path and returns its
// resolved [[instance_roles]] entries.
func instanceRolesAt(t *testing.T, path string) []authority.InstanceRoleEntry {
	t.Helper()
	cfg, err := LoadGlobalConfigFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := AuthorityPolicy(parseWorkspace(t, instanceRolesBase).Config, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p.InstanceRoles
}
