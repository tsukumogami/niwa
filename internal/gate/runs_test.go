package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// DecideRuns skips the lookup only when every outcome it could give agrees.
// With release-workflow mapped to deny, an undispatched session is asked
// about an unresolved re-run, and about the rest of this line, whether the
// re-run is CI or still unresolved; a release run is refused. So the lookup
// runs, and the release it finds decides the line.
func TestDecideRunsLooksUpWhenReleaseIsStricter(t *testing.T) {
	p := Floor()
	p.Operations[shellops.ReleaseWorkflow] = Deny
	in := Input{Operations: []shellops.Operation{
		{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
			Reason: shellops.ReasonUnlistedWorkflow, Run: &shellops.RunTarget{ID: "123", Repo: "o/r"}},
		{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
			Reason: shellops.ReasonUnlistedWorkflow},
	}}
	looked := 0
	lookup := func() RunLookup {
		return func(shellops.RunTarget) (RunInfo, bool) {
			looked++
			return RunInfo{Path: ".github/workflows/prepare-release.yml", Name: "Release"}, true
		}
	}
	_, v := DecideRuns(in, p, binder(notDispatched(false)), "default", lookup)
	wantVerdict(t, "release found", v, VerdictDeny, "release-workflow is mapped to deny")
	if looked != 1 {
		t.Errorf("looked up %d times, want 1", looked)
	}
}

func TestResolveRuns(t *testing.T) {
	rerun := func(id string) shellops.Operation {
		return shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
			Reason: shellops.ReasonUnlistedWorkflow, Run: &shellops.RunTarget{ID: id, Repo: "o/r"}}
	}
	unnamed := rerun("")
	unnamed.Run = nil
	merge := shellops.Operation{Kind: shellops.PRMerge}
	runs := map[string]RunInfo{
		"1": {Path: ".github/workflows/ci.yml", Name: "CI"},
		"2": {Path: ".github/workflows/prepare-release.yml", Name: "Release"},
		"3": {Path: ".github/workflows/cut.yml", Name: "Prepare Release"},
	}
	lookup := func(t shellops.RunTarget) (RunInfo, bool) {
		i, ok := runs[t.ID]
		return i, ok
	}
	isRelease := shellops.Options{ReleaseWorkflows: []string{"prepare-release.yml", "Prepare Release"}}.IsReleaseWorkflow

	got := ResolveRuns([]shellops.Operation{merge, rerun("1"), rerun("2"), rerun("3"), rerun("4"), unnamed}, lookup, isRelease)
	want := []struct {
		kind   shellops.Kind
		reason string
	}{
		{shellops.PRMerge, ""},
		{shellops.ReleaseWorkflow, ""},
		{shellops.ReleaseWorkflow, ""},
		{shellops.Unresolved, ReasonRunLookup},
		{shellops.Unresolved, shellops.ReasonUnlistedWorkflow},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d operations %v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Reason != w.reason || got[i].Run != nil {
			t.Errorf("operation %d: %s (%s, run %v), want %s (%s, no run)", i, got[i].Kind, got[i].Reason, got[i].Run, w.kind, w.reason)
		}
	}
	if got[3].CouldBe[0] != shellops.ReleaseWorkflow {
		t.Errorf("a failed lookup could be %v, want release-workflow", got[3].CouldBe)
	}
}
