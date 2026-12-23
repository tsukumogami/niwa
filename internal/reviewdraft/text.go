package reviewdraft

import (
	"fmt"
	"unicode"
	"unicode/utf8"
)

// The caps on what a review carries. GitHub refuses a review body or a
// comment longer than 65536 characters, so a longer one could never be
// posted; the comment count and the path length bound what one preview has
// to show.
const (
	MaxTextChars = 65536
	MaxComments  = 100
	MaxPathBytes = 4096
)

// allowedCategories are the Unicode categories review text is drawn from:
// letters, marks, numbers, punctuation, symbols and the space separators.
var allowedCategories = []*unicode.RangeTable{
	unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Zs,
}

// allowedRune reports whether r may appear in review text. lines allows
// newline and tab, which a body and a comment hold and a path doesn't.
// Everything outside the categories is refused: control characters (a
// carriage return among them), the format characters (bidirectional
// overrides and isolates, zero-width characters, tag characters), the line
// and paragraph separators, private-use and unassigned code points. The
// variation selectors are marks, so they are refused by name.
func allowedRune(r rune, lines bool) bool {
	if r == '\n' || r == '\t' {
		return lines
	}
	if unicode.Is(unicode.Variation_Selector, r) {
		return false
	}
	return unicode.IsOneOf(allowedCategories, r)
}

// checkText refuses text holding a character outside the allowlist, naming
// field, the line and column it sits at (both from 1, the column in
// characters) and the code point. It refuses text longer than MaxTextChars
// characters too. lines is allowedRune's.
func checkText(field, s string, lines bool) error {
	if n := utf8.RuneCountInString(s); n > MaxTextChars {
		return invalid(field, "it is %d characters long, more than the %d a review takes", n, MaxTextChars)
	}
	line, col := 1, 0
	for i, r := range s {
		col++
		if r == utf8.RuneError {
			if _, size := utf8.DecodeRuneInString(s[i:]); size <= 1 {
				return invalid(field, "it isn't valid UTF-8 at line %d, column %d", line, col)
			}
		}
		if !allowedRune(r, lines) {
			return invalid(field, "character %s at line %d, column %d isn't allowed in review text", codePoint(r), line, col)
		}
		if r == '\n' {
			line, col = line+1, 0
		}
	}
	return nil
}

func codePoint(r rune) string { return fmt.Sprintf("U+%04X", r) }
