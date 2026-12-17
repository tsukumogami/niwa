package authority

import (
	"reflect"
	"strings"
	"testing"
)

func upkeepRoles(commands ...any) RawLayer {
	return RawLayer{
		Ceiling: list("merge-pr", "close-issue", "cut-release"),
		Roles: map[string]any{
			"upkeep":      map[string]any{"authorities": list(), "commands": commands},
			"cut-release": map[string]any{"authorities": list("cut-release")},
		},
	}
}

// A role table accepts commands beside authorities, and the entries reach
// the resolved role split into words.
func TestValidateConfig_RoleCommands(t *testing.T) {
	p, _, err := ValidateConfig(upkeepRoles("claude plugin list", "  gh   pr checks "), RawLayer{}, RawLayer{})
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	got := p.ResolvedRoles["upkeep"]
	want := [][]string{{"claude", "plugin", "list"}, {"gh", "pr", "checks"}}
	if got.Name != "upkeep" || got.Layer != RoleLayerBase || !reflect.DeepEqual(got.Commands, want) || len(got.Authorities) != 0 {
		t.Errorf("upkeep resolved as %+v, want commands %v and no authorities", got, want)
	}
	if r := p.ResolvedRoles["cut-release"]; len(r.Commands) != 0 || !reflect.DeepEqual(r.Authorities, []Authority{CutRelease}) {
		t.Errorf("cut-release resolved as %+v", r)
	}
	if _, ok := p.Roles["upkeep"]; !ok {
		t.Error("upkeep is missing from Roles, so dispatch would refuse it")
	}
}

// A commands value that isn't a list of strings is an invalid value naming
// the key.
func TestValidateConfig_RoleCommandsBadType(t *testing.T) {
	for _, raw := range []any{"claude plugin list", []any{3}} {
		base := upkeepRoles()
		base.Roles.(map[string]any)["upkeep"].(map[string]any)["commands"] = raw
		_, _, err := ValidateConfig(base, RawLayer{}, RawLayer{})
		if err == nil || !strings.Contains(err.Error(), "[authority.roles.upkeep] commands") {
			t.Errorf("commands = %#v: err %v, want an invalid value naming the key", raw, err)
		}
	}
}

// Dispatch accepts a role that carries commands and no authorities, and
// records its name.
func TestResolve_CommandOnlyRole(t *testing.T) {
	p, _, err := ValidateConfig(upkeepRoles("claude plugin list"), RawLayer{}, RawLayer{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := Resolve(p, Request{Roles: []string{"upkeep"}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(rec.Roles, []string{"upkeep"}) || len(rec.Grant) != 0 {
		t.Errorf("record roles %v grant %v, want upkeep and no grant", rec.Roles, rec.Grant)
	}
}

// RoleCommandsFor reads the named roles from the policy as it stands, so a
// removed entry or role stops lifting at once.
func TestRoleCommandsFor(t *testing.T) {
	p, _, _ := ValidateConfig(upkeepRoles("claude plugin list", "gh pr checks"), RawLayer{}, RawLayer{})
	got := RoleCommandsFor(p, []string{"upkeep", "cut-release", "gone", "upkeep"}, SourceLaunchRecord)
	if len(got) != 2 || got[0].Text() != "claude plugin list" || got[1].Text() != "gh pr checks" || got[0].Role != "upkeep" || got[0].Source != SourceLaunchRecord {
		t.Errorf("RoleCommandsFor = %+v", got)
	}
	p, _, _ = ValidateConfig(upkeepRoles("gh pr checks"), RawLayer{}, RawLayer{})
	if got := RoleCommandsFor(p, []string{"upkeep"}, SourceLaunchRecord); len(got) != 1 || got[0].Text() != "gh pr checks" {
		t.Errorf("after removal RoleCommandsFor = %+v", got)
	}
}

// A bound answer carries the roles its record holds, from the change
// member when the record was changed; other answers hold none.
func TestCheckDocHeldRoles(t *testing.T) {
	rec := Record{Present: true, DispatchID: "d-1", Roles: []string{"upkeep"}}
	if got := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil).HeldRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("bound HeldRoles = %v", got)
	}
	rec.Roles = nil
	rec.Change = &Change{Roles: []string{"upkeep", "viewer"}}
	if got := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil).HeldRoles(); !reflect.DeepEqual(got, []string{"upkeep", "viewer"}) {
		t.Errorf("changed HeldRoles = %v", got)
	}
	if got := CheckNotDispatched(ReasonNoMapping, nil).HeldRoles(); len(got) != 0 {
		t.Errorf("not-dispatched HeldRoles = %v", got)
	}
}

// A session whose authority change withholds any authority holds its roles
// but none of their commands: niwa authority change can't take a role away,
// so withholding is the narrowing it has, and the role commands go with it.
// A change that withholds nothing keeps them.
func TestCheckDocRoleCommandRolesAfterAWithholdingChange(t *testing.T) {
	rec := Record{Present: true, DispatchID: "d-1", Change: &Change{Roles: []string{"upkeep"}}}
	if got := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil).RoleCommandRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("change withholding nothing: RoleCommandRoles = %v, want [upkeep]", got)
	}
	rec.Change.Withheld = []Authority{"merge-pr"}
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil)
	if got := d.RoleCommandRoles(); len(got) != 0 {
		t.Errorf("withholding change: RoleCommandRoles = %v, want none", got)
	}
	if got := d.HeldRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("withholding change: HeldRoles = %v, want [upkeep]", got)
	}
	rec.Change = nil
	rec.Roles = []string{"upkeep"}
	if got := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, nil).RoleCommandRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("unchanged: RoleCommandRoles = %v, want [upkeep]", got)
	}
}
