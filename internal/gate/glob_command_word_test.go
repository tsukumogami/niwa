package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// A glob command word is matched against gated programs, shells, runners,
// scripts and command rules as bash reads it: [!x] is negated as [^x] is,
// and a [: that never closes is a member. (A POSIX class in a command word
// doesn't get this far: the line is refused as unparseable.) Each line
// must be decided exactly as the line with the same word spelled the way the
// matcher already read, and that line is never let through for a dispatched
// session.
func TestGlobCommandWordReadsShellBrackets(t *testing.T) {
	p := Floor()
	for _, tc := range []struct{ cmd, same string }{
		{"g[!x]t push --force origin main", "g[^x]t push --force origin main"},
		{"g[!x] pr merge 1", "g[^x] pr merge 1"},
		{"cu[!x]l x", "cu[^x]l x"},
		{"merge-exe[!x].sh", "merge-exe[^x].sh"},
		{"bash merge-exe[!x].sh", "bash merge-exe[^x].sh"},
		{"ba[!x]h -c 'gh pr merge 1'", "ba[^x]h -c 'gh pr merge 1'"},
		{"[[:g]i[!x] push --force origin main", "[[:g]i[^x] push --force origin main"},
		{"gh api graph[!x]l", "gh api graph[^x]l"},
		// Bash matches [!I] against the i on disk, and [!A-Z] too.
		{"g[!I]t push --force origin main", "g[^x]t push --force origin main"},
		{"g[!A-Z]t push --force origin main", "g[^x]t push --force origin main"},
		{"cu[!R]l x", "cu[^x]l x"},
		// A quoted ! is a member, so each could be the gated script.
		{`bash merge-exec[\!.]sh`, "bash merge-exec[.]sh"},
		{`bash merge-exec["!."]sh`, "bash merge-exec[.]sh"},
		{`bash merge-exec['!'.]sh`, "bash merge-exec[.]sh"},
		{`bash land-merge[\!.]sh`, "bash land-merge[.]sh"},
	} {
		for i, b := range []Binding{bound(authority.Autonomous, ""), notDispatched(false)} {
			ref := decideCmd(tc.same, p, b, "default")
			if i == 0 && ref.Verdict == VerdictNone {
				t.Fatalf("%s: the reference line is let through: %+v", tc.same, ref)
			}
			v := decideCmd(tc.cmd, p, b, "default")
			if v.Verdict != ref.Verdict || v.Rule != ref.Rule || v.Reason != ref.Reason {
				t.Errorf("%s: %s %q %q, want %s %q %q as for %s", tc.cmd, v.Verdict, v.Rule, v.Reason, ref.Verdict, ref.Rule, ref.Reason, tc.same)
			}
		}
	}
}
