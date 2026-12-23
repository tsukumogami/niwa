package scrub

import (
	"strings"
	"testing"
)

// Invisible is the one table of what shows as nothing that niwa's cleaners
// share (#1603): the controls, the line and paragraph separators, the format
// characters but the number signs that show, every other default-ignorable
// code point and the variation selectors.
func TestInvisible(t *testing.T) {
	for _, r := range []rune{
		0x00, 0x1b, '\n', 0x7f, 0x85, 0x9b, 0x2028, 0x2029,
		0x200b, 0x200d, 0x202e, 0x2066, 0x061c, 0x180e, 0x2060, 0xfeff, 0xe0041, // format characters
		0x3164, 0x115f, 0x1160, 0xffa0, 0x17b4, 0x034f, // other default-ignorables: Hangul fillers, Khmer vowel, the grapheme joiner
		0xfe0f, 0xfe00, 0xe0100, // variation selectors
	} {
		if !Invisible(r) {
			t.Errorf("Invisible(%U) = false, want true", r)
		}
	}
	for _, r := range []rune{'a', ' ', 'é', 0x0301, 0x0600, 0x0601, 0x110bd, 0x3000, 0xfffd, 0x1f600} {
		if Invisible(r) {
			t.Errorf("Invisible(%U) = true, want false: it shows", r)
		}
	}
}

// CapMarks keeps the stream-safe limit of marks after each base, counting
// afresh at every base, a newline included.
func TestCapMarks(t *testing.T) {
	m := func(n int) string { return strings.Repeat("\u0301", n) }
	for _, c := range []struct{ in, want string }{
		{"a" + m(30) + "b", "a" + m(30) + "b"},
		{"a" + m(31) + "b", "a" + m(30) + "b"},
		{"a" + m(200) + "\nb" + m(200), "a" + m(30) + "\nb" + m(30)},
		{m(40), m(30)},
		{"a" + strings.Repeat("\u0301\u0489\u0903", 15), "a" + strings.Repeat("\u0301\u0489\u0903", 10)},
		{"plain text", "plain text"},
	} {
		if got := CapMarks(c.in); got != c.want {
			t.Errorf("CapMarks kept %d marks of %d, want %d", strings.Count(got, "\u0301"), strings.Count(c.in, "\u0301"), strings.Count(c.want, "\u0301"))
		}
	}
}
