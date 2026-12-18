package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestBindRootSpliced: the "authority, then a run-time word" rule applies to
// every command's words, not only niwa's, and to the line as written, so a
// bind-root put together at run time is denied with rule builtin:bind-root:
// a word after authority that is bind- and an expansion, or a format string
// another program fills in, or any run-time word after a literal authority.
// A line where no run-time word or no bind prefix follows authority isn't.
func TestBindRootSpliced(t *testing.T) {
	holder := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, line := range []string{
		"printf 'niwa authority bind-%s' root | sh",
		"x authority bind-$X",
		`echo authority "bind-$(echo root)"`,
		"x authority $X",
		"x AUTHORITY bind-r${Y}",
		"printf 'authority bind-ro%st' o | sh",
	} {
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := decideCmd(line, Floor(), b, "default")
			wantVerdict(t, line, v, VerdictDeny)
			if v.Rule != RuleBindRoot {
				t.Errorf("%s: rule %q, want %q", line, v.Rule, RuleBindRoot)
			}
		}
	}
	for _, line := range []string{
		"niwa authority check",
		"echo authority check",
		"grep authority docs",
		"echo $X authority",
		"x authority bindings",
		"printf 'bind-%s' root",
	} {
		if v := decideCmd(line, Floor(), notDispatched(false), "default"); v.Rule == RuleBindRoot {
			t.Errorf("%s denied by %s", line, RuleBindRoot)
		}
	}
}
