package gate

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// The values of [global] on_gate_policy_failure, the machine setting for what
// a policy that can't load leaves a session. PolicyFailureReads, the
// default, lets the exact read-only forms PolicyFailureRead names through;
// PolicyFailureClosed fails every command that could be gated, as the gate
// did before the setting existed.
const (
	PolicyFailureReads  = "reads"
	PolicyFailureClosed = "closed"
)

// MachinePolicyFailureKey names the setting the way messages print it.
const MachinePolicyFailureKey = "[global] on_gate_policy_failure"

// policyFailureMode reads the setting's raw value: absent is reads, and
// ok is false for any value other than the two, which reads as closed.
func policyFailureMode(raw any) (string, bool) {
	if raw == nil {
		return PolicyFailureReads, true
	}
	switch s, _ := raw.(string); s {
	case PolicyFailureReads, PolicyFailureClosed:
		return s, true
	}
	return PolicyFailureClosed, false
}

// PolicyFailureMode is the setting's value as the gate applies it: reads
// when absent, closed for a value it doesn't accept.
func PolicyFailureMode(raw any) string {
	m, _ := policyFailureMode(raw)
	return m
}

// policyFailureReadable is one read-only form: the words after the program
// that name it, the flags it accepts alone, and the flags that take a value
// (as --flag=value or as the next word). Any other word starting with - is
// refused. A word after a lone -- is an operand.
type policyFailureReadable struct {
	words  []string
	flags  []string
	valued []string
}

// The forms a session keeps while the policy can't load. Each is read-only
// as written: no flag here writes a file, runs a program or opens a
// browser. Program options before the subcommand (git -c, -C, --exec-path,
// -p, gh -R before the subcommand) aren't accepted, except git's
// --no-pager. git -C stays out: it points git at another repository,
// whose config can name programs git runs (core.fsmonitor, diff.external).
var policyFailureReadables = map[string][]policyFailureReadable{
	"git": {
		{words: []string{"log"},
			flags:  []string{"--oneline", "--graph", "--decorate", "--stat", "--shortstat", "--name-only", "--name-status", "--no-merges", "--merges", "--first-parent", "--reverse", "--all", "--follow", "--no-color", "--abbrev-commit", "-p", "--patch", "-s", "--no-patch"},
			valued: []string{"-n", "--max-count", "--format", "--pretty", "--since", "--until", "--author", "--grep", "--date", "--skip"}},
		{words: []string{"show"},
			flags:  []string{"--stat", "--shortstat", "--name-only", "--name-status", "--oneline", "-s", "--no-patch", "--no-color"},
			valued: []string{"--format", "--pretty"}},
		{words: []string{"diff"},
			flags: []string{"--stat", "--shortstat", "--numstat", "--name-only", "--name-status", "--cached", "--staged", "--no-color", "--exit-code", "--quiet", "--check"}},
		{words: []string{"status"},
			flags:  []string{"-s", "--short", "-b", "--branch", "--porcelain", "--long"},
			valued: []string{"--untracked-files"}},
		{words: []string{"rev-parse"},
			flags: []string{"--abbrev-ref", "--short", "--verify", "--show-toplevel", "--is-inside-work-tree", "--symbolic-full-name", "--git-dir", "--git-common-dir", "-q", "--quiet"}},
		{words: []string{"ls-files"},
			flags: []string{"--others", "--exclude-standard", "--cached", "--modified", "--deleted", "-o", "-c", "-m", "-d"}},
		{words: []string{"describe"},
			flags:  []string{"--tags", "--always", "--exact-match", "--long"},
			valued: []string{"--abbrev"}},
		{words: []string{"merge-base"},
			flags: []string{"--is-ancestor"}},
		{words: []string{"rev-list"},
			flags:  []string{"--count", "--all", "--left-right", "--no-merges", "--first-parent"},
			valued: []string{"-n", "--max-count"}},
		{words: []string{"branch", "--show-current"}},
	},
	"gh": {
		{words: []string{"pr", "view"}, valued: ghReadValued, flags: []string{"--comments"}},
		{words: []string{"pr", "list"}, valued: append([]string{"--state", "--limit", "-L", "--author", "--label", "--head", "--base", "--search", "-S", "--assignee"}, ghReadValued...)},
		{words: []string{"pr", "checks"}, valued: ghReadValued, flags: []string{"--required"}},
		{words: []string{"pr", "diff"}, valued: ghReadValued, flags: []string{"--name-only", "--patch", "--color=never"}},
		{words: []string{"pr", "status"}, valued: ghReadValued},
		{words: []string{"issue", "view"}, valued: ghReadValued, flags: []string{"--comments"}},
		{words: []string{"issue", "list"}, valued: append([]string{"--state", "--limit", "-L", "--author", "--label", "--search", "-S", "--assignee"}, ghReadValued...)},
		{words: []string{"run", "view"}, valued: append([]string{"--job", "--attempt"}, ghReadValued...), flags: []string{"--log", "--log-failed", "--verbose", "-v"}},
		{words: []string{"run", "list"}, valued: append([]string{"--limit", "-L", "--branch", "-b", "--workflow", "-w", "--status", "-s"}, ghReadValued...)},
		{words: []string{"repo", "view"}, valued: ghReadValued},
	},
	"niwa": {
		{words: []string{"authority", "check"}, flags: []string{"--json"}},
		{words: []string{"authority", "show"}, flags: []string{"--json"}},
	},
}

