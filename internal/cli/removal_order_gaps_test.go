package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A worktree locked between the post-flip re-read and its last read-only
// check survives in place: the run reports it kept, nothing of it is in
// staging and no instance directory was removed.
func TestRemovalOrder_AWorktreeLockedAfterTheReReadIsKeptInPlace(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		// The seam: after the re-read, before the walk's own lock check.
		passGit(t, clone, "worktree", "lock", workTree)
		return prev.RemoveWorktree(instance, workTree, adminDir)
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy removed an instance holding a locked worktree")
	}
	if strings.Contains(err.Error(), "--force") {
		t.Errorf("the refusal names --force as the way out: %v", err)
	}
	assertPath(t, filepath.Join(wt, "README"), true)
	assertPath(t, filepath.Join(clone, "README"), true)
	assertPath(t, filepath.Join(inst, ".niwa", "removing"), false)
	assertPath(t, inst, true)
}

// A worktree an earlier attempt began to delete (its mark says begun, some
// files gone) is finished by the retry of niwa destroy, and the instance goes.
func TestRemovalRetry_ABegunWorktreeIsFinishedByTheNextDestroy(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	admin := filepath.Join(clone, ".git", "worktrees", filepath.Base(wt))

	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		// An attempt that began and stopped part way: the mark says begun and
		// a file of the tree is gone.
		if err := os.WriteFile(filepath.Join(adminDir, removal.WorktreeMarkName), []byte("begun\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(workTree, "README")); err != nil {
			t.Fatal(err)
		}
		return &removal.WalkStop{Path: workTree, Reason: "stopped part way"}
	})
	if err := destroyAlpha(t, root); err == nil {
		t.Fatal("the stopped attempt reported success")
	}
	removalpass.WorktreeRemover = prev
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	if got := listedAs(t, root, "alpha"); got != workspace.ListStateHalfRemoved {
		t.Fatalf("after the stop alpha lists as %q, want half-removed", got)
	}
	assertPath(t, admin, true)

	if err := destroyAlpha(t, root); err != nil {
		t.Fatalf("the retry = %v, want the instance finished", err)
	}
	assertPath(t, inst, false)
}

// A pending mark (the walk never began) is cleared on retry and the worktree
// goes through the normal verdict: work added since is kept and named.
func TestRemovalRetry_AWorktreeWithNewWorkAfterAFailedFirstDeleteIsKept(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	admin := filepath.Join(clone, ".git", "worktrees", filepath.Base(wt))

	// The marker already reads removing, as after a stopped attempt, and the
	// worktree carries a pending mark.
	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, removal.WorktreeMarkName), []byte("pending\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(wt, "new-work.txt"), "mine\n")

	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy removed a worktree holding new work")
	}
	if !strings.Contains(err.Error(), "new-work.txt") {
		t.Errorf("the refusal doesn't name the new work: %v", err)
	}
	assertPath(t, filepath.Join(wt, "new-work.txt"), true)
	assertPath(t, filepath.Join(admin, removal.WorktreeMarkName), false)
}

// Whole-workspace destroy judges a removing instance with staged remains
// without a prelude, and keeps the root.
func TestStagedRemains_WholeWorkspaceDestroyKeepsTheInstance(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(inst, ".niwa", "removing", "abc-app", "README")
	if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	err, _ := runWorkspaceDestroy(t, root)
	if err == nil {
		t.Fatal("destroy --workspace removed an instance with staged remains")
	}
	if !strings.Contains(err.Error(), "niwa destroy alpha") {
		t.Errorf("the refusal doesn't name niwa destroy alpha: %v", err)
	}
	if strings.Contains(err.Error(), "--force") {
		t.Errorf("the refusal names --force: %v", err)
	}
	assertPath(t, staged, true)
	assertPath(t, root, true)
}

// A claude rm refusal after the worktrees are gone leaves the unit listed as
// half-removed, records the disagreement on the mark, and the next pass,
// with the session removable, finishes it.
func TestPassMarked_AClaudeRmRefusalAfterTheWorktreesAreGoneIsHalfRemoved(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	wt := filepath.Join(f.inst, ".niwa", "worktrees", "wt")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "worktree", "add", "-q", wt, "-b", "wt-branch", "HEAD")
	passGit(t, f.clone, "push", "-q", "-u", "origin", "wt-branch")
	f.fake.rmErr = errors.New("claude rm: exit status 1")

	res := f.run(t)
	if res.Reaped != 0 {
		t.Fatalf("reaped %d; want the unit kept\n%s", res.Reaped, f.stderr.String())
	}
	assertPath(t, wt, false)
	assertPath(t, f.clone, true)
	if got := listedAs(t, f.root, filepath.Base(f.inst)); got != workspace.ListStateHalfRemoved {
		t.Fatalf("the unit lists as %q, want half-removed", got)
	}
	if d := f.mark().Disagreement(); d == nil || d.Step != removalpass.MarkStepClaudeRm {
		t.Fatalf("disagreement %+v; want one recorded for %s", d, removalpass.MarkStepClaudeRm)
	}

	f.fake.rmErr = nil
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("the retry reaped %d; want the half-removed unit finished\n%s", res.Reaped, f.stderr.String())
	}
	assertPath(t, f.inst, false)
}
