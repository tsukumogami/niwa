package watch

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanDraft(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{name: "the plan's case", in: "a\x1b[1mb\r\nc\td", want: "ab\nc\td"},
		{name: "lines and tabs kept", in: "one\n\ttwo\n\nthree\n", want: "one\n\ttwo\n\nthree\n"},
		{name: "other controls dropped", in: "a\x07\x08\x0b\x0c\x7f\u0085b", want: "ab"},
		{name: "escapes deleted whole", in: "x\x1b]0;evil\x07y\x1b]8;;https://x.example\x1b\\z\x1b]8;;\x1b\\", want: "xyz"},
		{name: "bidi and zero-width", in: "a\u202eb\u200bc", want: "abc"},
		{name: "invalid utf-8", in: "a\xffb", want: "ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanDraft(tc.in); got != tc.want {
				t.Errorf("CleanDraft(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	long := strings.Repeat("review line\n", 2*MaxTitleBytes)
	if got := CleanDraft(long); got != long {
		t.Errorf("CleanDraft cut a %d-byte draft to %d bytes; a draft has no length cut", len(long), len(got))
	}
	if got := CleanTitle("a\nb\tc"); got != "abc" {
		t.Errorf("CleanTitle(%q) = %q; a title keeps no newline or tab", "a\nb\tc", got)
	}
}

func TestCleanTitle(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{name: "plain", in: "Fix the cache", want: "Fix the cache"},
		{name: "colour, carriage return and tab", in: "\x1b[31mfix\r\tit", want: "fixit"},
		{name: "csi with private parameters", in: "a\x1b[?25lb", want: "ab"},
		{name: "osc title set with bel", in: "a\x1b]0;evil\x07b", want: "ab"},
		{name: "osc hyperlink with st", in: "a\x1b]8;;https://x.example\x1b\\link\x1b]8;;\x1b\\b", want: "alinkb"},
		{name: "dcs string", in: "a\x1bPq#0;2;0;0;0\x1b\\b", want: "ab"},
		{name: "two-byte escape", in: "a\x1bcb", want: "ab"},
		{name: "escape with intermediate", in: "a\x1b(Bb", want: "ab"},
		{name: "escape at the end", in: "ab\x1b", want: "ab"},
		{name: "cut-off csi", in: "ab\x1b[31", want: "ab"},
		{name: "8-bit csi", in: "a\u009b31mb", want: "ab"},
		{name: "8-bit osc", in: "a\u009d0;evil\u009cb", want: "ab"},
		{name: "c1 control", in: "a\u0085b", want: "ab"},
		{name: "del and nul", in: "a\x7f\x00b", want: "ab"},
		{name: "bidi marks", in: "a\u202eb\u2066c\u200fd\u061ce", want: "abcde"},
		{name: "zero-width", in: "a\u200bb\u200dc\ufeffd\u2060e", want: "abcde"},
		{name: "invalid utf-8", in: "a\xffb\xc3", want: "ab"},
		{name: "everything together", in: "\x1b[1mRe\u202efactor\u200b the\u0085 \x1b]0;x\x07cache", want: "Refactor the cache"},
		{name: "non-ascii kept", in: "Ação: corrigir 日本", want: "Ação: corrigir 日本"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanTitle(tc.in); got != tc.want {
				t.Errorf("CleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestCleanTitleCutsOnARuneBoundary: a 2048-byte title of three-byte
// characters is cut to at most MaxTitleBytes of valid UTF-8, with no marker.
func TestCleanTitleCutsOnARuneBoundary(t *testing.T) {
	in := strings.Repeat("日", 2048/3) + "ab"
	if len(in) != 2048 {
		t.Fatalf("test title is %d bytes, want 2048", len(in))
	}
	got := CleanTitle(in)
	if len(got) > MaxTitleBytes {
		t.Errorf("cleaned title is %d bytes, want at most %d", len(got), MaxTitleBytes)
	}
	if !utf8.ValidString(got) {
		t.Errorf("cleaned title isn't valid UTF-8")
	}
	if want := strings.Repeat("日", MaxTitleBytes/3); got != want {
		t.Errorf("cleaned title is %d bytes, want the first %d characters (%d bytes)", len(got), MaxTitleBytes/3, len(want))
	}
}

// TestCleanTitleCutCountsCleanedBytes: the cut applies to what is left after
// cleaning, so removed sequences don't use up the budget.
func TestCleanTitleCutCountsCleanedBytes(t *testing.T) {
	in := strings.Repeat("\x1b[31m", 500) + strings.Repeat("a", MaxTitleBytes)
	if got := CleanTitle(in); got != strings.Repeat("a", MaxTitleBytes) {
		t.Errorf("cleaned title is %d bytes, want %d a's", len(got), MaxTitleBytes)
	}
}
