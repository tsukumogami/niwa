package shellops

import "testing"

// A glob word's pattern keeps every quoted or escaped glob character
// escaped with a backslash, so whoever matches it reads [\!s] as the set
// {!, s}, as bash does, and not as a negation. Unquoted ones stay as they
// are, and a word with no unquoted glob character isn't a pattern at all.
func TestGlobPatternKeepsQuotedCharactersEscaped(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{`rm -f .claude/[\!s]ettings.json`, `.claude/[\!s]ettings.json`},
		{`rm -f .claude/["!"s]ettings.json`, `.claude/[\!s]ettings.json`},
		{`rm -f .claude/['!'s]ettings.json`, `.claude/[\!s]ettings.json`},
		{`rm -f .claude/[\^s]ettings.json`, `.claude/[\^s]ettings.json`},
		{`rm -f '*'.[ch]`, `\*.[ch]`},
		{`rm -f "a?b"*`, `a\?b*`},
		{`rm -f 'x[1]'*`, `x\[1\]*`},
		{`rm -f 'a\b'*`, `a\\b*`},
		{`rm -f [!s]x`, `[!s]x`},
		{`rm -f a[0-9]*`, `a[0-9]*`},
	} {
		r := Classify(tc.cmd, testOpts())
		if len(r.Commands) != 1 || len(r.Commands[0].Patterns) < 3 {
			t.Errorf("%s: commands %+v, want one with a pattern", tc.cmd, r.Commands)
			continue
		}
		if got := r.Commands[0].Patterns[2]; got != tc.want {
			t.Errorf("%s: pattern %q, want %q", tc.cmd, got, tc.want)
		}
	}
}
