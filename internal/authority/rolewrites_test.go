package authority

import (
	"slices"
	"testing"
)

// A role's writes entries reach the check document's roles, and a withheld
// session's roles carry none.
func TestCheckRolesWrites(t *testing.T) {
	p := Policy{ResolvedRoles: map[string]ResolvedRole{
		"config-edit": {Writes: []string{"public/dot-niwa/.niwa/hooks/**"}},
		"plain":       {},
	}}
	got := checkRoles(p, []string{"plain", "config-edit"}, SourceLaunchRecord, false)
	if len(got) != 2 || !slices.Equal(got[0].Writes, []string{"public/dot-niwa/.niwa/hooks/**"}) || got[1].Writes != nil {
		t.Errorf("checkRoles = %+v, want config-edit's writes and none for plain", got)
	}
	for _, r := range checkRoles(p, []string{"config-edit"}, SourceLaunchRecord, true) {
		if r.Writes != nil || !r.Withheld {
			t.Errorf("withheld role = %+v, want no writes", r)
		}
	}
}

// MatchWrite compares components without case, * as one component and a
// trailing ** as one or more.
func TestMatchWrite(t *testing.T) {
	cases := []struct {
		pattern string
		rel     []string
		want    bool
	}{
		{"public/dot-niwa/.niwa/hooks/**", []string{"public", "dot-niwa", ".niwa", "hooks", "a", "b.sh"}, true},
		{"public/dot-niwa/.niwa/hooks/**", []string{"PUBLIC", "Dot-Niwa", ".NIWA", "hooks", "a.sh"}, true},
		{"public/dot-niwa/.niwa/hooks/**", []string{"public", "dot-niwa", ".niwa", "hooks"}, false},
		{"public/dot-niwa/.niwa/hooks/*", []string{"public", "dot-niwa", ".niwa", "hooks", "a.sh"}, true},
		{"public/dot-niwa/.niwa/hooks/*", []string{"public", "dot-niwa", ".niwa", "hooks", "a", "b.sh"}, false},
		{"public/dot-niwa/.niwa/hooks/*", []string{"public", "niwa", ".niwa", "hooks", "a.sh"}, false},
	}
	for _, c := range cases {
		if got := MatchWrite(c.pattern, c.rel); got != c.want {
			t.Errorf("MatchWrite(%q, %q) = %v, want %v", c.pattern, c.rel, got, c.want)
		}
	}
}
