package shellword

import "strings"

// tokenBytes is the set of bytes a token may be built from and still be
// handed to a POSIX shell unquoted. It is an allowlist rather than a denylist
// on purpose: a denylist that misses one byte prints that byte unquoted, and
// the whole point of quoting here is that the grant's value carries braces,
// double quotes and equals signs.
//
// `~` and `!` are deliberately absent. A leading tilde is expanded by the
// shell, and `!` is history expansion in an interactive one -- neither is
// dangerous, both would silently hand the binary something other than what was
// printed.
//
// The quoters in internal/watch and internal/workspace quote unconditionally,
// because both embed a value inside a larger command string where bare is
// never safe. This one renders a command a person reads, and quoting the binary
// name and the session id would make the common case worse for no gain. Quote,
// beside it, also leaves a plain word bare, but its set of plain characters is
// smaller: it quotes % and a leading =, which Token prints bare.
const tokenBytes = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"

// Token renders one argv element for a command a person will paste into a
// POSIX shell. A token made only of shell-safe bytes passes through bare, so
// the common case stays readable; anything else is single-quoted, which stops
// word splitting, every expansion, and command separators alike.
//
// The empty string is quoted rather than passed through: bare, it would vanish
// from the command line instead of arriving as an empty argument.
//
// Quote is stricter: it also quotes a word with a % in it or a leading =,
// which zsh expands. The two aren't interchangeable, since a command that
// changed from one to the other would print something else.
func Token(s string) string {
	if s != "" && strings.Trim(s, tokenBytes) == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
