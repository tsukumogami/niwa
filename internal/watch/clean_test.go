package watch

import (
	"strings"
	"testing"
	"time"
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
