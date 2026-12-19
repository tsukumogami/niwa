package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelOptionForms: parallel reads a word starting with + as a
// long option, splits a number off a bundled short option, and re-runs
// itself under --shebang; a line using any of them, or an option whose
// value is code, is unresolved.
func TestGateParallelOptionForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"parallel +I x x pr merge 1 ::: gh",
		"parallel +j 2 gh pr merge 1 ::: a",
		"parallel -l1I x x pr merge 1 ::: gh",
		"parallel -H1I x x pr merge 1 ::: gh",
		"parallel -l1kI x x pr merge 1 ::: gh",
		"parallel --shebang gh pr merge 1 ::: a",
		"parallel --hashbang gh pr merge 1 ::: a",
		"parallel --sheb gh pr merge 1 ::: a",
		"parallel -k --shebang gh pr merge 1 ::: a",
		// Options whose value parallel runs as code.
		"parallel echo '{= $_=1 =}' ::: a",
		"parallel --tag-string '{=1=}' echo ::: a",
		"parallel --filter '1' echo ::: a",
		"parallel --limit 'x' echo ::: a",
		"parallel --ssh 'x' echo ::: a",
		"parallel --ssh=x echo ::: a",
		"parallel -S '1/x host' echo ::: a",
		"parallel --sshlogin='x host' echo ::: a",
		"parallel --sshloginfile f echo ::: a",
		"parallel --slf f echo ::: a",
		"parallel --compress-program x echo ::: a",
		"parallel --compress-program=x echo ::: a",
		"parallel --use-compress-program x echo ::: a",
		"parallel --decompress-program x echo ::: a",
		"parallel --decompressprogram x echo ::: a",
		"parallel --rpl '{x} 1' echo ::: a",
		"parallel --parens ,, echo ::: a",
		// Variables parallel reads its options, its config or its shell
		// from, set by the line.
		"PARALLEL_CSH=gh parallel pr merge 1 ::: a",
		"XDG_CONFIG_HOME=d parallel echo ::: a",
		"XDG_CONFIG_DIRS=d parallel echo ::: a",
		"HOME=d parallel echo ::: a",
		"export HOME=d; parallel echo ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
	for _, c := range []string{
		"parallel +I x niwa x $Y ::: authority",
		"parallel -l1I x niwa x $Y ::: authority",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny)
	}
	// A whole number attached to a number option, a plain -S host and the
	// citation flags still read.
	for _, c := range []string{
		"parallel -l1 gh pr merge ::: 1",
		"parallel -l2.5 gh pr merge ::: 1",
		"parallel -H3 gh pr merge ::: 1",
		"parallel -S host gh pr merge ::: 1",
		"parallel --citation gh pr merge ::: 1",
		"parallel --bibtex gh pr merge ::: 1",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
		if !slices.Equal(doc.Operations, []string{"pr-merge"}) {
			t.Errorf("%s: operations %v, want [pr-merge]", c, doc.Operations)
		}
	}
}

// TestGateParallelRunsThroughTheShell: without -q, parallel joins the
// command's words with spaces and gives them to the shell, so the words are
// read as shell text; a word niwa can't read makes the line unresolved.
// With -q each word stays one argument.
func TestGateParallelRunsThroughTheShell(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel echo 'x;gh pr merge 1' ::: a",
		"parallel echo x ';' gh pr merge 1 ::: a",
		"parallel echo '$(gh pr merge 1)' ::: a",
		"parallel echo x '|' gh pr merge 1 ::: a",
		"parallel echo '`gh pr merge 1`' ::: a",
		"parallel -k echo x '&&' gh pr merge {} ::: 1",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "needs merge-pr")
	}
	for _, c := range []string{
		`parallel echo "$X" ::: a`,
		`parallel echo x $X ::: a`,
		"parallel echo '{a b}' ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
	for _, c := range []string{
		"parallel -q echo 'x;gh pr merge 1' ::: a",
		"parallel --quote echo x ';' gh pr merge 1 ::: a",
		"parallel -kq echo '$(gh pr merge 1)' ::: a",
		"parallel echo {} ::: a",
		"parallel echo x{.}y ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
	}
}

// TestGateParallelBindRootHint: the bind deny on a niwa line parallel runs
// says how to run it instead.
func TestGateParallelBindRootHint(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"parallel niwa {} {} ::: authority",
		"parallel niwa authority check $Y ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, bindRootDenial)
		if !strings.Contains(doc.Reason, "run niwa directly or through xargs, not parallel") {
			t.Errorf("%s: reason %q doesn't say how to run it", c, doc.Reason)
		}
	}
	doc := bash(t, inst, showSessionA, "niwa authority check $Y | sh", "bypassPermissions")
	if strings.Contains(doc.Reason, "not parallel") {
		t.Errorf("a line with no parallel names parallel: %s", doc.Reason)
	}
}
