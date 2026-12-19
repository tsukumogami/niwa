package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// bindRootDenial is the reason the bind deny gives.
const bindRootDenial = "is run by a person at a terminal, never by a session"

// TestGateParallelReplaceString: GNU parallel's replace-string options take
// a value, so the program parallel runs is the word after the value, and
// every word holding the replace string is filled in at run time. A line
// run through parallel gets the verdict its own command gets.
func TestGateParallelReplaceString(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"parallel -I x gh pr merge 1 ::: a",
		"parallel -Ix gh pr merge 1 ::: a",
		"parallel --replace=x gh pr merge 1 ::: a",
		"parallel --replace -k gh pr merge {} ::: 1",
		"parallel -i -k gh pr merge {} ::: 1",
		"parallel -k -I x gh pr merge 1 ::: a",
		"parallel gh pr merge ::: 12 13",
		"parallel gh pr merge {} ::: 12 13",
		// Options that take a value, attached or as the next word.
		"parallel -j 4 gh pr merge ::: 12",
		"parallel -j4 -k gh pr merge ::: 12",
		"parallel -kj 4 gh pr merge ::: 12",
		"parallel --jobs 4 gh pr merge ::: 12",
		"parallel --jobs=4 gh pr merge ::: 12",
		"parallel -S host gh pr merge ::: 12",
		"parallel -a ids.txt gh pr merge",
		"parallel --colsep , gh pr merge {1} ::: 12",
		"parallel --er x gh pr merge 1 ::: a",
		"parallel --bnr x gh pr merge 1 ::: a",
		"parallel --halt now,fail=1 gh pr merge ::: 12",
		"parallel -- gh pr merge ::: 12",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
		if !slices.Equal(doc.Operations, []string{"pr-merge"}) {
			t.Errorf("%s: operations %v, want [pr-merge]", c, doc.Operations)
		}
	}
	// With no word holding the replace string, parallel adds its input at
	// the end, so the line runs as git push with a run-time argument.
	direct := bash(t, inst, showSessionA, `git push "$X"`, "default")
	for _, c := range []string{"parallel -I x git push ::: a", "parallel -Ix git push ::: a", "parallel git push ::: a"} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict != direct.Verdict || !slices.Equal(doc.Operations, direct.Operations) {
			t.Errorf("%s: verdict %q operations %v, want %q %v as git push \"$X\" gets", c, doc.Verdict, doc.Operations, direct.Verdict, direct.Operations)
		}
	}

	_, inst = gateWorkspace(t, authority.Autonomous)
	wantVerdict(t, "no grant", bash(t, inst, showSessionA, "parallel -I x gh pr merge 1 ::: a", "default"),
		gate.VerdictDeny, "needs merge-pr")
}

// TestGateParallelReplaceStringBindRoot: a word parallel fills in from its
// replace string is a run-time word, so a line whose literal words only
// look like another niwa path is denied by the bind rule, as it was before
// a literal word could fix the path.
func TestGateParallelReplaceStringBindRoot(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"parallel -Igate niwa gate $(cat f) ::: authority",
		"parallel -I gate niwa gate $(cat f) ::: authority",
		"parallel --replace=gate niwa gate $(cat f) ::: authority",
		"parallel -igate niwa gate $(cat f) ::: authority",
		"parallel --rpl 'gate s/x//' niwa gate $(cat f) ::: authority",
		"parallel --er gate niwa gate $(cat f) ::: authority",
		"parallel niwa {} {} ::: authority",
		"parallel niwa {1} {2} ::: authority ::: x",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, bindRootDenial)
	}
	// A replace string niwa can't read could be any word, and -i or
	// --replace with no attached value may take the next word as one, so it
	// may be the program or not: the line is unresolved.
	for _, c := range []string{
		`parallel -I "$R" gh pr view 1 ::: a`,
		`parallel --replace="$R" gh pr view 1 ::: a`,
		`parallel --rpl "$R" gh pr view 1 ::: a`,
		// --rpl's value is perl parallel runs.
		"parallel --rpl 'x s/a/b/' gh pr merge 1 ::: a",
		"parallel --rpl='x s/a/b/' gh pr merge 1 ::: a",
		"parallel -i gh pr view {} ::: 1",
		"parallel --replace gh pr view {} ::: 1",
		// An option niwa doesn't know might take the next word as its
		// value, and so might an abbreviated long name.
		"parallel -Z x gh pr view 1 ::: a",
		"parallel -kZ x gh pr view 1 ::: a",
		"parallel --frobnicate x gh pr view 1 ::: a",
		"parallel --jo 4 gh pr view 1 ::: a",
		"parallel --keep-order=x gh pr view 1 ::: a",
		`parallel -j "$N" gh pr view 1 ::: a`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved")
	}
}

// TestGateBindRootLiteralNiwaBehindAWrapper: a literal niwa word behind a
// wrapper the classifier doesn't see through fixes the path from there, as
// niwa's own first word does, so a check through timeout or env isn't
// denied; a path still open after it is.
func TestGateBindRootLiteralNiwaBehindAWrapper(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		`timeout 30 niwa authority check --session "$SID"`,
		`env X=1 niwa authority check $Y`,
		`timeout 30 niwa gate explain -C $I --command "$c"`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if strings.Contains(doc.Reason, bindRootDenial) {
			t.Errorf("%s: denied by the bind rule: %s", c, doc.Reason)
		}
	}
	for _, c := range []string{
		`timeout 30 niwa authority $Y`,
		`timeout 30 niwa $X $Y`,
		`timeout 30 niwa --instance gate authority $Y`,
		// Words a shell would read as a second command keep the whole
		// line under the run-time rule.
		`echo niwa gate ';' niwa authority $Y | sh`,
		`echo niwa gate '&&' niwa authority $Y | sh`,
		`echo niwa gate niwa authority $Y`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, bindRootDenial)
	}
}
