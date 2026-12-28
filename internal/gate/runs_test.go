package gate

import (
	"strings"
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

// Any name an answer gives can make a workflow a release, none clears it, and
// an answer with an empty one is no answer. A lookup's own reason is kept.
func TestResolveRunsNamesAndReasons(t *testing.T) {
	isRelease := shellops.Options{ReleaseWorkflows: []string{"prepare-release.yml", "Prepare Release"}}.IsReleaseWorkflow
	const ci = ".github/workflows/ci.yml"
	for _, tc := range []struct {
		name   string
		info   RunInfo
		ok     bool
		kind   shellops.Kind // "" when the operation is dropped
		reason string
	}{
		{"CI under two names", RunInfo{Path: ci, Name: "CI", Also: []string{"Tests"}}, true, "", ""},
		{"a release by another name", RunInfo{Path: ci, Name: "CI", Also: []string{"Tests", "Prepare Release"}}, true, shellops.ReleaseWorkflow, ""},
		{"a release by its name only", RunInfo{Path: ci, Name: "Prepare Release", Also: []string{"CI"}}, true, shellops.ReleaseWorkflow, ""},
		{"no name", RunInfo{Path: ci}, true, shellops.Unresolved, ReasonRunAnswer},
		{"no path", RunInfo{Name: "CI"}, true, shellops.Unresolved, ReasonRunAnswer},
		{"an empty other name", RunInfo{Path: ci, Name: "CI", Also: []string{""}}, true, shellops.Unresolved, ReasonRunAnswer},
		{"nothing", RunInfo{}, true, shellops.Unresolved, ReasonRunAnswer},
		{"out of time", RunInfo{Reason: ReasonRunTimeLimit}, false, shellops.Unresolved, ReasonRunTimeLimit},
		{"no reason given", RunInfo{}, false, shellops.Unresolved, ReasonRunLookup},
		{"refused with names", RunInfo{Path: ci, Name: "CI", Reason: ReasonRunLimit}, false, shellops.Unresolved, ReasonRunLimit},
	} {
		op := shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
			Reason: shellops.ReasonUnlistedWorkflow, Run: &shellops.RunTarget{ID: "1", Repo: "o/r"}}
		got := ResolveRuns([]shellops.Operation{op}, func(shellops.RunTarget) (RunInfo, bool) { return tc.info, tc.ok }, isRelease)
		if tc.kind == "" {
			if len(got) != 0 {
				t.Errorf("%s: got %v, want nothing left", tc.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Kind != tc.kind || got[0].Reason != tc.reason || got[0].Run != nil {
			t.Errorf("%s: got %+v, want one %s (%s)", tc.name, got, tc.kind, tc.reason)
		}
	}
}

// refusedLookup is the reason cmd gets when its lookup failed with info.
func refusedLookup(t *testing.T, cmd string, info RunInfo) string {
	t.Helper()
	in, looked := classify(cmd, Floor()), 0
	in.Operations = ResolveRuns(in.Operations, func(shellops.RunTarget) (RunInfo, bool) {
		looked++
		return info, false
	}, Floor().ShellopsOptions().IsReleaseWorkflow)
	if looked != 1 {
		t.Fatalf("%s: looked up %d times, want 1", cmd, looked)
	}
	v := Decide(in, Floor(), binder(notDispatched(true)), "bypassPermissions")
	wantVerdict(t, cmd, v, VerdictDeny, "unresolved ("+info.Reason+"); could be release-workflow; ")
	return v.Reason
}

// A lookup whose answers don't settle the workflow gets the hint for its own
// form: only a dispatch is told about a file.
func TestRunAnswerHintFitsTheCommand(t *testing.T) {
	const file = "the gate can't read the file"
	for cmd, rerun := range map[string]bool{
		"gh run rerun 123 -R o/r":                                                true,
		"gh run rerun --job 77 -R o/r":                                           true,
		"gh api -X POST repos/o/r/actions/runs/7/rerun":                          true,
		"gh api -X POST repos/o/r/actions/jobs/7/rerun":                          true,
		"gh workflow run x.yml -R o/r --ref rerun":                               false,
		"gh api -X POST repos/o/r/actions/workflows/x.yml/dispatches -f ref=dev": false,
	} {
		got := refusedLookup(t, cmd, RunInfo{Reason: ReasonRunAnswer})
		if strings.Contains(got, file) == rerun || strings.Contains(got, "a session holding cut-release can run it") != rerun {
			t.Errorf("%s: reason %q has the other form's hint", cmd, got)
		}
	}
}

// A re-run or dispatch that isn't looked up gets the hint for its own form:
// a re-run has no place for a workflow's file, nor a repository dispatch.
func TestUnlistedHintFitsTheCommand(t *testing.T) {
	rerun := []string{"one run or one --job by its id in digits", "OWNER/REPO", "nothing around it", "no variable"}
	dispatch := []string{"the workflow by its file (x.yml)", "OWNER/REPO", "nothing around it"}
	for cmd, want := range map[string][]string{
		"gh run rerun 123 --repo o/r --failed && echo done":                        rerun,
		`gh run rerun "$ID" -R o/r`:                                                rerun,
		"gh run rerun":                                                             rerun,
		"GH_REPO=x/y gh run rerun 123":                                             rerun,
		"sudo gh run rerun --job 77 -R o/r":                                        rerun,
		"gh api -X POST repos/o/r/actions/runs/latest/rerun":                       rerun,
		"gh api -X POST repos/o/r/actions/jobs/7/rerun; true":                      rerun,
		"gh api -X POST repos/o/r/actions/runs/7/rerun-failed-jobs; true":          rerun,
		"gh api -X POST https://api.github.com/repos/o/r/actions/runs/7/rerun":     append([]string{"no https:// address"}, rerun...),
		"gh workflow run 4242":                                                     dispatch,
		"gh workflow run x.yml --ref rerun; true":                                  dispatch,
		"gh api -X POST repos/o/r/actions/runs/7/rerun/; true":                     rerun,
		"gh workflow run Nightly -f a=rerun":                                       dispatch,
		`gh workflow run x.yml --ref "$B"`:                                         append([]string{"any branch once by its plain ASCII name"}, dispatch...),
		"gh api -X POST repos/o/r/actions/workflows/4242/dispatches -f ref=dev":    dispatch,
		"gh api -X POST repos/o/r/actions/workflows/x.yml/dispatches --input b.js": append([]string{"any field written out"}, dispatch...),
		"gh api -X POST repos/o/r/dispatches -f event_type=x":                      {"a repository dispatch can start any workflow", "gh workflow run x.yml"},
	} {
		v := decideCmd(cmd, Floor(), notDispatched(true), "bypassPermissions")
		wantVerdict(t, cmd, v, VerdictDeny, "unresolved (unlisted-workflow); could be release-workflow; ")
		for _, w := range want {
			if !strings.Contains(v.Reason, w) {
				t.Errorf("%s: reason %q lacks %q", cmd, v.Reason, w)
			}
		}
	}
}

// The reason of a re-run or a dispatch the gate refuses is under MaxReason
// whatever the cause, so no hint is cut.
func TestRunReasonsAreWhole(t *testing.T) {
	for cmd, target := range map[string]*shellops.RunTarget{
		"gh run rerun 1":              {ID: "1"},
		"gh run rerun --job 7":        {ID: "7", Job: true},
		"gh workflow run x.yml":       {Workflow: "x.yml"},
		"gh api repos/o/r/dispatches": nil,
	} {
		for _, why := range []string{
			shellops.ReasonUnlistedWorkflow, ReasonRunLookup, ReasonRunNotFound, ReasonRunTimeLimit, ReasonRunAnswer, ReasonRunLimit,
		} {
			op := shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
				Reason: why, Argv: strings.Fields(cmd), LookedUp: target}
			if r := unresolvedReason(op, true); len(r) >= MaxReason || strings.Count(r, "; ") < 2 {
				t.Errorf("%s, %s: a reason of %d bytes, want a hint and under %d: %s", cmd, why, len(r), MaxReason, r)
			}
		}
	}
	// Only a job's re-run can go by its run's id instead.
	byRun := "gh run rerun <run id> --failed"
	for _, tc := range []struct {
		cmd, why, want string
		has            bool
	}{
		{"gh run rerun 1 -R o/r", ReasonRunAnswer, "or the run has no jobs", true},
		{"gh run rerun 1 -R o/r", ReasonRunAnswer, "a new push or dispatch can start a fresh run", true},
		{"gh run rerun --job 7 -R o/r", ReasonRunTimeLimit, byRun, true},
		{"gh run rerun -dj7 -R o/r", ReasonRunTimeLimit, byRun, true},
		{"gh api -X POST repos/o/r/actions/jobs/7/rerun", ReasonRunTimeLimit, byRun, true},
		{"gh run rerun 1 -R o/r", ReasonRunTimeLimit, byRun, false},
		{"gh workflow run x.yml -R o/r", ReasonRunTimeLimit, byRun, false},
	} {
		if r := refusedLookup(t, tc.cmd, RunInfo{Reason: tc.why}); strings.Contains(r, tc.want) != tc.has || len(r) >= MaxReason {
			t.Errorf("%s, %s: reason %q, want %q in it: %v", tc.cmd, tc.why, r, tc.want, tc.has)
		}
	}
	op := shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow}, Reason: ReasonRunNotFound,
		NoFile: true, LookedUp: &shellops.RunTarget{Workflow: strings.Repeat("w", 200) + ".yml", Ref: "start/" + strings.Repeat("r", 200) + "/end"}}
	if r := unresolvedReason(op, true); len(r) >= MaxReason || !strings.Contains(r, `.yml" on a branch`) || !strings.Contains(r, `"start/`) || !strings.Contains(r, `/end"; `) {
		t.Errorf("long names: a reason of %d bytes, want both ends of each name and under %d: %s", len(r), MaxReason, r)
	}
}
