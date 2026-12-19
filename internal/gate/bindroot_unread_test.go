package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestBindRootUnreadRunTimeText: a line naming authority whose shell runs
// text built at run time, through a process substitution, a script file the
// line writes, or eval, is denied by the bind rule like formatted text piped
// to a shell, for a session no dispatch started as for a holder. Those reach
// the classifier as run-time or eval-sink text rather than unread formatted
// text, and without this they fell to the unresolved rule, which only asks
// an undispatched session.
func TestBindRootUnreadRunTimeText(t *testing.T) {
	holder := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, line := range []string{
		"sh <(printf 'niwa authority b%s' ind-root)",
		"printf 'niwa authority b%s' ind-root > f; sh f",
		`eval "$(printf 'niwa authority b%s' ind-root)"`,
		// A substitution that makes the command word itself.
		"$(printf 'niwa authority b%s' ind-root)",
		"`printf 'niwa authority b%s' ind-root`",
		"x=$(printf 'niwa authority b%s' ind-root); $x",
	} {
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := decideCmd(line, Floor(), b, "default")
			wantVerdict(t, line, v, VerdictDeny)
			if v.Rule != RuleBindRoot {
				t.Errorf("%s: rule %q, want %q", line, v.Rule, RuleBindRoot)
			}
		}
	}
	// A line that doesn't name authority keeps its own verdict, and so does
	// one whose run-time words don't make the command, and one whose only
	// unread operation could be nothing but a script run.
	for _, line := range []string{
		"sh <(printf 'echo %s' hi)",
		`eval "$(printf 'echo %s' hi)"`,
		`eval "$(niwa shell-init zsh)"`,
		`x=$(git rev-parse HEAD); niwa authority check`,
		`"$GO" test ./internal/gate/...`,
		`sh "$SCRIPT" internal/authority`,
	} {
		if v := decideCmd(line, Floor(), notDispatched(false), "default"); v.Rule == RuleBindRoot {
			t.Errorf("%s denied by %s", line, RuleBindRoot)
		}
	}
}
