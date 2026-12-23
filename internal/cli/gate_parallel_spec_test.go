package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// parallelHint is the fixed hint an unresolved parallel line carries.
const parallelHint = "write parallel's options in full"

// TestGateParallelOptionSpec: parallel's options are read as its own
// option specification has them, every alias included. -D and --debug take
// a required value, which may start with -, and a lone - is the value of an
// option whose value is optional.
func TestGateParallelOptionSpec(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"parallel -D -j gh pr merge 1 ::: a",
		"parallel -D -I gh pr merge 1 ::: a",
		"parallel -D -S gh pr merge 1 ::: a",
		"parallel --debug -j gh pr merge 1 ::: a",
		"parallel --debug=all gh pr merge 1 ::: a",
		"parallel -i - gh pr merge - ::: 1",
		"parallel --replace - gh pr merge - ::: 1",
		"parallel -e - gh pr merge 1 ::: a",
		// Aliases from the specification.
		"parallel --will-cite gh pr merge ::: 1",
		"parallel --willcite gh pr merge ::: 1",
		"parallel --nn gh pr merge ::: 1",
		"parallel --linebuffer gh pr merge ::: 1",
		"parallel --line-buffered gh pr merge ::: 1",
		"parallel --result out gh pr merge ::: 1",
		"parallel --keeporder gh pr merge ::: 1",
		"parallel --dryrun gh pr merge ::: 1",
		"parallel --dr gh pr merge ::: 1",
		"parallel --colour gh pr merge ::: 1",
		"parallel --colour-failed gh pr merge ::: 1",
		"parallel --tempdir /tmp gh pr merge ::: 1",
		"parallel --work-dir d gh pr merge ::: 1",
		"parallel -W d gh pr merge ::: 1",
		"parallel --tag-string x gh pr merge ::: 1",
		"parallel --tmux-pane gh pr merge ::: 1",
		"parallel --maxprocs 2 gh pr merge ::: 1",
		"parallel --col-sep , gh pr merge {1} ::: 1",
		"parallel --total 3 gh pr merge ::: 1",
		"parallel -g gh pr merge ::: 1",
		"parallel -Y gh pr merge ::: 1",
		"parallel -T gh pr merge ::: 1",
		"parallel -B f gh pr merge ::: 1",
		"parallel -H 3 gh pr merge ::: 1",
		"parallel -o gh pr merge ::: 1",
		"parallel -U x gh pr merge x ::: 1",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
		if !slices.Equal(doc.Operations, []string{"pr-merge"}) {
			t.Errorf("%s: operations %v, want [pr-merge]", c, doc.Operations)
		}
	}
	// -U sets a replace string: a command word holding it is filled in at
	// run time.
	wantVerdict(t, "-U", bash(t, inst, showSessionA, "parallel -U x x pr view 1 ::: gh", "bypassPermissions"),
		gate.VerdictDeny, "unresolved")
}

// TestGateParallelOptionsFromElsewhere: parallel also reads options from
// $PARALLEL and from profiles, so a line that sets PARALLEL or names a
// profile is unresolved, with a hint that fits parallel.
func TestGateParallelOptionsFromElsewhere(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"PARALLEL=-D parallel -j gh pr merge 1 ::: a",
		"PARALLEL=-Ix parallel gh pr view 1 ::: a",
		"export PARALLEL=-Ix; parallel gh pr view 1 ::: a",
		"env PARALLEL=-Ix parallel gh pr view 1 ::: a",
		"parallel -J prof gh pr view 1 ::: a",
		"parallel -Jprof gh pr view 1 ::: a",
		"parallel --profile prof gh pr view 1 ::: a",
		"parallel --profile=prof gh pr view 1 ::: a",
		"parallel -Z x gh pr view 1 ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, "unresolved", parallelHint)
		if strings.Contains(doc.Reason, "shell option change") {
			t.Errorf("%s: reason %q carries the shell option hint", c, doc.Reason)
		}
	}
}

// TestGateBindRootThroughParallel: parallel's configuration can turn any
// word of its command into a replace string, so no literal word fixes the
// path of a niwa line parallel runs.
func TestGateBindRootThroughParallel(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		"PARALLEL=-Igate parallel niwa gate $(cat f) ::: authority",
		"parallel niwa gate $(cat f) ::: authority",
		"parallel niwa gate explain $(cat f) ::: authority",
		"parallel niwa authority check $Y ::: a",
		"parallel timeout 30 niwa authority check $Y ::: a",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, bindRootDenial)
	}
}

// TestGateBindRootWrapperStopIsClosed: the stop at a literal niwa behind a
// wrapper applies only to wrappers that run their words as a program's
// arguments, and only to the bare word niwa.
func TestGateBindRootWrapperStopIsClosed(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{
		`ssh localhost niwa authority check $Y`,
		`echo niwa authority check $Y > f.sh`,
		`setsid niwa authority check $Y`,
		`timeout 30 /opt/x/niwa authority check $Y`,
		`timeout 30 ./niwa authority check $Y`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny, bindRootDenial)
	}
	for _, c := range []string{
		`timeout 30 niwa authority check --session "$SID"`,
		`env X=1 niwa authority check $Y`,
		`nice niwa authority check $Y`,
		`nohup niwa authority check $Y`,
		`stdbuf -oL niwa authority check $Y`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		if strings.Contains(doc.Reason, bindRootDenial) {
			t.Errorf("%s: denied by the bind rule: %s", c, doc.Reason)
		}
	}
}
