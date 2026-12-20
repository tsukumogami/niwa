package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelFedByFind: without -q parallel runs its command as shell
// text, so a find's matches are written wherever that text writes them: in a
// group, a list, a brace list, a redirect or after a program whose own words
// hold braces.
func TestGateParallelFedByFind(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	wantGateWrite(t, inst,
		"find .niwa | parallel 'rm {}'",
		"find .niwa | parallel rm",
		"find .niwa | parallel '{ rm {}; }'",
		"find .niwa | parallel 'test -f {} && { rm {}; }'",
		"find .niwa | parallel 'rm {a,{}}'",
		"find .niwa | parallel 'echo x > {a,{}}'",
		"find .niwa | parallel 'echo x > {}'",
		"find .niwa -print0 | parallel -0 'rm {}'",
		"find .niwa | parallel 'rm {//}/{/}'",
		"find .niwa | parallel --plus 'rm {..}'",
		"find .niwa | parallel -I ,, 'rm ,,'",
		"find .niwa | parallel --header : 'rm {file}'",
		`find .claude -name settings.json | parallel "jq '{a: .b}' {} > t; mv t {}"`,
		`find .claude -name settings.json | parallel "awk '{print}' {} > t && mv t {}"`,
	)
	for _, c := range []string{
		"find .niwa | parallel 'cat {}'",
		"find .niwa | parallel '{ cat {}; }'",
		"find .niwa | parallel 'grep -l x {} > out.txt'",
		"find .niwa | parallel 'cp {} out/'",
		`find .claude | parallel "awk '{print}' {}"`,
		"find . -name '*.go' | parallel 'gofmt -l {}'",
		"find src -name '*.go' | parallel 'gofmt -w {}'",
		"find src -name '*.png' | parallel 'convert {} {.}.jpg'",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelGlobInputs: a glob after ::: gives parallel the files it
// matches, so a command that writes its input writes those.
func TestGateParallelGlobInputs(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"rm ::: .niwa/*",
			"parallel "+q+"rm {} ::: .niwa/*",
			"parallel "+q+"rm {} ::: a .niwa/* b",
			"parallel "+q+"cp {1} {2} ::: a ::: .niwa/*",
			"parallel "+q+"cp {1} {-1} ::: a ::: .niwa/*",
			"parallel "+q+"-n2 rm ::: .niwa/*",
		)
		for _, c := range []string{
			"parallel " + q + "cat ::: .niwa/*",
			"parallel " + q + "cp {1} {2} ::: .niwa/* ::: out",
			"parallel " + q + "rm ::: out/*",
			"parallel " + q + "gofmt -w ::: *.go",
			"parallel " + q + "cat :::: .niwa/*",
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
	wantGateWrite(t, inst,
		"parallel '{ rm {}; }' ::: .niwa/*",
		"parallel 'test -f {} && { rm {}; }' ::: .niwa/*",
		"parallel 'echo x > {a,{}}' ::: .niwa/*",
	)
}

// TestGateParallelDollarColumn: under -q an input goes into the word as it
// is, so where the columns' names can't be read ${name} may be a $ and a
// column.
func TestGateParallelDollarColumn(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, opt := range []string{"--header : --colsep ,", "--header : -C ,", "--header : --csv", "--header 1"} {
		for _, in := range []string{
			"::: a '(gh repo delete o/r)'", "::: a b :::: f", "::: a $X", ":::: list", "",
		} {
			c := "parallel " + opt + " -q bash -c 'echo ${a}' " + in
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
		}
	}
	// It may be the command's own too, so the word is also read as written,
	// with the input at the end.
	wantGateWrite(t, inst,
		"parallel -q --header : cp x '.niwa/${HOME}' :::: list",
		"parallel -q --header : -C , rm '${OUT}' ::: a .niwa/workspace.toml",
		"parallel -q --header : -C , cp x 'out/${a}' ::: a ::: .niwa/workspace.toml",
		"find .niwa | parallel -q --header : cp x 'out/${a}'",
		"parallel -q --header : -C , cp x 'out/${a}' ::: .niwa/*",
	)
	for _, c := range []string{
		"parallel --header : -C , 'echo ${HOME} {file}' :::: list",
		"parallel --header : -q echo '${HOME}' {file} :::: list",
		"parallel --header : -q bash -c 'echo ${HOME}' ::: file a",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelNamesHint: braces that are a column only because the names
// can't be read get a hint about the names, not one about the quotes.
func TestGateParallelNamesHint(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for c, want := range map[string]string{
		`parallel --header : "awk '{print}' {a}" :::: list`: "leave --header out",
		`parallel --header : "echo '{}'" :::: list`:         "drop the quotes",
		`parallel --header : "echo '{a}'" ::: a b`:          "drop the quotes",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if doc.Verdict != gate.VerdictDeny || !strings.Contains(doc.Reason, want) {
			t.Errorf("%s: verdict %q reason %q, want a deny saying %q", c, doc.Verdict, doc.Reason, want)
		}
	}
}

// TestGateParallelSplitInputs: -C, --csv and -d cut an input into pieces and
// --trim takes the blanks off its ends, so a target is seen when only a piece
// or the trimmed input names it.
func TestGateParallelSplitInputs(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, q := range []string{"", "-q "} {
		wantGateWrite(t, inst,
			"parallel "+q+"--trim lr rm {} ::: ' .niwa/workspace.toml '",
			"parallel "+q+"--trim=r rm ::: '.niwa/workspace.toml '",
			"parallel "+q+"-C , rm {2} ::: 'a,.niwa/workspace.toml'",
			"parallel "+q+"--colsep '[,;]' cp {1} {2} ::: 'a;.niwa/workspace.toml'",
			"parallel "+q+"--colsep '\\t' rm {2} ::: 'a\t.niwa/workspace.toml'",
			"parallel "+q+"--csv rm {2} ::: 'a,\".niwa/workspace.toml\"'",
			"parallel "+q+"-d , rm ::: 'a,.niwa/workspace.toml'",
			"parallel "+q+"-d '\\x2c' rm ::: 'a,.niwa/workspace.toml'",
			"parallel "+q+"--delimiter ';' --trim lr rm ::: 'a; .niwa/workspace.toml'",
			"parallel "+q+"--trim lr -C , rm {2} ::: 'a, .niwa/workspace.toml'",
			// -C trims too, unless --trim n says not to.
			"parallel "+q+"-C , rm {2} ::: 'a, .niwa/workspace.toml'",
			"parallel "+q+"--csv rm ::: ' .niwa/workspace.toml '",
		)
		for _, c := range []string{
			"parallel " + q + "--trim lr rm {} ::: ' a '",
			"parallel " + q + "-C , cp {1} {2} ::: 'a,b' 'c,d'",
			"parallel " + q + "-d , cat ::: 'a,.niwa/workspace.toml'",
			"parallel " + q + "--trim n rm {} ::: a",
			"parallel " + q + "--trim n -C , rm {1} ::: ' .niwa/workspace.toml '",
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
	wantGateWrite(t, inst, "parallel --trim lr 'test -f {} && { rm {}; }' ::: ' .niwa/workspace.toml '")
}

// TestGateBraceRedirect: zsh writes to every word a brace list makes of a
// redirect's target.
func TestGateBraceRedirect(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	wantGateWrite(t, inst,
		"echo x > {a,.niwa/x}",
		"echo x >> {a,.niwa/x}",
		"echo x &> {a,.niwa/x}",
		"echo x > .niwa/{a,b}",
		"parallel 'echo x > {a,{}}' ::: .niwa/x",
	)
	for _, c := range []string{"echo x > {a,b}", "echo x > out{1..3}", "parallel 'echo x > {a,{}}' ::: y"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelTrimmedNames: --trim and -d may change the columns' names
// from the words the line gives, so the gate doesn't take them from there.
func TestGateParallelTrimmedNames(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel --header : --trim lr -q bash -c '{a}' ::: ' a ' 'gh repo delete o/r'",
		"parallel --header : --trim=l -q bash -c '{a}' ::: ' a' 'gh repo delete o/r'",
		"parallel --header : -d , -q bash -c '{a}' ::: 'a,x' 'gh repo delete o/r'",
		"parallel --header : -d, -q bash -c '{a}' ::: 'a,x' 'gh repo delete o/r'",
		"parallel --header : --delimiter , -q bash -c '{a}' ::: 'a,x' 'gh repo delete o/r'",
		"parallel --trim lr --header : -q bash -c '{a}' ::: ' a ' 'gh repo delete o/r'",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "unresolved")
	}
	// --trim n is the default, and leaves the names as the line gives them.
	c := `parallel --header : --trim n "awk '{print}' {a}" ::: a b`
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
}
