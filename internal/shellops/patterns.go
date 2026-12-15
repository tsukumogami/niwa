package shellops

import (
	"path"
	"strings"
)

// WordCouldBe reports whether word i of a command could be want when the
// shell runs it: it is want, or it is a glob pattern (Command.Patterns)
// that could expand to want. A command rule that names a program or a
// subcommand matches through this, so cu*l could be curl and
// GH_TOK?N could be GH_TOKEN.
func (cmd Command) WordCouldBe(i int, want string) bool {
	if i < 0 || i >= len(cmd.Argv) {
		return false
	}
	if cmd.Argv[i] == want {
		return true
	}
	if i < len(cmd.Patterns) && cmd.Patterns[i] != "" {
		return PatternCouldMatch(cmd.Patterns[i], want)
	}
	return false
}

// PatternCouldMatch reports whether a bash or zsh glob pattern could match
// name. Plain * ? and [...] patterns are matched exactly; a pattern using
// zsh's extended operators (groups, ^ negation, ~ exclusion, # repetition)
// or a POSIX character class is taken to match anything, since a wrong
// "no" would let a refused command through.
func PatternCouldMatch(pattern, name string) bool {
	if strings.ContainsAny(pattern, "()|^~#") || strings.Contains(pattern, "[:") {
		return true
	}
	ok, err := path.Match(pattern, name)
	if err != nil {
		return true
	}
	return ok
}
