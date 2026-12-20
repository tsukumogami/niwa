package cli

import (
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
	for _, c := range []string{
		"parallel --header : -C , 'echo ${HOME} {file}' :::: list",
		"parallel --header : -q echo '${HOME}' {file} :::: list",
		"parallel --header : -q bash -c 'echo ${HOME}' ::: file a",
	} {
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