// ghReadValued are the value flags every gh read form takes: the output
// filters run inside gh and execute nothing.
var ghReadValued = []string{"--repo", "-R", "--json", "--jq", "-q", "--template", "-t"}

// PolicyFailureRead reports whether a command line is made only of reads a
// session keeps while the policy can't load: no operation, ref or write
// target; every command either one CouldBeGated passes over or the line's
// first command written as one of the exact forms above, with no prefix
// assignment, wrapper, or word known only at run time. Requiring the first
// command keeps an earlier statement on the line from changing which
// program the word names (PATH=...; git log). A niwa form also matches
// niwaBin, the path NIWA_BIN names. The one write target allowed is the
// literal path /dev/null (git log 2>/dev/null): writing it changes no file.
// The caller still checks the line's write targets.
func PolicyFailureRead(res shellops.Result, niwaBin string) bool {
	if len(res.Operations) > 0 || len(res.Refs) > 0 || len(res.RedirectGlobs) > 0 {
		return false
	}
	for _, w := range res.Writes {
		if w.Path != "/dev/null" {
			return false
		}
	}
	for _, c := range res.Commands {
		if !CouldBeGated(shellops.Result{Commands: []shellops.Command{c}}, "Bash") {
			continue
		}
		if !policyFailureReadCommand(c, niwaBin) {
			return false
		}
	}
	return true
}

func policyFailureReadCommand(c shellops.Command, niwaBin string) bool {
	if !c.First || c.Via != "" || len(c.Assigns) > 0 || len(c.Argv) < 2 {
		return false
	}
	for _, w := range c.Argv {
		if w == shellops.NonLiteral {
			return false
		}
	}
	for _, p := range c.Patterns {
		if p != "" {
			return false
		}
	}
	prog, args := c.Argv[0], c.Argv[1:]
	if niwaBin != "" && prog == niwaBin {
		prog = "niwa"
	}
	// git's --no-pager (or -P) is the one program option a form may carry:
	// it only stops git starting a pager. One is accepted, first.
	if prog == "git" && (args[0] == "--no-pager" || args[0] == "-P") {
		args = args[1:]
	}
	for _, f := range policyFailureReadables[prog] {
		if f.matches(args) {
			return true
		}
	}
	return false
}

func (f policyFailureReadable) matches(args []string) bool {
	if len(args) < len(f.words) {
		return false
	}
	for i, w := range f.words {
		if args[i] != w {
			return false
		}
	}
	rest := args[len(f.words):]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			return true
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		if contains(f.flags, a) {
			continue
		}
		name, _, hasValue := strings.Cut(a, "=")
		if contains(f.valued, name) {
			// A value in the next word must not look like a flag: git
			// reads some of these flags with no value (--pretty), and
			// would read the next word as a flag of its own.
			if !hasValue {
				i++
				if i >= len(rest) || strings.HasPrefix(rest[i], "-") {
					return false
				}
			}
			continue
		}
		if isDigitFlag(a) && contains(f.valued, "-n") {
			continue
		}
		return false
	}
	return true
}

// isDigitFlag is git's -<n> count, as in git log -3.
func isDigitFlag(a string) bool {
	if len(a) < 2 {
		return false
	}
	for _, r := range a[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
