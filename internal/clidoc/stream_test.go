package clidoc

import "testing"

// Each event carries only its own members, in the order the reference page's
// stream example shows them.
func TestProgressLinesEncodeTheirOwnMembers(t *testing.T) {
	for _, c := range []struct {
		doc  Progress
		want string
	}{
		{
			Progress{Schema: KindCreateProgress, Event: EventStepStarted, Step: StepConfig},
			`{"schema":"niwa.create.progress/v1","event":"step-started","step":"config"}` + "\n",
		},
		{
			Progress{Schema: KindCreateProgress, Event: EventStepFinished, Step: StepClone, Result: ResultOK},
			`{"schema":"niwa.create.progress/v1","event":"step-finished","step":"clone","result":"ok"}` + "\n",
		},
		{
			Progress{Schema: KindCreateProgress, Event: EventRepos, Step: StepClone, Repos: []string{"api", "web"}},
			`{"schema":"niwa.create.progress/v1","event":"repos","step":"clone","repos":["api","web"]}` + "\n",
		},
		{
			Progress{Schema: KindCreateProgress, Event: EventRepoStarted, Step: StepClone, Repo: "api"},
			`{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"api"}` + "\n",
		},
		{
			Progress{Schema: KindCreateProgress, Event: EventRepoFinished, Step: StepClone, Repo: "api", Outcome: OutcomeCloned},
			`{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"api","outcome":"cloned"}` + "\n",
		},
	} {
		if got := encodeString(t, c.doc); got != c.want {
			t.Errorf("encoded %q, want %q", got, c.want)
		}
	}
}

// A cloned repository's entry in a final result has no reason and no detail.
func TestWorkspaceMakeEncodesInFieldOrder(t *testing.T) {
	doc := WorkspaceMake{
		Schema:        KindWorkspaceMake,
		Workspace:     "acme",
		WorkspaceRoot: "/home/u/acme",
		InstanceName:  "acme",
		InstancePath:  "/home/u/acme/acme",
		Repos:         []RepoResult{{Name: "api", Group: "repos", Outcome: OutcomeCloned}},
	}
	want := `{"schema":"niwa.workspace.make/v1","workspace":"acme","workspace_root":"/home/u/acme","instance_name":"acme","instance_path":"/home/u/acme/acme","repos":[{"name":"api","group":"repos","outcome":"cloned"}]}` + "\n"
	if got := encodeString(t, doc); got != want {
		t.Errorf("encoded %q, want %q", got, want)
	}
}

// A retry result keeps its fields in the page's order, and a failed entry
// carries its reason and detail.
func TestWorkspaceRetryEncodesInFieldOrder(t *testing.T) {
	doc := WorkspaceRetry{
		Schema:        KindWorkspaceRetry,
		WorkspaceRoot: "/home/u/acme",
		InstanceName:  "acme",
		InstancePath:  "/home/u/acme/acme",
		Repo:          "web",
		Repos: []RepoResult{
			{Name: "api", Group: "repos", Outcome: OutcomeNotTried},
			{Name: "web", Group: "repos", Outcome: OutcomeFailed, Reason: CloneReasonNetwork, Detail: "fatal: unable to access"},
		},
	}
	want := `{"schema":"niwa.workspace.retry/v1","workspace_root":"/home/u/acme","instance_name":"acme","instance_path":"/home/u/acme/acme","repo":"web","repos":[{"name":"api","group":"repos","outcome":"not-tried"},{"name":"web","group":"repos","outcome":"failed","reason":"network","detail":"fatal: unable to access"}]}` + "\n"
	if got := encodeString(t, doc); got != want {
		t.Errorf("encoded %q, want %q", got, want)
	}
}

// The incomplete status is a value no other exit status in the set shares.
func TestExitIncompleteIsDistinct(t *testing.T) {
	seen := map[int]bool{}
	for _, code := range ExitStatuses() {
		if seen[code] {
			t.Errorf("exit status %d is listed twice", code)
		}
		seen[code] = true
	}
	if ExitIncomplete != 7 {
		t.Errorf("ExitIncomplete = %d, want 7", ExitIncomplete)
	}
}
