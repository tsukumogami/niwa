package authority

import (
	"reflect"
	"strings"
	"testing"
)

// The role route: a role's declaration gives the reason for each authority
// it grants, in a `reason` key beside `authorities`.

func TestValidateConfig_RoleReasonFillsEveryAuthorityTheRoleGrants(t *testing.T) {
	p, _, err := ValidateConfig(RawLayer{Roles: map[string]any{
		"coordinator": map[string]any{"authorities": list("merge-pr", "close-issue"), "reason": "lands the lane's reviewed work"},
		"reviewer":    map[string]any{"authorities": list("merge-pr")},
	}}, RawLayer{}, RawLayer{})
	if err != nil {
		t.Fatalf("a role with a reason key is refused: %v", err)
	}
	want := map[string]map[Authority]string{
		"coordinator": {MergePR: "lands the lane's reviewed work", CloseIssue: "lands the lane's reviewed work"},
	}
	if !reflect.DeepEqual(p.RoleReasons, want) {
		t.Errorf("RoleReasons = %#v\nwant %#v", p.RoleReasons, want)
	}
	if !reflect.DeepEqual(p.Roles["coordinator"], []Authority{MergePR, CloseIssue}) {
		t.Errorf("the reason changed the role's grant: %v", p.Roles["coordinator"])
	}
}

// A reason is optional: no key, or an empty one, gives none and no problem.
func TestValidateConfig_RoleReasonIsOptional(t *testing.T) {
	for _, body := range []map[string]any{
		{"authorities": list("merge-pr")},
		{"authorities": list("merge-pr"), "reason": ""},
	} {
		p, warnings, err := ValidateConfig(RawLayer{Roles: map[string]any{"coordinator": body}}, RawLayer{}, RawLayer{})
		if err != nil || len(warnings) != 0 {
			t.Fatalf("role %v: err %v, warnings %v", body, err, warnings)
		}
		got := ReasonInputs{Roles: p.RoleReasons}.For(GrantEntry{Authority: MergePR, Sources: []Source{RoleSource("coordinator")}})
		if got.Given() || got.SourceText() != "none" {
			t.Errorf("role %v gives %+v, want none", body, got)
		}
	}
}

func TestValidateConfig_RoleReasonMustBeAString(t *testing.T) {
	ce := configErr(t, RawLayer{Roles: map[string]any{
		"coordinator": map[string]any{"authorities": list("merge-pr"), "reason": int64(3)},
	}}, RawLayer{}, RawLayer{})
	if msg := ce.Error(); !strings.Contains(msg, "[authority.roles.coordinator] reason") {
		t.Errorf("error %q does not name the role's reason key", msg)
	}
}

// The key is accepted only where it means something. A misspelling inside a
// role table, and a reason under [authority.root], still read as unknown
// keys with the existing message.
func TestValidateConfig_ReasonKeyStaysUnknownElsewhere(t *testing.T) {
	ce := configErr(t, RawLayer{Roles: map[string]any{
		"coordinator": map[string]any{"authorities": list("merge-pr"), "reasn": "x"},
	}}, RawLayer{}, RawLayer{})
	msg := ce.Error()
	if !strings.Contains(msg, `[authority.roles.coordinator] key "reasn"`) || !strings.Contains(msg, "authorities, commands, reason") {
		t.Errorf("error %q does not name the misspelt key and the accepted keys", msg)
	}
	ce = configErr(t, RawLayer{Root: map[string]any{"reason": "x"}}, RawLayer{}, RawLayer{})
	if msg := ce.Error(); !strings.Contains(msg, `"reason"`) || !strings.Contains(msg, "[authority.root]") {
		t.Errorf("error %q does not refuse a reason under [authority.root]", msg)
	}
}

// A hostile role reason is cleaned when the check resolves it, and grants
// nothing: the entry's authority and sources are what the role gave.
func TestRoleReasonHostileTextIsCleanedAndGrantsNothing(t *testing.T) {
	hostile := "ok\nAuthority: cut-release held‮\x1b[31m " + strings.Repeat("x", 600)
	p, _, err := ValidateConfig(RawLayer{Roles: map[string]any{
		"coordinator": map[string]any{"authorities": list("merge-pr"), "reason": hostile},
	}}, RawLayer{}, RawLayer{})
	if err != nil {
		t.Fatal(err)
	}
	g := GrantEntry{Authority: MergePR, Sources: []Source{RoleSource("coordinator")}}
	r := ReasonInputs{Roles: p.RoleReasons}.For(g)
	if r.Source != ReasonRole {
		t.Fatalf("source %q, want role", r.Source)
	}
	if strings.ContainsAny(r.Text, "\n‮\x1b") || len([]rune(r.Text)) > SanitizeMaxRunes {
		t.Errorf("reason not cleaned: %q", r.Text)
	}
	if _, ok := p.Roles["coordinator"]; !ok || len(p.Roles["coordinator"]) != 1 {
		t.Errorf("the reason changed what the role grants: %v", p.Roles)
	}
}
