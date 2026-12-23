package gate

import (
	"strings"
	"testing"
)

// A log field shows each character that shows as nothing as '?', by the
// table the other cleaners use (scrub.Invisible), so a Hangul filler or a
// variation selector can't hide in a logged command or reason. It keeps at
// most scrub.MaxMarks combining marks after a base (#1603).
func TestLogFieldShowsInvisibleCharactersAndCapsMarks(t *testing.T) {
	m := func(n int) string { return strings.Repeat("\u0301", n) }
	for _, c := range []struct{ in, want string }{
		{"rm a\u3164b", "rm a?b"},
		{"x\u115fy\uffa0z", "x?y?z"},
		{"cd e\ufe0f", "cd e?"},
		{"a\u034fb\u17b4c", "a?b?c"},
		{"a\x1b[2Kb\u202ec", "a?[2Kb?c"},
		{"caf\u00e9 \u0600", "caf\u00e9 \u0600"},
		{"e" + m(31), "e" + m(30)},
		{"e" + m(30), "e" + m(30)},
	} {
		if got := logField(c.in); got != c.want {
			t.Errorf("logField(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
