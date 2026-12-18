package authority

import (
	"strings"
	"testing"
)

// An overlay role or roles table of the wrong type is dropped with a
// wrong-type warning instead of failing the policy, and the base roles and
// the overlay's well-formed roles stand.
func TestValidateConfig_OverlayRoleOfTheWrongType(t *testing.T) {
	base := RawLayer{Roles: map[string]any{
		"upkeep": map[string]any{"authorities": []any{}, "commands": []any{"claude plugin list"}},
	}}
	for _, tc := range []struct {
		name     string
		roles    any
		wantRole string
		kept     []string
	}{
		{"commands not a list", map[string]any{
			"broken": map[string]any{"authorities": []any{}, "commands": int64(5)},
			"good":   map[string]any{"authorities": []any{}, "commands": []any{"claude mcp list"}},
		}, "broken", []string{"good"}},
		{"command not a string", map[string]any{
			"broken": map[string]any{"commands": []any{int64(1)}},
		}, "broken", nil},
		{"authorities not a list", map[string]any{
			"broken": map[string]any{"authorities": "merge-pr"},
		}, "broken", nil},
		{"unknown key", map[string]any{
			"broken": map[string]any{"authority": []any{}},
		}, "broken", nil},
		{"role not a table", map[string]any{"broken": int64(3)}, "broken", nil},
		{"roles not a table", int64(5), "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, err := ValidateConfig(base, RawLayer{Roles: tc.roles}, RawLayer{})
			if err != nil {
				t.Fatalf("ValidateConfig failed: %v", err)
			}
			var wrong []RoleDiagnostic
			for _, d := range p.RoleDiagnostics {
				if d.Reason == ReasonWrongType {
					wrong = append(wrong, d)
				}
			}
			if len(wrong) != 1 || wrong[0].Severity != SeverityWarning || wrong[0].Layer != RoleLayerOverlay || wrong[0].Role != tc.wantRole {
				t.Fatalf("wrong-type diagnostics = %+v", wrong)
			}
			if !strings.Contains(wrong[0].String(), "ignored (warning: wrong-type)") {
				t.Errorf("String() = %q", wrong[0].String())
			}
			if _, ok := p.ResolvedRoles["broken"]; ok {
				t.Errorf("the broken role was kept")
			}
			if r, ok := p.ResolvedRoles["upkeep"]; !ok || len(r.Commands) != 1 {
				t.Errorf("base role upkeep = %+v", r)
			}
			for _, name := range tc.kept {
				if _, ok := p.ResolvedRoles[name]; !ok {
					t.Errorf("overlay role %s was dropped", name)
				}
			}
		})
	}
}

// A base role of the wrong type still fails the policy: the base config is
// the workspace's own and is held to its schema.
func TestValidateConfig_BaseRoleOfTheWrongTypeStillFails(t *testing.T) {
	base := RawLayer{Roles: map[string]any{"broken": map[string]any{"commands": int64(5)}}}
	if _, _, err := ValidateConfig(base, RawLayer{}, RawLayer{}); err == nil {
		t.Fatal("ValidateConfig accepted a base role of the wrong type")
	}
}
