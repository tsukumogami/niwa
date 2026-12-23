package watch

import (
	"strings"
	"testing"
	"time"
	"unicode"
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
		{name: "invalid utf-8", in: "a\xffb", want: "a\ufffdb"},
		{name: "unterminated osc keeps the lines after it", in: "a\x1b]x\nb", want: "ax\nb"},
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
		{name: "invalid utf-8", in: "a\xffb\xc3", want: "a\ufffdb\ufffd"},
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
	// A bad byte becomes U+FFFD, three bytes, which counts against the cut:
	// the first fits, the second doesn't.
	in = strings.Repeat("a", MaxTitleBytes-4) + "\xff\xff"
	if got, want := CleanTitle(in), strings.Repeat("a", MaxTitleBytes-4)+"\ufffd"; got != want {
		t.Errorf("cleaned title is %d bytes ending %q, want %d ending %q", len(got), got[max(0, len(got)-6):], len(want), want[len(want)-6:])
	}
}

// A control string with no terminator loses only its introducer, so a run of
// introducers mustn't make the cleaner look for a terminator once per
// introducer. A review draft can be 1 MiB.
func TestCleanUnterminatedStringsLinear(t *testing.T) {
	for _, intro := range []string{"\x1b]", "\u009d", "\x1bP"} {
		in := strings.Repeat(intro, (1<<20)/len(intro))
		done := make(chan string, 1)
		start := time.Now()
		go func() { done <- CleanDraft(in) }()
		select {
		case got := <-done:
			if strings.ContainsAny(got, "\x1b\u009d") {
				t.Errorf("%q x %d: an introducer is left in the cleaned text", intro, len(in)/len(intro))
			}
			t.Logf("%q x %d: %v", intro, len(in)/len(intro), time.Since(start))
		case <-time.After(time.Second):
			t.Errorf("%q x %d: cleaning took over a second", intro, len(in)/len(intro))
		}
	}
}

