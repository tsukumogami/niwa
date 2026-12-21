package watch

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxTitleBytes is the most bytes of a pull request's title a staged record
// keeps, after cleaning.
const MaxTitleBytes = 1024

// CleanTitle is the one cleaner a review's title goes through before niwa
// stores it or prints it. A title is text the pull request's author wrote, so
// it can hold anything a terminal or a reader would act on. CleanTitle:
//
//   - deletes every escape sequence whole: CSI (ESC [ or the 8-bit CSI) up to
//     its final byte, OSC, DCS, SOS, PM and APC strings up to their
//     terminator, and the two- and three-byte ESC forms. Of a control string
//     with no terminator, or an ESC with no final byte, only the introducer
//     or the ESC goes, so the text after it is still shown;
//   - removes every C0 and C1 control character, DEL included, so a tab or a
//     carriage return goes too, and the line and paragraph separators;
//   - removes every character Unicode says shows as nothing: every format
//     character but the number signs that show (the bidi marks, the
//     zero-width characters and the tag characters among them), every other
//     default-ignorable code point, assigned or not (the combining grapheme
//     joiner, the Hangul fillers and the Khmer inherent vowels among them),
//     and the variation selectors;
//   - keeps at most maxMarks (30) combining marks after each base character
//     and drops the rest, so a stack of them can't paint over the lines
//     around it. A rune the cleaner removes doesn't end the run;
//   - shows each byte that isn't valid UTF-8 as U+FFFD;
//   - cuts what is left to MaxTitleBytes on a UTF-8 boundary, with no marker.
//
// The rest of the text is kept as it was.
func CleanTitle(s string) string {
	return cleanText(s, MaxTitleBytes, false)
}

// CleanLine cleans text for one line of terminal output as CleanTitle does,
// with no limit on its length. It is for other untrusted values niwa prints,
// such as a name or path read from a record.
func CleanLine(s string) string {
	return cleanText(s, -1, false)
}

// CleanDraft is the cleaner a review's draft goes through before niwa prints
// it. A draft is written by a session that read pull-request author content,
// so it is as untrusted as a title. CleanDraft does what CleanTitle does with
// three differences: it keeps newline and tab, since a draft is many lines,
// it cuts nothing (the reader bounds how much it reads), and it keeps every
// combining mark. A carriage return is removed like any other control
// character.
func CleanDraft(s string) string {
	return cleanText(s, -1, true)
}

// cleanText is the one loop behind CleanTitle and CleanDraft. limit is the
// most bytes kept, or negative for no limit; keepLines keeps newline and tab
// and lifts the cap on combining marks, since only a draft keeps lines.
func cleanText(s string, limit int, keepLines bool) string {
	capMarks := !keepLines
	marks := 0 // combining marks kept since the last base character
	var b strings.Builder
	if limit >= 0 {
		b.Grow(min(len(s), limit))
	} else {
		b.Grow(len(s))
	}
	// A control string that starts after the last terminator has none, so
	// its introducer alone goes without a scan of the rest of the text. One
	// that starts before it scans only up to the terminator it then takes,
	// so the pass stays linear.
	lastTerm := lastTerminator(s)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			// A byte that isn't UTF-8 is shown as U+FFFD, so it doesn't
			// vanish without a mark.
			if limit >= 0 && b.Len()+len(replacement) > limit {
				return b.String()
			}
			b.WriteString(replacement)
			marks = 0
			i++
			continue
		case r == 0x1b:
			i += escapeLen(s[i:], i+2 <= lastTerm)
			continue
		case r == 0x9b:
			// The 8-bit CSI: its parameters and final byte go with it.
			i += size + csiBodyLen(s[i+size:])
			continue
		case r == 0x90 || r == 0x98 || r == 0x9d || r == 0x9e || r == 0x9f:
			// The 8-bit DCS, SOS, OSC, PM and APC: a string up to its
			// terminator, or the introducer alone when none follows.
			i += size
			if i <= lastTerm {
				i += max(stringBodyLen(s[i:]), 0)
			}
			continue
		case keepLines && (r == '\n' || r == '\t'):
		case dropRune(r):
			i += size
			continue
		}
		if unicode.Is(unicode.M, r) {
			if capMarks && marks >= maxMarks {
				i += size
				continue
			}
			marks++
		} else {
			marks = 0
		}
		if limit >= 0 && b.Len()+size > limit {
			break
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

// replacement is what a byte that isn't UTF-8 is shown as.
const replacement = "\ufffd"

// maxMarks is the most combining marks a title or a line keeps after one base
// character: the stream-safe limit of Unicode's normalization annex.
const maxMarks = 30

// dropRune reports whether r is a control character, a line or paragraph
// separator, or a character Unicode says shows as nothing. The last are
// taken from the standard's own tables rather than listed: every format
// character (the bidi marks, the zero-width characters, the tag characters
// among them) but the prepended concatenation marks, every other
// default-ignorable code point (the Hangul fillers, the Khmer inherent vowels,
// the combining grapheme joiner, and the unassigned ones reserved to show as
// nothing), and the variation selectors.
func dropRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		// The C0 and C1 controls and DEL.
		return true
	case r == 0x2028, r == 0x2029:
		// The line and paragraph separators.
		return true
	case unicode.Is(unicode.Prepended_Concatenation_Mark, r):
		// Format characters that show a mark spanning the digits after
		// them: the Arabic, Syriac and Kaithi number signs and the Arabic
		// pound and piastre marks.
		return false
	case unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
		return true
	}
	return false
}

