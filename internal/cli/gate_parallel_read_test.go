package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelUnresolvedStillReadsTheCommand: a parallel line that is
// unresolved for an option, a variable or a quoted replace string still has
// its command read, so a session nothing dispatched gets the verdict the
// command gets when run directly, not the weaker one for an unresolved
// line.
func TestGateParallelUnresolvedStillReadsTheCommand(t *testing.T) {
	gateTestEnv(t)
	// An instance with no authority record and no mapping: the session in
	// it is one niwa didn't dispatch.
	inst := newShowWorkspace(t, checkPolicy).instance(t, "ws-1")
	wantVerdict(t, "an unresolved line", bash(t, inst, showSessionB, "parallel -Z x echo ::: a", "default"), gate.VerdictAsk)
	for _, c := range []struct{ direct, line string }{
		{"echo a > .niwa/workspace.toml", `parallel 'echo "{}" > .niwa/workspace.toml' ::: a`},
		{"echo a > .niwa/workspace.toml", `parallel "echo '{}' > .niwa/workspace.toml" ::: a`},
		{"echo a > .niwa/workspace.toml", "PARALLEL_SSH=x parallel --joblog .niwa/workspace.toml echo ::: a"},
		{"echo a > .niwa/workspace.toml", "parallel --arg-sep ,, --joblog .niwa/workspace.toml echo ,, a"},
		{"gh pr merge 12", `parallel 'gh pr merge "{}"' ::: 12`},
		{"gh repo delete o/r", `parallel --results 'o/{}' "gh repo delete o/r" ::: a`},
		{"gh repo delete o/r", `parallel --arg-sep ,, "gh repo delete o/r" ::: a`},
		{"gh repo delete o/r", `parallel --arg-sep ,, "gh repo delete o/r" ,, a`},
		{"gh repo delete o/r", `parallel --arg-file-sep=,, "gh repo delete o/r" ::: a`},
		{"gh repo delete o/r", `PARALLEL_SSH=x parallel "gh repo delete o/r" ::: a`},
		{"gh repo delete o/r", `PARALLEL_SSH=x parallel -q gh repo delete o/r ::: a`},
		{"gh repo delete o/r", `parallel --rpl '{x} 1' "gh repo delete o/r" ::: a`},
		{"gh repo delete o/r", `parallel --filter 1 "gh repo delete o/r" ::: a`},
	} {
		direct := bash(t, inst, showSessionB, c.direct, "default")
		if direct.Verdict != gate.VerdictDeny || len(direct.Operations) != 1 {
			t.Fatalf("%s: verdict %q operations %v, want one denied operation", c.direct, direct.Verdict, direct.Operations)
		}
		doc := bash(t, inst, showSessionB, c.line, "default")
		if doc.Verdict != direct.Verdict || !slices.Contains(doc.Operations, direct.Operations[0]) {
			t.Errorf("%s: verdict %q operations %v, want %q with %v as %q gets", c.line, doc.Verdict, doc.Operations, direct.Verdict, direct.Operations, c.direct)
		}
	}
}

// TestGateParallelNestedQuotedReplaceString: the shell decides which quotes
// hold a replace string, so quotes inside a command substitution, a
// here-document, $'...' and a comment all count.
func TestGateParallelNestedQuotedReplaceString(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`find . | parallel 'echo "$(basename "{}")"'`,
		"find . | parallel 'echo \"`basename \"{}\"`\"'",
		"find . | parallel 'echo `basename {}`'",
		"find . | parallel 'cat <<E\n{}\nE'",
		"find . | parallel \"cat <<'E'\n{}\nE\"",
		`find . | parallel "echo \$'a\\' {} '"`,
		"find . | parallel \"echo a # it's\necho '{}'\"",
		"find . | parallel 'echo a # {}'",
		"find . | parallel 'echo a #'",
		`find . | parallel 'echo $(({}))'`,
		`find . | parallel 'echo ${1}'`,
		`find . | parallel 'echo "{/.}"'`,
		`find . | parallel 'echo "{2//}"'`,
		`find . | parallel 'echo "{-1.}"'`,
		`find . | parallel --plus 'echo "{..}"'`,
		`find . | parallel --header : 'echo "{name}"'`,
		`parallel 'echo "$(basename "{}")"' :::: list`,
		`parallel --er X 'echo "X"' :::: list`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "drop the quotes around {}")
	}
	// Text the shell can't parse is unresolved.
	for _, c := range []string{
		`find . | parallel "echo 'a {}"`,
		`find . | parallel 'echo $(a {}'`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
}

