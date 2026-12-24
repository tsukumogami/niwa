package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestPass_JudgesEachUnitsWorktreesOnItsOwnPolicy judges two units in one
// pass, one holding a linked worktree and one holding none, and checks each
// unit's policy carries its own paths. A slice set once per pass would give
// the second unit the first's paths (or the first none).
func TestPass_JudgesEachUnitsWorktreesOnItsOwnPolicy(t *testing.T) {
	f := newPassFixture(t)
	other := f.addKeptUnit(t, "test-ws-other", "unpushed-work")

	wtDir := filepath.Join(f.inst, ".niwa", "worktrees")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	passGit(t, f.clone, "worktree", "add", "-q", "--detach", filepath.Join(wtDir, "wt"), "origin/main")

	var mu sync.Mutex
	seen := map[string][]string{}
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		mu.Lock()
		seen[u.InstancePath] = p.JudgedWorktrees
		mu.Unlock()
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })

	runVerdictPass(t, f, "")

	got, ok := seen[f.inst]
	if !ok || !reflect.DeepEqual(got, []string{".niwa/worktrees/wt"}) {
		t.Errorf("unit with a worktree judged with %#v (seen %t); want [.niwa/worktrees/wt]", got, ok)
	}
	got, ok = seen[other]
	if !ok || got == nil || len(got) != 0 {
		t.Errorf("unit with none judged with %#v (seen %t); want an empty non-nil slice", got, ok)
	}
}

// TestVerdictPass_WalksEachUnitForWorktreesOnce checks the verdict-only
// question names a unit's worktrees to the rule from the walk its scan made,
// and doesn't walk the whole instance again for them.
func TestVerdictPass_WalksEachUnitForWorktreesOnce(t *testing.T) {
	f := newPassFixture(t)
	var mu sync.Mutex
	walks := map[string]int{}
	prev := removalpass.FindWorktreesFunc
	removalpass.FindWorktreesFunc = func(ctx context.Context, instance string) []removal.Worktree {
		mu.Lock()
		walks[instance]++
		mu.Unlock()
		return prev(ctx, instance)
	}
	t.Cleanup(func() { removalpass.FindWorktreesFunc = prev })

	runVerdictPass(t, f, "")

	if n := walks[f.inst]; n != 1 {
		t.Errorf("the instance was walked for its worktrees %d times; want 1", n)
	}
}
