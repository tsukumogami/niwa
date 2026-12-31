package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// A line both readings of awk's words find something in keeps both findings:
// the protected path in what one takes as the program, and the program known
// only at run time that the other finds.
func TestAwkKeepsBothFindings(t *testing.T) {
	env, inst := protectFixture(t)
	for _, line := range []string{
		`gawk -Fe -vf=.git/config "$P" .git/config`,
		`gawk -Fe -vf=.git/config -e"$P" .git/config`,
	} {
		v := decideTakes(line, "/bin/bash", inst, env, bound(authority.Autonomous, authority.PermissionModeNone))
		rules := map[string]bool{}
		for _, it := range v.Items {
			rules[it.Rule] = true
		}
		if v.Verdict != VerdictDeny || !rules[RuleGateWrite] || !rules[RuleUnresolved] {
			t.Errorf("%s: %s, rules %v, want a deny with a gate-write and an unresolved", line, v.Verdict, rules)
		}
	}
}

// In a plugin's folder a pattern with a space in it is refused, though awk
// only reads: the word after the space looks like a folder there (niwa#2211).
// The rows are here so that a change to how awk's words are read shows when it
// changes this answer too. The second changes when that issue is repaired.
func TestAwkPatternWithASpace(t *testing.T) {
	env, _ := protectFixture(t)
	plugin := filepath.Join(env.Home, ".claude", "plugins", "cache", "m", "p", "1")
	writeFile(t, filepath.Join(plugin, "notes.md"), "x\n")
	for _, tc := range []struct{ cmd, want string }{
		{`awk '/setup_issue_backed/{f=1} f' notes.md`, VerdictNone},
		{`awk '/^## setup_issue_backed/{f=1} f' notes.md`, VerdictDeny},
	} {
		got := decideTakes(tc.cmd, "/bin/bash", plugin, env, bound(authority.Autonomous, authority.PermissionModeNone))
		if got.Verdict != tc.want {
			t.Errorf("%s: %s/%s, want %s", tc.cmd, got.Verdict, got.Rule, tc.want)
		}
	}
}