// A control string with no terminator (OSC, DCS, SOS, PM or APC, in its ESC
// or 8-bit form) loses only its introducer, so the text after it, a remedy
// line among it, is still shown, as it is after a broken CSI. An ESC whose
// intermediate bytes aren't followed by a final byte loses only the ESC.
// Terminated sequences, and an ESC with its final byte, still go whole.
func TestCleanLineKeepsTextAfterABrokenSequence(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a\x1b]0;evil", "a0;evil"},
		{"branch x\x1b] was not deleted; git branch -D -- x", "branch x was not deleted; git branch -D -- x"},
		{"a\x1bPqb", "aqb"},
		{"a\x1bXb", "ab"},
		{"a\x1b^b", "ab"},
		{"a\x1b_b", "ab"},
		{"a\u009d0;x", "a0;x"},
		{"a\u0090q", "aq"},
		{"a\u0098b", "ab"},
		{"a\u009eb", "ab"},
		{"a\u009fb", "ab"},
		{"a\x1b(\x01b", "a(b"},
		{"ab\x1b(", "ab("},
		{"a\x1b( Bc", "ac"},
		{"a\x1bcb", "ab"},
		{"a\x1b]0;t\x07b", "ab"},
		{"a\x1b]8;;https://x.example\x1b\\link\x1b]8;;\x1b\\b", "alinkb"},
		{"a\u009d0;t\u009cb", "ab"},
		{"a\x1bPq\x1b\\b", "ab"},
		{"a\x1b]x\x1b]0;t\x07b", "ab"},
		{"ab\x1b[31", "ab"},
		{"a\xffb", "a\ufffdb"},
	} {
		if got := CleanLine(tc.in); got != tc.want {
			t.Errorf("CleanLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The invisible math operators, the soft hyphen and the combining grapheme
// joiner are dropped with the zero-width characters.
func TestCleanDropsMoreInvisibleRunes(t *testing.T) {
	in := "a\u2061b\u2062c\u2063d\u2064e\u00adf\u034fg"
	for name, clean := range map[string]func(string) string{"CleanTitle": CleanTitle, "CleanLine": CleanLine, "CleanDraft": CleanDraft} {
		if got := clean(in); got != "abcdefg" {
			t.Errorf("%s(%q) = %q, want %q", name, in, got, "abcdefg")
		}
	}
}

// Every format character is dropped but the number signs, which show, and
// so are the invisible characters that aren't format characters: the Hangul
// fillers, the Khmer inherent vowels, the variation selectors and U+2065.
func TestCleanDropsInvisibleRanges(t *testing.T) {
	drop := []struct {
		name   string
		lo, hi rune
	}{
		{"bidi embeddings and overrides", 0x202a, 0x202e},
		{"bidi isolates", 0x2066, 0x2069},
		{"zero-width characters and marks", 0x200b, 0x200f},
		{"unassigned default ignorable", 0x2065, 0x2065},
		{"deprecated format characters", 0x206a, 0x206f},
		{"interlinear annotation", 0xfff9, 0xfffb},
		{"language tag", 0xe0001, 0xe0001},
		{"tag characters", 0xe0020, 0xe007f},
		{"Egyptian hieroglyph format controls", 0x13430, 0x1343f},
		{"shorthand format controls", 0x1bca0, 0x1bca3},
		{"musical format controls", 0x1d173, 0x1d17a},
		{"Hangul choseong filler", 0x115f, 0x115f},
		{"Hangul jungseong filler", 0x1160, 0x1160},
		{"Hangul filler", 0x3164, 0x3164},
		{"halfwidth Hangul filler", 0xffa0, 0xffa0},
		{"Khmer inherent vowels", 0x17b4, 0x17b5},
		{"Mongolian free variation selectors", 0x180b, 0x180d},
		{"Mongolian free variation selector four", 0x180f, 0x180f},
		{"variation selectors", 0xfe00, 0xfe0f},
		{"variation selectors supplement", 0xe0100, 0xe01ef},
		{"unassigned default ignorables before the specials", 0xfff0, 0xfff8},
		{"unassigned default ignorable before the language tag", 0xe0000, 0xe0000},
		{"unassigned default ignorables between the language tag and the tags", 0xe0002, 0xe001f},
		{"unassigned default ignorables after the tags", 0xe0080, 0xe00ff},
		{"unassigned default ignorables after the variation selectors", 0xe01f0, 0xe0fff},
	}
	cleaners := map[string]func(string) string{"CleanTitle": CleanTitle, "CleanLine": CleanLine, "CleanDraft": CleanDraft}
	for _, d := range drop {
		for r := d.lo; r <= d.hi; r++ {
			in := "a" + string(r) + "b"
			for name, clean := range cleaners {
				if got := clean(in); got != "ab" {
					t.Errorf("%s: %s(%q) = %q, want %q", d.name, name, in, got, "ab")
				}
			}
		}
	}
	// The number signs are format characters that show a mark over the
	// digits after them, so they stay.
	for _, r := range []rune{0x0600, 0x0601, 0x0602, 0x0603, 0x0604, 0x0605, 0x06dd, 0x070f, 0x0890, 0x0891, 0x08e2, 0x110bd, 0x110cd} {
		in := "a" + string(r) + "1"
		for name, clean := range cleaners {
			if got := clean(in); got != in {
				t.Errorf("number sign U+%04X: %s(%q) = %q, want it kept", r, name, in, got)
			}
		}
	}
}

// The cleaner follows the standard's own tables: every code point in
// Other_Default_Ignorable_Code_Point and Variation_Selector is dropped, and so
// is every format character but the prepended concatenation marks, which are
// kept. A table Go's unicode package grows in a later Unicode version is
// covered with no change here.
func TestCleanFollowsTheDefaultIgnorableTables(t *testing.T) {
	cleaners := map[string]func(string) string{"CleanTitle": CleanTitle, "CleanLine": CleanLine, "CleanDraft": CleanDraft}
	each := func(tab *unicode.RangeTable, f func(rune)) {
		for _, r16 := range tab.R16 {
			for r := rune(r16.Lo); r <= rune(r16.Hi); r += rune(r16.Stride) {
				f(r)
			}
		}
		for _, r32 := range tab.R32 {
			for r := rune(r32.Lo); r <= rune(r32.Hi); r += rune(r32.Stride) {
				f(r)
			}
		}
	}
	dropped := func(table string) func(rune) {
		return func(r rune) {
			if unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
				return
			}
			in := "a" + string(r) + "b"
			for name, clean := range cleaners {
				if got := clean(in); got != "ab" {
					t.Errorf("%s U+%04X: %s(%q) = %q, want %q", table, r, name, in, got, "ab")
				}
			}
		}
	}
	each(unicode.Other_Default_Ignorable_Code_Point, dropped("Other_Default_Ignorable_Code_Point"))
	each(unicode.Variation_Selector, dropped("Variation_Selector"))
	each(unicode.Cf, dropped("Cf"))
	each(unicode.Prepended_Concatenation_Mark, func(r rune) {
		in := "a" + string(r) + "1"
		for name, clean := range cleaners {
			if got := clean(in); got != in {
				t.Errorf("prepended concatenation mark U+%04X: %s(%q) = %q, want it kept", r, name, in, got)
			}
		}
	})
}

// A title, a line and a draft keep at most scrub.MaxMarks combining marks
// after each base character, the stream-safe limit, which bounds how tall a
// stack can grow. A draft counts afresh on each line (#1603).
func TestCleanCapsStackedCombiningMarks(t *testing.T) {
	acute := "\u0301"
	marks := func(n int) string { return strings.Repeat(acute, n) }
	for _, tc := range []struct {
		name, in, want string
	}{
		{name: "thirty kept", in: "a" + marks(30) + "b", want: "a" + marks(30) + "b"},
		{name: "past thirty dropped", in: "a" + marks(45) + "b", want: "a" + marks(30) + "b"},
		{name: "each base counts afresh", in: "a" + marks(40) + "b" + marks(40), want: "a" + marks(30) + "b" + marks(30)},
		{name: "marks with no base", in: marks(40) + "b", want: marks(30) + "b"},
		{name: "mixed kinds of mark", in: "a" + strings.Repeat("\u0301\u0489\u0903", 15) + "b", want: "a" + strings.Repeat("\u0301\u0489\u0903", 10) + "b"},
		{name: "a dropped rune doesn't start a new count", in: "a" + marks(20) + "\u200d" + marks(20) + "b", want: "a" + marks(30) + "b"},
		{name: "an escape doesn't start a new count", in: "a" + marks(20) + "\x1b[1m" + marks(20) + "b", want: "a" + marks(30) + "b"},
		{name: "a dropped newline doesn't start a new count", in: "a" + marks(20) + "\n" + marks(20) + "b", want: "a" + marks(30) + "b"},
		{name: "an invalid byte is a base", in: "a" + marks(30) + "\xff" + marks(30), want: "a" + marks(30) + "\ufffd" + marks(30)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, clean := range map[string]func(string) string{"CleanTitle": CleanTitle, "CleanLine": CleanLine} {
				if got := clean(tc.in); got != tc.want {
					t.Errorf("%s kept %d marks of %d, want %d\n got %q\nwant %q", name, strings.Count(got, acute), strings.Count(tc.in, acute), strings.Count(tc.want, acute), got, tc.want)
				}
			}
		})
	}
	zalgo := "a" + marks(200) + "\nb" + marks(200)
	if got, want := CleanDraft(zalgo), "a"+marks(30)+"\nb"+marks(30); got != want {
		t.Errorf("CleanDraft kept %d of %d marks, want 30 on each line", strings.Count(got, acute), strings.Count(zalgo, acute))
	}
}
