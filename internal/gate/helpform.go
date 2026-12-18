package gate

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// RuleHelpForm is the rule of a command the gate let through as a help
// form: niwa's --help or -h, a niwa dry run marked as writing nothing, or
// another tool's bare <tool> --help.
const RuleHelpForm = "help-form"

// FlagTable is niwa's own command tree as the help check reads it, keyed by
// the subcommand path after niwa: "" for niwa itself, "apply",
// "watch schedule install". The cli builds it from the cobra root.
type FlagTable map[string]FlagSpec

// FlagSpec is one niwa command's flags.
type FlagSpec struct {
	// TakesValue holds every flag the command accepts, its own and
	// inherited, by "--name" and by "-x" for a shorthand, true when the
	// flag takes a value.
	TakesValue map[string]bool
	// Help holds the words that mean help on this command: "--help", and
	// "-h" unless the command gives -h another meaning.
	Help map[string]bool
	// DryRun is set when the command defines --dry-run and is marked as
	// having a dry run that writes nothing.
	DryRun bool
	// RawArgs is set when the command parses no flags of its own and hands
	// every word to its run, --help included.
	RawArgs bool
}

// HelpForm reports whether cmd is a help form, which reads help or a dry
// run and runs nothing else:
//
//   - for niwa, --help or -h (whichever the command means as help), or
//     --dry-run on a command marked as writing nothing, as a literal word
//     before any --, and not the value of a flag that takes one. The
//     subcommand path is the leading words after niwa; a flag before a
//     subcommand word, any argument to a command that has subcommands, an
//     unknown flag, a short-flag cluster, or a command that parses no
//     flags gives no help form, since the command cobra would run could
//     differ from the one read here;
//   - for any other tool, only the two-word line <tool> --help. After a
//     positional word, a launcher hands --help to the program it starts.
//
// The command must be one a role entry could match (RoleMatch): a bare
// literal command word, the line's first command, with no prefix
// assignment, indirection, run-time word or wrapper, since any of those
// could change what runs.
func HelpForm(cmd shellops.Command, line []shellops.Command, t FlagTable) bool {
	if !roleMatchable(cmd, line) {
		return false
	}
	if cmd.Argv[0] != "niwa" {
		return len(cmd.Argv) == 2 && cmd.Argv[1] == "--help"
	}
	if t == nil {
		return false
	}
	path := ""
	spec, ok := t[path]
	if !ok {
		return false
	}
	i := 1
	for ; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		sub, ok := t[join(path, w)]
		if !ok {
			break
		}
		path, spec = join(path, w), sub
	}
	if spec.RawArgs {
		return false
	}
	// pflag keeps a flag's last value, so a later --help=false or
	// --dry-run=false turns the help or the dry run off and the command
	// runs. A value form of either flag anywhere on the line, or the flag
	// given twice, gives no help form; the final value is never worked out.
	for _, w := range cmd.Argv[1:] {
		for _, p := range []string{"--help=", "-h=", "--dry-run="} {
			if strings.HasPrefix(w, p) {
				return false
			}
		}
	}
	found, helps, dryRuns := false, 0, 0
	for ; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		if w == "--" {
			break
		}
		if w == "--help" || w == "-h" {
			helps++
		}
		if w == "--dry-run" {
			dryRuns++
		}
		if helps > 1 || dryRuns > 1 {
			return false
		}
		if len(w) < 2 || w[0] != '-' {
			if hasSubcommands(t, path) {
				// An argument to a command with subcommands: a subcommand
				// written after a flag, in another case, or unknown. cobra
				// may run another command than the one read here.
				return false
			}
			continue
		}
		if spec.Help[w] || (w == "--dry-run" && spec.DryRun) {
			found = true
			continue
		}
		name, hasValue := w, false
		if strings.HasPrefix(w, "--") {
			name, _, hasValue = strings.Cut(w, "=")
		} else if len(w) != 2 {
			return false
		}
		takes, known := spec.TakesValue[name]
		if !known {
			return false
		}
		if takes && !hasValue {
			i++
		}
	}
	return found
}

// hasSubcommands reports whether the command at path has any.
func hasSubcommands(t FlagTable, path string) bool {
	prefix := join(path, "")
	for k := range t {
		if k != path && strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func join(path, word string) string {
	if path == "" {
		return word
	}
	return path + " " + word
}

// helpReason is the reason a help form carries.
func helpReason(cmd shellops.Command) string {
	if cmd.Argv[0] == "niwa" {
		for _, w := range cmd.Argv {
			if w == "--dry-run" {
				return "a niwa dry run marked as writing nothing"
			}
		}
		return "a niwa help form: it prints help and runs nothing"
	}
	return "a bare " + cmd.Argv[0] + " --help"
}
