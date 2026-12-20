package gate

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// RuleReapVerdictOnly is the rule of the one niwa reap line the gate lets
// past a niwa reap deny rule: niwa reap --verdict-only, which reads every
// instance's removal verdict and removes nothing.
const RuleReapVerdictOnly = "reap-verdict-only"

// reapVerdictOnlyLine is the one line ReapVerdictOnly accepts, word for word.
const reapVerdictOnlyLine = "niwa reap --verdict-only"

// reasonReapVerdictOnly is the reason the lifted deny carries.
const reasonReapVerdictOnly = "niwa reap --verdict-only reads the removal verdicts and removes nothing"

// ReapVerdictOnly reports whether a call is exactly the line
// niwa reap --verdict-only, which a niwa reap deny rule doesn't refuse.
// Every one of these must hold:
//
//   - the line's text, as the tool call gave it, is those three words with
//     single spaces and nothing else, leading and trailing white space
//     aside: no redirection, pipe, second command, quoting, comment or
//     line continuation;
//   - the classifier found exactly one command on the line, and it is that
//     command, its argv the three literal words;
//   - the command is one a role entry could match (roleMatchable): a bare
//     command word with no path, the line's first command, with no prefix
//     assignment, no wrapper and no run-time or glob word;
//   - GNU parallel doesn't run it (Rewritable).
//
// Any other flag, an instance argument, --json, --verdict-only given twice
// or with a value, and any niwa reap whose words the gate can't read
// literally all fail it, and the deny rule stands.
//
// The text check and the command checks each catch what the other can't.
// The classifier's argv drops what the shell strips before the command
// runs: quotes, a trailing comment, a line continuation, a redirection's
// operator. So `niwa reap '--verdict-only'` or `niwa reap --verdict-only
// # x` would give the same three words. The text alone can't tell a bare
// command word from one a function, an alias or a wrapper stands in for,
// which the command checks read.
//
// This is a check of its own rather than a help form (HelpForm): a help
// form lifts only an ask or authority rule, never a deny rule, and
// widening it to deny rules would lift curl --help under a curl deny too.
func ReapVerdictOnly(cmd shellops.Command, line []shellops.Command, text string) bool {
	if strings.TrimSpace(text) != reapVerdictOnlyLine {
		return false
	}
	if len(line) != 1 || cmd.Rewritable || !roleMatchable(cmd, line) {
		return false
	}
	return wordsEqual(cmd.Argv, strings.Fields(reapVerdictOnlyLine))
}

// liftsReapDeny reports whether a deny rule is one the verdict-only line
// passes: a rule whose words are niwa reap, compared with case folded as
// rule matching folds them. That is the floor's rule, and the same entry in
// a workspace's [gate.commands] deny list. A wider rule (niwa) or a
// narrower one (niwa reap --verdict-only itself) is never lifted, so a
// workspace that denies the verdict-only form outright keeps it denied.
func liftsReapDeny(rule string) bool {
	w := strings.Fields(rule)
	return len(w) == 2 && strings.EqualFold(w[0], "niwa") && strings.EqualFold(w[1], "reap")
}
