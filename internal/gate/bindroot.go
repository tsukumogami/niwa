package gate

import (
	"path"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// RuleBindRoot is the rule of the built-in deny on niwa authority bind-root.
// Binding a session at an instance root gives it the machine config's roles,
// so only a person at a terminal may do it: every gated session is denied
// the command, whatever it holds.
const RuleBindRoot = "builtin:bind-root"

// reasonBindRoot is the deny's fixed reason.
const reasonBindRoot = "niwa authority bind-root is run by a person at a terminal, never by a session"

// bindRootWord is the subcommand word both checks look for.
const bindRootWord = "bind-root"

// BindRootDenied reports whether the call holds niwa authority bind-root by
// either check, so Decide denies it by RuleBindRoot without the policy or
// the binding.
func BindRootDenied(in Input) bool { return bindRootItem(in) != nil }

// bindRootItem returns the deny item for the call when the parsed check or
// the word check finds niwa authority bind-root in it, nil otherwise.
func bindRootItem(in Input) *item {
	for i := range in.Commands {
		if BindRootCommand(in.Commands[i]) {
			return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: reasonBindRoot}
		}
	}
	if BindRootWord(in.Text) || bindRootSpliced(in.Text) || bindRootUnreadText(in) {
		return &item{sev: sevDeny, rule: RuleBindRoot, why: reasonBindRoot}
	}
	for i := range in.Commands {
		for _, w := range in.Commands[i].Argv {
			if w != shellops.NonLiteral && BindRootWord(w) {
				return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: reasonBindRoot}
			}
		}
	}
	return nil
}

// BindRootCommand is the parsed check: a command whose words could run niwa
// authority bind-root. For a command whose program is niwa (by file name,
// case folded) it holds when, after niwa, a word is bind-root (case folded),
// or a word that is or could be authority is followed by a word that could
// be bind-root. A run-time word (an expansion, or the words xargs adds)
// could be either, and a glob word could be whatever it matches. Every
// other word before the path is skipped, since a flag or a flag's value
// can't be told from a subcommand word without knowing how niwa parses it,
// so niwa --instance x authority bind-root and niwa $X authority bind-root
// are both found.
//
// For any other command, whose words may become a niwa line at run time
// (built and piped to a shell, or run by a wrapper), it holds when a word
// that is authority, or a glob matching it, is followed by a run-time word
// that could be bind-root, so x authority bind-$X is found. A literal
// bind-root anywhere is the word check's to find.
func BindRootCommand(cmd shellops.Command) bool {
	if len(cmd.Argv) == 0 {
		return false
	}
	isNiwa := cmd.Argv[0] != shellops.NonLiteral && strings.EqualFold(path.Base(cmd.Argv[0]), "niwa")
	could := func(i int, word string) bool {
		w := cmd.Argv[i]
		if w != shellops.NonLiteral {
			return strings.EqualFold(w, word)
		}
		if i < len(cmd.Patterns) && cmd.Patterns[i] != "" {
			ok, err := path.Match(strings.ToLower(cmd.Patterns[i]), word)
			return err == nil && ok
		}
		return true
	}
	authority := false
	for i := 1; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		if isNiwa && w != shellops.NonLiteral && strings.EqualFold(w, bindRootWord) {
			return true
		}
		if authority && w == shellops.NonLiteral && could(i, bindRootWord) {
			return true
		}
		switch {
		case isNiwa && could(i, "authority"):
			authority = true
		case !isNiwa && w != shellops.NonLiteral && strings.EqualFold(w, "authority"):
			authority = true
		case !isNiwa && w == shellops.NonLiteral && i < len(cmd.Patterns) && cmd.Patterns[i] != "" && could(i, "authority"):
			authority = true
		}
	}
	return false
}

// bindRootSpliced is the line-as-written form of the run-time rule: after a
// word authority (case folded), a later word that is bind- or a longer
// start of bind-root, but not all of it, so bind-root can only be finished
// at run time (x authority bind-$X, or a format string such as
// printf 'niwa authority bind-%s' root | sh).
func bindRootSpliced(text string) bool {
	authority := false
	for _, w := range bindRootTokens(text) {
		lw := strings.ToLower(w)
		if authority && len(lw) >= len("bind-") && len(lw) < len(bindRootWord) && strings.HasPrefix(bindRootWord, lw) {
			return true
		}
		if lw == "authority" {
			authority = true
		}
	}
	return false
}

