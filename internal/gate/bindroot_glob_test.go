package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestBindRootGlobWordsReadShellBrackets: a glob word on a niwa authority
// bind-root line is matched as the shell reads it. [!x] is negation, as
// [^x] is, so auth[!x]rity could be authority; case is folded, and a range
// spanning the cases ([Z-a]) is also read as written; and a pattern Go
// can't read, such as [o-] (the set {o, -} to bash), counts as a match. Each line is denied by the bind-root rule in every session, as
// the literal spelling is.
func TestBindRootGlobWordsReadShellBrackets(t *testing.T) {
	denied := []string{
		"niwa authority bind-root",
		"niwa auth[!x]rity bind-r[!x]ot",
		"niwa auth[!.]rity bind-r[!.]ot",
		"niwa authority bind-r[!x]ot",
		"niwa AUTH[!X]RITY BIND-R[!X]OT",
		"niwa auth[o-]rity bind-r[o-]ot",
		"niwa authority bind-r[o-]ot",
		"timeout 30 niwa auth[!x]rity bind-r[!x]ot",
		"echo auth[!x]rity bind-$X | sh",
		// A range spanning the cases: [Z-a] holds a in ASCII, but folded
		// to [z-a] it is reversed and matches nothing.
		"niwa [Z-a]uthority bind-[Z-r]oot",
		"niwa authority bind-[Z-r]oot",
		"timeout 30 niwa [Z-a]uthority bind-[Z-r]oot",
		"env niwa [Z-a]uthority bind-[Z-r]oot",
	}
	allowed := []string{
		"niwa auth[!x]rity bind-r[.]ot",
		"niwa auth[!x]rity check",
	}
	sessions := []struct {
		name string
		b    Binding
	}{
		{"bound holding everything", everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))},
		{"not dispatched", everyRole(notDispatched(false))},
	}
	for _, s := range sessions {
		for _, line := range denied {
			v := decideCmd(line, Floor(), s.b, "default")
			if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
				t.Errorf("%s: %s: %s %q, want deny by %s", s.name, line, v.Verdict, v.Rule, RuleBindRoot)
			}
		}
		for _, line := range allowed {
			if v := decideCmd(line, Floor(), s.b, "default"); v.Rule == RuleBindRoot {
				t.Errorf("%s: %s: denied by %s", s.name, line, RuleBindRoot)
			}
		}
	}
	hit := func(line string) bool {
		for _, c := range shellops.Classify(line, Floor().ShellopsOptions()).Commands {
			if BindRootCommand(c) {
				return true
			}
		}
		return false
	}
	for _, line := range denied[1:] {
		if !hit(line) {
			t.Errorf("%s: the parsed check doesn't find it", line)
		}
	}
	for _, line := range allowed {
		if hit(line) {
			t.Errorf("%s: the parsed check finds it", line)
		}
	}
}
