package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
)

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
