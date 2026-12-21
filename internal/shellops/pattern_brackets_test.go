package shellops

import "testing"

// PatternCouldMatch reads a pattern as bash does, escapes included: [!x] is
// negated, a quoted ! or ^ (escaped in the pattern) is a member, and an
// escaped * matches only itself.
func TestPatternCouldMatchReadsShellBrackets(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"cu[!x]l", "curl", true},
		{"cu[!.]l", "cu.l", false},
		{"cu[!.]l", "curl", true},
		// A negated letter is wider than bash: callers fold case.
		{"cu[!r]l", "curl", true},
		{"cu[!a-z]l", "curl", true},
		{"GH_TOK[!x]N", "GH_TOKEN", true},
		{`cu[\!x]l`, "curl", false},
		{`cu[\!x]l`, "cu!l", true},
		{`cu[\^x]l`, "curl", false},
		{`cu[\!r]l`, "curl", true},
		{`cu\*l`, "curl", false},
		{"c[[:u]r[!x]", "curl", true},
	} {
		if got := PatternCouldMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("PatternCouldMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}
