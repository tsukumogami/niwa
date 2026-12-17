package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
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
	prev := evaluateFunc
	evaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		mu.Lock()
		seen[u.InstancePath] = p.JudgedWorktrees
		mu.Unlock()
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { evaluateFunc = prev })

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
