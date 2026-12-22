package watch

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/scrub"
	"github.com/tsukumogami/niwa/internal/shellword"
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

// ShowPathIn is err with path, wherever err's message holds it, shown by
// ShowPath. A file error repeats the path it failed on, so a message that
// wraps one can't show the path by formatting it alone. The result unwraps to
// err; it is err itself when the path shows as it is.
func ShowPathIn(err error, path string) error {
	if err == nil || ShowPath(path) == path {
		return err
	}
	return &shownPathError{msg: strings.ReplaceAll(err.Error(), path, ShowPath(path)), err: err}
}

type shownPathError struct {
	msg string
	err error
}

func (e *shownPathError) Error() string { return e.msg }
func (e *shownPathError) Unwrap() error { return e.err }

// ShowsAsIs reports whether path shows in a terminal as it is, so a command
// printed with it names it when pasted.
func ShowsAsIs(path string) bool {
	return ShowPath(path) == path && CleanLine(path) == path
}

// PathCommand is how a refusal ends that names the command clearing it: the
// command and path, to paste, or, when path doesn't show as it is in a
// terminal, path by ShowPath and a note that no command is printed. A pasted
// command would otherwise miss the path, or name another one. path is
// absolute, so no command reads it as an option.
func PathCommand(command, path string) string {
	if ShowsAsIs(path) {
		return fmt.Sprintf("run `%s %s`", command, shellword.Quote(path))
	}
	return fmt.Sprintf("no command is printed, because the path %s doesn't show as it is in a terminal", ShowPath(path))
}
