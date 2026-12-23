package removal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// plantMark writes the worktree mark file into the fixture's admin directory.
func (f wtFixture) plantMark(t *testing.T, state string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.admin, WorktreeMarkName), []byte(state+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f wtFixture) markPresent() bool {
	_, err := os.Lstat(filepath.Join(f.admin, WorktreeMarkName))
	return err == nil
}

func assertGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
}

// A begun worktree stopped in the middle of its walk (some files gone, the
// .git file still present) is finished: tree, admin directory and all.
func TestFinishMarkedWorktrees_ABegunTreeStoppedMidWalkIsFinished(t *testing.T) {
	f := newWorktreeFixture(t)
	f.plantMark(t, markBegun)
	if err := os.RemoveAll(filepath.Join(f.wt, "deep")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.wt, "README")); err != nil {
		t.Fatal(err)
	}
	done, err := FinishMarkedWorktrees(f.instance)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if len(done) != 1 {
		t.Errorf("finished %v, want the one worktree", done)
	}
	assertGone(t, f.wt, f.admin)
	if _, err := os.Stat(filepath.Join(f.clone, "README")); err != nil {
		t.Errorf("the clone lost a file: %v", err)
	}
}

// A begun worktree whose tree is gone (the stop fell between the tree's
// removal and its admin directory's) is finished from the admin directory,
// with no scan error for a prunable worktree afterwards.
func TestFinishMarkedWorktrees_ABegunTreeThatIsGoneIsFinishedFromTheAdminDirectory(t *testing.T) {
	f := newWorktreeFixture(t)
	f.plantMark(t, markBegun)
	if err := os.RemoveAll(f.wt); err != nil {
		t.Fatal(err)
	}
	if _, err := FinishMarkedWorktrees(f.instance); err != nil {
		t.Fatalf("finish: %v", err)
	}
	assertGone(t, f.admin)
}

// A begun tree that lost its .git file but still holds an empty directory is
// finished from the admin directory too.
func TestFinishMarkedWorktrees_ABegunTreeWithoutItsGitFileIsFinished(t *testing.T) {
	f := newWorktreeFixture(t)
	f.plantMark(t, markBegun)
	if err := os.RemoveAll(filepath.Join(f.wt, "deep")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"README", ".git"} {
		if err := os.Remove(filepath.Join(f.wt, n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := FinishMarkedWorktrees(f.instance); err != nil {
		t.Fatalf("finish: %v", err)
	}
	assertGone(t, f.wt, f.admin)
}

// A locked admin directory is kept on the retry, tree and all.
func TestFinishMarkedWorktrees_ALockedAdminDirectoryIsKept(t *testing.T) {
	f := newWorktreeFixture(t)
	gitRun(t, f.clone, "worktree", "lock", f.wt)
	f.plantMark(t, markBegun)
	_, err := FinishMarkedWorktrees(f.instance)
	wantStop(t, err, "the worktree is locked", false)
	f.assertKept(t)
}

// A pending mark never finishes a worktree: it is cleared and the tree stays
// for the normal worktree verdict, including a file added after the mark.
func TestFinishMarkedWorktrees_APendingMarkIsClearedAndTheTreeKept(t *testing.T) {
	f := newWorktreeFixture(t)
	f.plantMark(t, markPending)
	if err := os.WriteFile(filepath.Join(f.wt, "new.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	done, err := FinishMarkedWorktrees(f.instance)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if len(done) != 0 {
		t.Errorf("finished %v, want none", done)
	}
	if f.markPresent() {
		t.Error("the pending mark should be cleared")
	}
	f.assertKept(t)
	if _, err := os.Stat(filepath.Join(f.wt, "new.txt")); err != nil {
		t.Errorf("the file added after the mark was removed: %v", err)
	}
}

// ClearPendingMarks clears pending marks and leaves begun ones.
func TestClearPendingMarks_LeavesABegunMark(t *testing.T) {
	f := newWorktreeFixture(t)
	f.plantMark(t, markPending)
	if err := ClearPendingMarks(f.instance); err != nil {
		t.Fatal(err)
	}
	if f.markPresent() {
		t.Error("a pending mark should be cleared")
	}
	f.plantMark(t, markBegun)
	if err := ClearPendingMarks(f.instance); err != nil {
		t.Fatal(err)
	}
	if !f.markPresent() {
		t.Error("a begun mark must stay")
	}
}

// The walk through the no-follow remover removes a clean worktree and its
// mark with it; a walk whose first delete fails (nothing removed) clears the
// mark, so the next attempt judges the worktree as any other.
func TestNoFollowRemover_MarksThenClearsWhenTheFirstDeleteFails(t *testing.T) {
	t.Run("a clean removal", func(t *testing.T) {
		f := newWorktreeFixture(t)
		if err := NoFollowRemover.RemoveWorktree(f.instance, f.wt, f.admin); err != nil {
			t.Fatal(err)
		}
		assertGone(t, f.wt, f.admin)
	})
	t.Run("the first delete fails", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("a directory's mode doesn't stop root deleting in it")
		}
		f := newWorktreeFixture(t)
		if err := os.Chmod(f.wt, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.wt, 0o755) })
		_ = NoFollowRemover.RemoveWorktree(f.instance, f.wt, f.admin)
		if f.markPresent() {
			t.Error("the mark must be cleared when nothing was removed")
		}
		if _, err := os.Lstat(filepath.Join(f.wt, "README")); err != nil {
			t.Errorf("the tree lost a file: %v", err)
		}
	})
	t.Run("a mark that can't be written deletes nothing", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("a directory's mode doesn't stop root writing in it")
		}
		f := newWorktreeFixture(t)
		if err := os.Chmod(f.admin, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.admin, 0o755) })
		err := NoFollowRemover.RemoveWorktree(f.instance, f.wt, f.admin)
		wantStop(t, err, "couldn't be marked for removal", false)
		if _, err := os.Lstat(filepath.Join(f.wt, "README")); err != nil {
			t.Errorf("the tree lost a file: %v", err)
		}
	})
}
