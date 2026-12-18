package gate

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// RuleRolePrefix starts the rule of a command a held role's entry let past
// an ask command rule: role:<name>.
const RuleRolePrefix = "role:"

// RoleMatch returns the first role entry the command is exactly, and
// whether there is one. It shares none of MatchCommand's comparison rules,
// since a role entry allows where a command rule restricts: every
// ambiguity gives no match.
//
// The command matches an entry only when its command word is bare (no
// "/"), it has the entry's word count, and every word equals the entry's
// byte for byte (no case folding). It never matches a command with a prefix
// assignment (X=1 claude ...), one found through an indirection (sh -c
// text, an alias, an exec slot: shellops.Command.Via), one holding a word
// known only at run time (an expansion, a glob, the words xargs adds), one
// that isn't the line's first command with nothing run before it
// (shellops.Command.First: anything earlier could rebind what a bare name
// runs, so nothing earlier is trusted), or one that is the wrapped tail of
// another command on the line (env claude ..., nice claude ...,
// command claude ...), since the wrapper decides what runs and with what
// environment.
func RoleMatch(cmd shellops.Command, line []shellops.Command, entries []authority.RoleCommand) (authority.RoleCommand, bool) {
	if len(entries) == 0 || !roleMatchable(cmd, line) {
		return authority.RoleCommand{}, false
	}
	for _, e := range entries {
		if wordsEqual(cmd.Argv, e.Words) {
			return e, true
		}
	}
	return authority.RoleCommand{}, false
}

// roleMatchable reports whether a command may be matched against role
// entries at all.
func roleMatchable(cmd shellops.Command, line []shellops.Command) bool {
	if len(cmd.Argv) == 0 || len(cmd.Assigns) > 0 || cmd.Via != "" || !cmd.First {
		return false
	}
	if strings.Contains(cmd.Argv[0], "/") {
		return false
	}
	for i, w := range cmd.Argv {
		if w == shellops.NonLiteral || strings.Contains(w, shellops.NonLiteral) {
			return false
		}
		if i < len(cmd.Patterns) && cmd.Patterns[i] != "" {
			return false
		}
	}
	return !wrappedOnLine(cmd, line)
}

// wrappedOnLine reports whether another command on the line ends with the
// command's words after words of its own: the classifier records both a
// wrapper (env claude plugin list) and the command it strips from it
// (claude plugin list), and only the second would otherwise match. A plain
// command that happens to be the tail of an unrelated longer one is refused
// too, which only costs an ask.
func wrappedOnLine(cmd shellops.Command, line []shellops.Command) bool {
	n := len(cmd.Argv)
	for _, c := range line {
		if len(c.Argv) <= n {
			continue
		}
		if wordsEqual(c.Argv[len(c.Argv)-n:], cmd.Argv) {
			return true
		}
	}
	return false
}

func wordsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// roleReason is the reason a command a role entry let through carries.
func roleReason(e authority.RoleCommand) string {
	return "role " + e.Role + " entry " + e.Text() + " (" + e.Source + ")"
}