// escapeLen is the length of the escape sequence at the start of s, which
// starts with ESC. An ESC at the end of the text is one byte. A control
// string with no terminator is its two-byte introducer alone, and an ESC
// whose intermediate bytes aren't followed by a final byte is the ESC alone,
// so the text after a broken sequence is still shown. mayEnd is false when no
// terminator starts after the introducer, which spares the scan.
func escapeLen(s string, mayEnd bool) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[':
		return 2 + csiBodyLen(s[2:])
	case ']', 'P', 'X', '^', '_':
		if !mayEnd {
			return 2
		}
		return 2 + max(stringBodyLen(s[2:]), 0)
	}
	// ESC, any intermediate bytes (0x20-0x2f), then one final byte.
	n := 1
	for n < len(s) && s[n] >= 0x20 && s[n] <= 0x2f {
		n++
	}
	if n < len(s) && s[n] >= 0x30 && s[n] <= 0x7e {
		return n + 1
	}
	return 1
}

// csiBodyLen is the length of a CSI's parameter and intermediate bytes and
// its final byte at the start of s. A sequence cut off by the end of the text
// takes the rest of it; one broken by a byte outside the CSI ranges ends
// before that byte.
func csiBodyLen(s string) int {
	for n := 0; n < len(s); n++ {
		c := s[n]
		switch {
		case c >= 0x30 && c <= 0x3f, c >= 0x20 && c <= 0x2f:
			continue
		case c >= 0x40 && c <= 0x7e:
			return n + 1
		default:
			return n
		}
	}
	return len(s)
}

// lastTerminator is where the last control-string terminator in s starts
// (BEL, ESC \ or the 8-bit ST), or -1 when s has none.
func lastTerminator(s string) int {
	return max(strings.LastIndexByte(s, 0x07), strings.LastIndex(s, "\x1b\\"), strings.LastIndex(s, "\u009c"))
}

// stringBodyLen is the length of a control string's body and its terminator
// at the start of s: BEL, ESC \ or the 8-bit ST. It is -1 for a string with
// no terminator, whose introducer alone is removed, as for a broken CSI.
func stringBodyLen(s string) int {
	for n := 0; n < len(s); n++ {
		switch {
		case s[n] == 0x07:
			return n + 1
		case s[n] == 0x1b && n+1 < len(s) && s[n+1] == '\\':
			return n + 2
		case strings.HasPrefix(s[n:], "\u009c"):
			return n + len("\u009c")
		}
	}
	return -1
}