// bindRootUnreadText holds when the line as written has the word authority
// (case folded) and a shell runs text the classifier couldn't read, such as
// printf output with a format directive (printf 'niwa authority b%s'
// ind-root | sh). That text could finish bind-root however the line splits
// it, and no prefix check can see every split. A shell's text built at run
// time counts the same: a process substitution or a script file the line
// writes (sh <(printf ...), printf ... > f; sh f), and text eval runs, so
// they are denied here rather than falling to the unresolved rule, which
// only asks a session no dispatch started. A command word a substitution or
// a variable makes ($(printf ...), backticks, x=$(...); $x) counts too, when
// authority is a whole word of it (see authorityAsWord). The cost: a line
// that runs such text naming authority is denied too, and so is a line
// whose command word is a variable and that has authority as such a word. A
// split of the word authority itself isn't seen here; it falls to the
// unresolved rule, with the bind command's own placement check behind it.
func bindRootUnreadText(in Input) bool {
	authority := false
	for _, w := range bindRootTokens(in.Text) {
		if strings.EqualFold(w, "authority") {
			authority = true
			break
		}
	}
	if !authority {
		return false
	}
	for _, op := range in.Operations {
		if op.Resolved() {
			continue
		}
		// An operation that could only be a script run could be a named
		// script; it counts only when another command of the line names
		// authority, which could be what wrote the script file.
		if len(op.CouldBe) == 1 && op.CouldBe[0] == shellops.Script && !authorityElsewhere(in.Commands, op.Argv) {
			continue
		}
		switch op.Reason {
		case shellops.ReasonNonLiteralText, shellops.ReasonRunTime, shellops.ReasonEvalSink:
			return true
		case shellops.ReasonNonLiteralWord:
			if authorityAsWord(in.Commands, op.Argv) {
				return true
			}
		}
	}
	return false
}

// authorityElsewhere reports whether a command other than the one whose
// words are own has authority (case folded) among the tokens of its literal
// words.
func authorityElsewhere(cmds []shellops.Command, own []string) bool {
	for _, c := range cmds {
		if slices.Equal(c.Argv, own) {
			continue
		}
		for _, w := range c.Argv {
			if w == shellops.NonLiteral {
				continue
			}
			for _, t := range bindRootTokens(w) {
				if strings.EqualFold(t, "authority") {
					return true
				}
			}
		}
	}
	return false
}

// authorityAsWord is the reading for a command word a substitution or a
// variable makes: authority counts only as a whole shell word, never as a
// path component (go test ./internal/authority/...). It holds when that
// command's own words have authority before a literal word fixes the path
// (its first word, unless that word is a flag, or authority itself), or
// when another command's literal word holds authority among its
// space-separated parts, as printf 'niwa authority b%s' does for the
// $(printf ...) that makes the command word.
func authorityAsWord(cmds []shellops.Command, argv []string) bool {
	for i := 1; i < len(argv); i++ {
		w := argv[i]
		if strings.EqualFold(w, "authority") {
			return true
		}
		if i == 1 && w != shellops.NonLiteral && !strings.HasPrefix(w, "-") {
			break
		}
	}
	for _, c := range cmds {
		for _, w := range c.Argv {
			if w == shellops.NonLiteral {
				continue
			}
			for _, part := range strings.Fields(w) {
				if strings.EqualFold(part, "authority") {
					return true
				}
			}
		}
	}
	return false
}

// bindRootTokens splits text into words of letters, digits, '_' and '-'.
func bindRootTokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	})
}

// BindRootWord is the word check: bind-root as a whole word, case folded,
// anywhere in text, a word being a run of letters, digits, '_' and '-'. It
// reads the line as written, so a wrapper the classifier doesn't see
// through (script, timeout, setsid, stdbuf) or a line that names no niwa
// at all is still denied. The cost is stated: grep bind-root docs is denied
// too.
func BindRootWord(text string) bool {
	for _, w := range bindRootTokens(text) {
		if strings.EqualFold(w, bindRootWord) {
			return true
		}
	}
	return false
}
