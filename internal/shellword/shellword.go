// Package shellword quotes one word of a sh, bash or zsh command. It imports
// nothing of niwa's, so both paste and watch, which paste imports, can use it.
package shellword

import "strings"

// Quote is s as one word of a sh, bash or zsh command: bare when every
// character is plain (plain), else in single quotes, which the three shells
// read literally, with a single quote inside written as a closing quote, a
// backslash-escaped quote and an opening quote. It doesn't judge whether s
// shows as it is in a terminal; a caller printing a command for a person to
// paste checks that first, as paste.Word does.
func Quote(s string) string {
	if plain(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// plain reports whether s can stand bare in sh, bash and zsh: letters,
// digits and ._/+@,:- only, and = anywhere but first, where zsh expands it.
// The empty string can't.
func plain(s string) bool {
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
