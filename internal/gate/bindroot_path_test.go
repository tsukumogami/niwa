package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// withCommandWords sets NiwaCommandWords to a fixed tree for the test.
func withCommandWords(t *testing.T, w CommandWords) {
	t.Helper()
	prev := NiwaCommandWords
	t.Cleanup(func() { NiwaCommandWords = prev })
	NiwaCommandWords = func() CommandWords { return w }
}

// fixtureWords is a tree with the subcommands the tests name.
var fixtureWords = CommandWords{
	Top:           []string{"gate", "sessions", "release", "dispatch", "help"},
	Authority:     []string{"authority"},
	AuthoritySubs: []string{"check", "show", "policy", "change", "decide", "bind-root"},
}

// bindRootHit reports whether the parsed check finds bind-root in line.
func bindRootHit(line string) bool {
	for _, c := range shellops.Classify(line, Floor().ShellopsOptions()).Commands {
		if BindRootCommand(c) {
			return true
		}
	}
	return false
}

// fixedPathAllowed are niwa lines whose subcommand path a literal word fixes
// as something other than authority bind-root, so a run-time word after it
// can't make them bind-root.
var fixedPathAllowed = []string{
	`niwa authority check --session "$SID"`,
	"niwa authority check --session $(cat f)",
	`niwa gate explain --json -C $I --session x --command "$c"`,
	"niwa sessions $X",
	"niwa authority show --json $X",
	"xargs niwa authority check",
}

// fixedPathDenied are lines the parsed check still denies: a run-time word
// that could be authority or bind-root before any literal fixes the path,
// and a known word that could be a flag's value rather than the path.
var fixedPathDenied = []string{
	"niwa $X authority bind-root",
	"niwa --instance x authority $Y",
	"niwa authority $Y",
	"niwa $X $Y",
	"x authority bind-$X",
	"niwa --instance gate authority $Y",
	"niwa $X gate authority $Y",
	"niwa --instance authority check $Y",
}

// TestBindRootCommandFixedPath: once a literal word fixes niwa's subcommand
// path as something other than authority bind-root, no later word makes the
// parsed check deny the line; everything else is still denied.
func TestBindRootCommandFixedPath(t *testing.T) {
	withCommandWords(t, fixtureWords)
	for _, line := range fixedPathAllowed {
		if bindRootHit(line) {
			t.Errorf("%s: the parsed check denies it", line)
		}
	}
	for _, line := range append(append([]string{}, fixedPathDenied...), bindRootParsed...) {
		if !bindRootHit(line) {
			t.Errorf("%s: the parsed check doesn't deny it", line)
		}
	}
}

// TestBindRootFixedPathVerdict: the issue's lines get no builtin:bind-root
// verdict from Decide, and the denied ones still do, under every binding.
func TestBindRootFixedPathVerdict(t *testing.T) {
	withCommandWords(t, fixtureWords)
	for _, b := range []Binding{notDispatched(false), notDispatched(true)} {
		for _, line := range fixedPathAllowed {
			if v := decideCmd(line, Floor(), b, "default"); v.Rule == RuleBindRoot {
				t.Errorf("%s: denied by %s", line, RuleBindRoot)
			}
		}
		for _, line := range fixedPathDenied {
			if v := decideCmd(line, Floor(), b, "default"); v.Rule != RuleBindRoot {
				t.Errorf("%s: rule %q, want %q", line, v.Rule, RuleBindRoot)
			}
		}
	}
}

// TestBindRootCommandWithoutTheTree: with no command tree (unset, or empty),
// the check knows no subcommand word and denies as it always has.
func TestBindRootCommandWithoutTheTree(t *testing.T) {
	prev := NiwaCommandWords
	t.Cleanup(func() { NiwaCommandWords = prev })
	for _, w := range []func() CommandWords{nil, func() CommandWords { return CommandWords{} }} {
		NiwaCommandWords = w
		for _, line := range []string{`niwa authority check --session "$SID"`, `niwa gate explain -C $I --command "$c"`} {
			if !bindRootHit(line) {
				t.Errorf("%s: not denied with no command tree", line)
			}
		}
	}
}
