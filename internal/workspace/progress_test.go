package workspace

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// recordingSink keeps every call as one line, in call order.
type recordingSink struct {
	calls []string
}

func (s *recordingSink) StepStarted(step string) {
	s.calls = append(s.calls, "step-started "+step)
}

func (s *recordingSink) StepFinished(step string, ok bool) {
	s.calls = append(s.calls, fmt.Sprintf("step-finished %s %t", step, ok))
}

func (s *recordingSink) Repos(names []string) {
	s.calls = append(s.calls, "repos "+strings.Join(names, ","))
}

func (s *recordingSink) RepoStarted(name string) {
	s.calls = append(s.calls, "repo-started "+name)
}

func (s *recordingSink) RepoFinished(name, outcome, reason, detail string) {
	s.calls = append(s.calls, fmt.Sprintf("repo-finished %s %s %q %q", name, outcome, reason, detail))
}

// The sink hears the clone step open, the repository list, each repository's
// start before its finish, and the hand-off to the content step, in that
// order.
func TestCreateWith_ReportsTheCloneStep(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta", "gamma"}, nil)
	sink := &recordingSink{}

	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{Progress: sink})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	if outcome.InstanceRoot == "" {
		t.Fatal("CreateWith returned no instance root on success")
	}

	calls := sink.calls
	if len(calls) < 2 || calls[0] != "step-started clone" {
		t.Fatalf("the first call is not the clone step's start: %q", calls)
	}
	reposAt := -1
	for i, c := range calls {
		if strings.HasPrefix(c, "repos ") {
			if reposAt >= 0 {
				t.Fatalf("repos reported twice: %q", calls)
			}
			reposAt = i
		}
	}
	if reposAt != 1 {
		t.Fatalf("the repository list is not the second call: %q", calls)
	}
	listed := strings.Split(strings.TrimPrefix(calls[reposAt], "repos "), ",")
	sort.Strings(listed)
	if strings.Join(listed, ",") != "alpha,beta,gamma" {
		t.Errorf("repos listed %q, want alpha, beta and gamma", listed)
	}

	n := len(calls)
	if calls[n-2] != "step-finished clone true" || calls[n-1] != "step-started content" {
		t.Fatalf("the calls don't end with the clone step's finish and the content step's start: %q", calls)
	}

	started := map[string]int{}
	finished := map[string]int{}
	for i, c := range calls[reposAt+1 : n-2] {
		f := strings.Fields(c)
		switch f[0] {
		case "repo-started":
			started[f[1]] = i
		case "repo-finished":
			finished[f[1]] = i
			if f[2] != OutcomeCloned || f[3] != `""` || f[4] != `""` {
				t.Errorf("repo %s finished as %q, want cloned with no reason or detail", f[1], c)
			}
		default:
			t.Errorf("unexpected call inside the clone step: %q", c)
		}
	}
	for _, name := range []string{"alpha", "beta", "gamma"} {
		s, okS := started[name]
		f, okF := finished[name]
		if !okS || !okF {
			t.Errorf("repo %s: started=%t finished=%t, want both", name, okS, okF)
			continue
		}
		if s > f {
			t.Errorf("repo %s finished before it started: %q", name, calls)
		}
	}
}

// Create is CreateWith with zero options: the same instance, the same
// summary line, and no sink to call.
func TestCreate_MakesWhatCreateWithZeroOptionsMakes(t *testing.T) {
	viaCreate := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	root, err := viaCreate.applier.Create(context.Background(), viaCreate.cfg, viaCreate.niwaDir, viaCreate.workspaceRoot, viaCreate.instanceName)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	viaWith := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	outcome, err := viaWith.applier.CreateWith(context.Background(), viaWith.cfg, viaWith.niwaDir, viaWith.workspaceRoot, viaWith.instanceName, CreateOptions{})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}

	if strings.TrimPrefix(root, viaCreate.workspaceRoot) != strings.TrimPrefix(outcome.InstanceRoot, viaWith.workspaceRoot) {
		t.Errorf("Create made %s, CreateWith made %s", root, outcome.InstanceRoot)
	}
	for _, h := range []*setupVerdictHarness{viaCreate, viaWith} {
		perm := permanentOutput(h.out.String())
		if !strings.Contains(perm, "created myws (2 repos)") {
			t.Errorf("summary line missing from:\n%s", perm)
		}
	}
}
