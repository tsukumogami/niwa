package gate

import (
	"path"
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

// bindRootItem returns the deny item for the call when the parsed check or
// the word check finds niwa authority bind-root in it, nil otherwise.
func bindRootItem(in Input) *item {
	for i := range in.Commands {
		if BindRootCommand(in.Commands[i]) {
			return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: reasonBindRoot}
		}
	}
	if BindRootWord(in.Text) {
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

// BindRootCommand is the parsed check: a command whose program is niwa (by
// file name, case folded) and whose words could run niwa authority
// bind-root. It holds when, after niwa, a word is bind-root (case folded),
// or a word that is or could be authority is followed by a word that could
// be bind-root. A run-time word (an expansion, or the words xargs adds)
// could be either, and a glob word could be whatever it matches. Every
// other word before the path is skipped, since a flag or a flag's value
// can't be told from a subcommand word without knowing how niwa parses it,
// so niwa --instance x authority bind-root and niwa $X authority bind-root
// are both found.
func BindRootCommand(cmd shellops.Command) bool {
	if len(cmd.Argv) == 0 || cmd.Argv[0] == shellops.NonLiteral || !strings.EqualFold(path.Base(cmd.Argv[0]), "niwa") {
		return false
	}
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
		if w != shellops.NonLiteral && strings.EqualFold(w, bindRootWord) {
			return true
		}
		if authority && w == shellops.NonLiteral && could(i, bindRootWord) {
			return true
		}
		if could(i, "authority") {
			authority = true
		}
	}
	return false
}

// BindRootWord is the word check: bind-root as a whole word, case folded,
// anywhere in text, a word being a run of letters, digits, '_' and '-'. It
// reads the line as written, so a wrapper the classifier doesn't see
// through (script, timeout, setsid, stdbuf) or a line that names no niwa
// at all is still denied. The cost is stated: grep bind-root docs is denied
// too.
func BindRootWord(text string) bool {
	for _, w := range strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) {
		if strings.EqualFold(w, bindRootWord) {
			return true
		}
	}
	return false
}