// TestGateParallelBracesThatAreNotReplaceStrings: only the strings parallel
// itself replaces count; any other braces are the command's own.
func TestGateParallelBracesThatAreNotReplaceStrings(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`parallel 'cp {} "${OUT}/"' ::: a b`,
		`parallel 'x=$(basename {}); mv {} "${x%.*}.bak"' ::: a b`,
		`parallel "grep -E 'a{2,3}' {}" ::: a b`,
		`parallel "jq '{name}' {}" ::: a.json`,
		`parallel "awk '{print}' {}" ::: a b`,
		`ls | parallel 'echo "$(basename {})"'`,
		`parallel -q awk '{print}' ::: a b`,
		`parallel --plus 'cp {} "${OUT}/"' ::: a b`,
		// {#} and {%} are numbers, so quotes around them are harmless.
		`parallel 'echo "job {#} in slot {%}:" {}' ::: a b`,
		`parallel 'for f in {}; do echo "$f"; done' ::: a b`,
		`parallel 'case {} in a) echo;; esac' ::: a b`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		wantVerdict(t, c, bash(t, inst, showSessionB, c, "default"), gate.VerdictNone)
	}
}

// TestGateParallelOutputPathHint: a replace string in the path parallel
// writes its results, log or temporary files to says to name a plain path.
func TestGateParallelOutputPathHint(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel --results out/{} echo ::: a",
		"parallel --joblog={}.log echo ::: a",
		"parallel --tmpdir t/{#} echo ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", "such as --results out")
		if strings.Contains(doc.Reason, "options in full") {
			t.Errorf("%s: reason %q gives the option-spelling hint", c, doc.Reason)
		}
	}
}

// TestGateParallelReadsEveryLiteralInput: each literal input is read where
// parallel puts it, the numbered and path forms included, and a line with
// more inputs than the gate reads is unresolved.
func TestGateParallelReadsEveryLiteralInput(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel -q cp x {1} ::: .niwa/workspace.toml",
		"parallel -q cp x .niwa/{} ::: workspace.toml",
		"parallel -q cp x {-1} ::: a ::: .niwa/workspace.toml",
		"parallel cp x {2} ::: a ::: .niwa/workspace.toml",
		"parallel cp x {.} ::: .niwa/workspace.toml.bak",
		"parallel cp x {//}/workspace.toml ::: .niwa/a",
		"parallel cp x .niwa/{/} ::: a/workspace.toml",
		"parallel cp x .niwa/{/.}.toml ::: a/workspace.x",
		"parallel --er X cp x X ::: .niwa/workspace.toml.bak",
		"parallel -N2 cp {1} {2} ::: a .niwa/workspace.toml",
		"parallel cp x {1}/{2} ::: out .niwa ::: a workspace.toml",
		"parallel cp ::: a ::: .niwa/workspace.toml",
		"parallel -q cp ::: a ::: .niwa/workspace.toml",
		"parallel -n2 cp ::: a .niwa/workspace.toml",
		"parallel -X cp ::: a .niwa/workspace.toml",
		"parallel -qm cp ::: a .niwa/workspace.toml",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if doc.Verdict != gate.VerdictDeny || !slices.Contains(doc.Operations, "gate-write") {
			t.Errorf("%s: verdict %q operations %v, want a gate-write deny", c, doc.Verdict, doc.Operations)
		}
	}
	// An input that only lends its name, or fills the source of a copy,
	// writes nothing gated.
	for _, c := range []string{
		"parallel cp x out/{/} ::: .niwa/workspace.toml",
		"parallel cp {1} {2} ::: .niwa/workspace.toml ::: out",
		"parallel -q cp {1} {2} ::: .niwa/workspace.toml ::: out",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	var in []string
	for i := range 32 {
		in = append(in, fmt.Sprintf("f%d", i))
	}
	line := "parallel cp x {} ::: " + strings.Join(in, " ")
	wantVerdict(t, "32 inputs", bash(t, inst, showSessionA, line, "bypassPermissions"), gate.VerdictNone)
	for _, opt := range []string{"", "-q "} {
		over := "parallel " + opt + "cp x {} ::: " + strings.Join(in, " ") + " .niwa/workspace.toml"
		wantVerdict(t, "33 inputs", bash(t, inst, showSessionA, over, "bypassPermissions"), gate.VerdictDeny, "unresolved", "32")
	}
}
