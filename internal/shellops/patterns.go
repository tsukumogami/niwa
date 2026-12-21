package shellops

import (
	"path"
	"strings"
	"unicode"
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
// name. Plain * ? and [...] patterns are matched exactly, [!x] negated as
// [^x] is and an escaped character (a quoted one in the word) as itself; a
// pattern using zsh's extended operators (groups, ^ negation, ~ exclusion, #
// repetition) or a POSIX character class is taken to match anything, since
// a wrong "no" would let a refused command through.
func PatternCouldMatch(pattern, name string) bool {
	if unescapedAny(pattern, "()|^~#") || strings.Contains(pattern, "[:") {
		return true
	}
	ok, err := path.Match(GoPattern(pattern), name)
	if err != nil {
		return true
	}
	return ok
}

// unescapedAny reports whether p holds one of chars outside a backslash
// escape.
func unescapedAny(p, chars string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' {
			i++
			continue
		}
		if strings.IndexByte(chars, p[i]) >= 0 {
			return true
		}
	}
	return false
}

// GoPattern rewrites one component of a shell glob into the syntax
// path.Match and filepath.Match read. A bracket expression opened with ! is
// negated as one opened with ^ is. A bracket holding a POSIX class
// ([:alpha:]), an equivalence class ([=a=]) or a collating symbol ([.a.])
// becomes ?, any one character: a caller that folds case can't spell a
// class as ranges, and ? only widens the set. A backslash escape (a quoted
// character in the word) is kept, so [\!x] stays the set {!, x}. A [ with
// no closing ] is left alone; the match then fails, which callers read as a
// match.
func GoPattern(c string) string {
	if !strings.Contains(c, "[") {
		return c
	}
	var b strings.Builder
	for i := 0; i < len(c); i++ {
		switch c[i] {
		case '\\':
			b.WriteByte(c[i])
			if i+1 < len(c) {
				i++
				b.WriteByte(c[i])
			}
			continue
		case '[':
		default:
			b.WriteByte(c[i])
			continue
		}
		end, class := bracketEnd(c, i)
		switch {
		case end < 0:
			b.WriteString(c[i:])
			return b.String()
		case class:
			b.WriteByte('?')
		case (c[i+1] == '!' || c[i+1] == '^') && negatedFolds(c[i+2:end]):
			b.WriteByte('?')
		case c[i+1] == '!':
			b.WriteString("[^")
			b.WriteString(c[i+2 : end+1])
		default:
			b.WriteString(c[i : end+1])
		}
		i = end
	}
	return b.String()
}

// negatedFolds reports whether the members of a negated bracket expression
// (body, between the ! or ^ and the closing ]) hold a letter with another
// case or a range. Bash matches a negated bracket against the name's own
// case, so [!S] matches an s, but callers fold case before matching, and
// [^S] would then exclude it. A range may span such letters (an escaped - is
// counted as one too). The caller reads the bracket as any one character,
// which only widens the set.
func negatedFolds(body string) bool {
	for i, r := range body {
		if r == '-' && i > 0 && i < len(body)-1 {
			return true
		}
		if unicode.SimpleFold(r) != r {
			return true
		}
	}
	return false
}

// bracketEnd returns the index of the ] closing the bracket expression
// opened at c[open], or -1, and whether it holds a [:x:], [=x=] or [.x.]
// form. A ] right after the opening [, or after its ! or ^, is a member, as
// the shell reads it, and so is a [ starting a [: [= or [. form that never
// closes.
func bracketEnd(c string, open int) (int, bool) {
	i := open + 1
	if i < len(c) && (c[i] == '!' || c[i] == '^') {
		i++
	}
	if i < len(c) && c[i] == ']' {
		i++
	}
	class := false
	for ; i < len(c); i++ {
		switch {
		case c[i] == '\\':
			i++
		case c[i] == '[' && i+1 < len(c) && strings.IndexByte(":=.", c[i+1]) >= 0:
			// With no closing :] =] or .] the [ is an ordinary member.
			if j := strings.Index(c[i+2:], string(c[i+1])+"]"); j >= 0 {
				class = true
				i += 2 + j + 1
			}
		case c[i] == ']':
			return i, class
		}
	}
	return -1, false
}
