package watch

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/scrub"
)

// ShowChars is value with every character that shows as nothing (a control,
// format or separator character, the zero-width joiners included, or any
// other scrub.Invisible names) written as its code point in angle brackets,
// as in "a<U+202E>b", and every byte that isn't UTF-8 as "<0xff>". A line
// that prints a path uses it, so a character no one can see can be found and
// none reaches the terminal raw.
func ShowChars(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "<0x%02x>", value[i])
		case scrub.Invisible(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			fmt.Fprintf(&b, "<%U>", r)
		default:
			b.WriteString(value[i : i+size])
		}
		i += size
	}
	return b.String()
}

// ShowPath is ShowChars for a path in a message, which also shows by code
// point the spaces SanitizeErrorLine would change: any but U+0020, a second
// one in a row, and one at either end. So the sanitizer leaves what ShowPath
// returns as it is.
func ShowPath(path string) string {
	var b strings.Builder
	shown := ShowChars(path)
	prevSpace := true
	for i, r := range shown {
		if unicode.IsSpace(r) && (r != ' ' || prevSpace || i == len(shown)-1) {
			fmt.Fprintf(&b, "<%U>", r)
			prevSpace = false
			continue
		}
		b.WriteRune(r)
		prevSpace = r == ' '
	}
	return b.String()
}

// ShellWord is s as one word of a sh, bash or zsh command: bare when every
// character is plain (plainWord), else in single quotes, which the three
// shells read literally. It doesn't judge whether s shows as it is in a
// terminal; paste.Word and pathCommand do.
func ShellWord(s string) string {
	if plainWord(s) {
		return s
	}
	return shellQuote(s)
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
	return s != ""
}

// pathCommand is how a refusal ends that names the command clearing it: the
// command and path, to paste, or, when path doesn't show as it is in a
// terminal, path by ShowPath and a note that no command is printed. A pasted
// command would otherwise miss the path, or name another one. path is
// absolute, so no command reads it as an option.
func pathCommand(command, path string) string {
	if ShowPath(path) == path && CleanLine(path) == path {
		return fmt.Sprintf("run `%s %s`", command, ShellWord(path))
	}
	return fmt.Sprintf("no command is printed, because the path %s doesn't show as it is in a terminal", ShowPath(path))
}
