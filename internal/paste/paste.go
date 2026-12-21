// Package paste writes the words of a command niwa prints for a person to
// paste into sh, bash or zsh, when those words come from records and
// directory names rather than from niwa's own text.
package paste

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Word is s as one word of a command a person may paste into sh, bash or
// zsh, and whether it can be one. The words come from session records and
// directory names, so a word is used only when it shows as it is: when
// neither cleaner a record value goes through on its way to a terminal
// (watch.CleanLine and removal.ScrubEvidence) would change it. A word that
// prints as something else, with an invisible character dropped, combining
// marks cut past the cap or a token redacted, could name another branch or
// path than the one niwa means. A plain word (plainWord) is used bare; any
// other goes in single quotes, which the three shells read literally; a
// single quote inside is written as a closing quote, a backslash-escaped
// quote and an opening quote. So shell syntax in a branch name (git allows
// ; $ | & ` and the rest) is only ever text, and a word starting with =, #
// or ~ is quoted too.
//
// Quoting doesn't stop the program reading a word that starts with a dash as
// an option. A word in an operand position with no -- before it goes through
// Operand instead.
func Word(s string) (string, bool) {
	if s == "" || !utf8.ValidString(s) || watch.CleanLine(s) != s || removal.ScrubEvidence(s, utf8.RuneCountInString(s)) != s {
		return "", false
	}
	if plainWord(s) {
		return s, true
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", true
}

// Operand is Word for a word the command reads as an operand with no --
// before it, such as the instance `niwa destroy` takes or the branch `git
// push` takes: a word starting with a dash can't be one, since the program
// would read it as an option.
func Operand(s string) (string, bool) {
	if strings.HasPrefix(s, "-") {
		return "", false
	}
	return Word(s)
}

// Command is format with each word in place of a %s, as Word writes it, or
// false when a word can't be pasted as it is. format is fixed text niwa
// writes; only the words come from records and directory names.
func Command(format string, words ...string) (string, bool) {
	args := make([]any, len(words))
	for i, w := range words {
		q, ok := Word(w)
		if !ok {
			return "", false
		}
		args[i] = q
	}
	return fmt.Sprintf(format, args...), true
}

// plainWord reports whether s can stand bare in sh, bash and zsh: letters,
// digits and ._/+@,:- only, and = anywhere but first, where zsh expands it.
func plainWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case strings.IndexByte("._/+@,:-", c) >= 0:
		case c == '=' && i > 0:
		default:
			return false
		}
	}
	return true
}
