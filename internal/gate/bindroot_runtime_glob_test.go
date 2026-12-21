package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// runTimeGlobSessions are the sessions the run-time glob rows are decided
// for: one holding every authority and role, and one no dispatch started.
func runTimeGlobSessions() []struct {
	name string
	b    Binding
} {
	return []struct {
		name string
		b    Binding
	}{
		{"bound holding everything", everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))},
		{"not dispatched", everyRole(notDispatched(false))},
	}
}

// TestBindRootRunTimeGlobOperandNeedsARunner: on a command that isn't niwa,
// a glob operand that could match authority, followed by a run-time word,
// counts as a possible niwa line only when the command could run its words
// or hand them to a shell. A literal program that does neither, whatever
// options a glob expands to (cp, mv, ls, echo to the terminal), can't make
// a niwa line of them, so its line isn't denied by the root-binding rule.
// rsync can: a glob matching a file named -e gives it a program to run.
// Where
// the rule still denies on a glob operand, the reason names the ./ rewrite,
// which keeps the glob's matches and can't be the word authority.
func TestBindRootRunTimeGlobOperandNeedsARunner(t *testing.T) {
	harmless := []string{
		`cp [!.]* "$dest"`,
		`ls -d [!.]* "$x"`,
		`cp * "$dest"`,
		`mv auth[!x]rity "$d"`,
		`echo [!.]* "$x"`,
	}
	stillDenied := []string{
		`./run [!.]* "$d"`,
		`timeout 30 [!.]* "$d"`,
		`echo [!.]* "$x" | sh`,
		// A glob can expand to an option word (a file named -e), and
		// rsync's -e runs a program with the destination's host as its
		// next word.
		`rsync -a [!.]* "$d"`,
		`rsync -a -e "$r" [!.]* "$d"`,
	}
	for _, s := range runTimeGlobSessions() {
		for _, line := range harmless {
			if v := decideCmd(line, Floor(), s.b, "default"); v.Rule == RuleBindRoot {
				t.Errorf("%s: %s: denied by %s: %q", s.name, line, RuleBindRoot, v.Reason)
			}
		}
		for _, line := range stillDenied {
			v := decideCmd(line, Floor(), s.b, "default")
			if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
				t.Errorf("%s: %s: %s %q, want deny by %s", s.name, line, v.Verdict, v.Rule, RuleBindRoot)
				continue
			}
			if !strings.Contains(v.Reason, "./[!.]*") {
				t.Errorf("%s: %s: the reason doesn't name the ./ rewrite: %q", s.name, line, v.Reason)
			}
		}
		// A literal authority is read as before, with no rewrite to name.
		v := decideCmd(`cp authority "$dest"`, Floor(), s.b, "default")
		if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
			t.Errorf("%s: cp authority \"$dest\": %s %q, want deny by %s", s.name, v.Verdict, v.Rule, RuleBindRoot)
		} else if strings.Contains(v.Reason, "./") {
			t.Errorf("%s: cp authority \"$dest\": the reason names a glob rewrite: %q", s.name, v.Reason)
		}
	}
}
