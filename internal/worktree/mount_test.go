package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mounts"
)

// git worktree remove --force empties a folder mounted in the worktree, so
// neither remover that runs it may get that far.
func TestGitRemoversStopAtAMount(t *testing.T) {
	root, repoPath, sid := newRemoverSession(t)
	st, err := ReadSessionLifecycleState(filepath.Join(root, ".niwa", "sessions"), sid)
	if err != nil {
		t.Fatal(err)
	}
	admin := worktreeAdminDir(repoPath, st.WorktreePath)
	seq := &sequence{}
	git := loggingInvoker{seq: seq}
	discarding := DiscardingGitWorktreeRemover{Ctx: context.Background(), Git: git}
	stops := func(name string, remover WorktreeRemover, workTree, point string) {
		t.Helper()
		if err := os.MkdirAll(point, 0o755); err != nil {
			t.Fatal(err)
		}
		restore := mounts.SetListForTest(func() ([]string, error) { return []string{"/", point}, nil })
		defer restore()
		if err := remover.RemoveWorktree(root, workTree, admin); err == nil || !strings.Contains(err.Error(), "unmount "+point+" first") {
			t.Errorf("%s: %v; want a stop at %s", name, err, point)
		}
		if len(seq.events) != 0 {
			t.Errorf("%s: git ran: %q", name, seq.events)
		}
		if _, err := os.Lstat(point); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	stops("in the worktree", discarding, st.WorktreePath, filepath.Join(st.WorktreePath, "disk"))
	stops("in its admin directory", discarding, st.WorktreePath, filepath.Join(admin, "logs"))

	// One that is gone already has nothing mounted in it, and git clears the
	// admin directory it left.
	if err := os.RemoveAll(st.WorktreePath); err != nil {
		t.Fatal(err)
	}
	stops("a gone worktree's admin directory", GoneWorktreeRemover{Ctx: context.Background(), Git: git}, st.WorktreePath, filepath.Join(admin, "logs"))
	if err := discarding.RemoveWorktree(root, st.WorktreePath, admin); err != nil || len(seq.events) != 1 {
		t.Errorf("a gone worktree: %v, git ran %q; want one git call and no error", err, seq.events)
	}
}
