package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mounts"
)

// unseenFixture is a worktree of a session, with a submodule at each of names that
// has no repository, and a baseline that says nothing changed.
func unseenFixture(t *testing.T, names ...string) (root string, st SessionLifecycleState) {
	t.Helper()
	root, _, sid := newRemoverSession(t)
	sessions := filepath.Join(root, ".niwa", "sessions")
	st, err := ReadSessionLifecycleState(sessions, sid)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := runCmd("git", append([]string{"-C", st.WorktreePath, "-c", "user.email=test@test.com", "-c", "user.name=Test"}, args...)...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	head := git("rev-parse", "HEAD")
	for _, name := range names {
		git("update-index", "--add", "--cacheinfo", "160000,"+head+","+name)
		if err := os.MkdirAll(filepath.Join(st.WorktreePath, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git("commit", "-q", "--allow-empty", "-m", "submodules")
	st.BaseCommit = git("rev-parse", "HEAD")
	ignored, err := FingerprintIgnoredFiles(context.Background(), st.WorktreePath, StdGitInvoker{})
	if err != nil {
		t.Fatal(err)
	}
	st.IgnoredFingerprints = &ignored
	if err := WriteSessionLifecycleState(sessions, st); err != nil {
		t.Fatal(err)
	}
	return root, st
}

// unseenJudges are the two checks that ask for files in a submodule's folder. Each
// returns why the worktree keeps, or "" with a nil error when nothing does.
var unseenJudges = map[string]func(root string, st SessionLifecycleState, git GitInvoker) (string, error){
	"unchanged": func(_ string, st SessionLifecycleState, git GitInvoker) (string, error) {
		_, why, err := WorktreeUnchanged(context.Background(), st, git)
		return why, err
	},
	"unforced destroy": func(root string, st SessionLifecycleState, git GitInvoker) (string, error) {
		_, err := DestroySession(context.Background(), root, st.SessionID, false, git, DiscardingGitWorktreeRemover{Ctx: context.Background(), Git: git})
		if errors.Is(err, ErrWorktreeDirty) {
			return err.Error(), nil
		}
		return "", err
	},
}

func TestUnseenSubmoduleFiles_BothChecksKeep(t *testing.T) {
	for name, judge := range unseenJudges {
		t.Run(name, func(t *testing.T) {
			root, st := unseenFixture(t, "sub")
			notes := filepath.Join(st.WorktreePath, "sub", "notes.txt")
			if err := os.WriteFile(notes, []byte("notes\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			why, err := judge(root, st, StdGitInvoker{})
			if err != nil || !strings.Contains(why, "where a submodule has no repository: sub/") {
				t.Errorf("kept for %q (%v)", why, err)
			}
			if err := os.Remove(notes); err != nil {
				t.Fatalf("the file is gone: %v", err)
			}
			if why, err := judge(root, st, StdGitInvoker{}); why != "" || err != nil {
				t.Errorf("an empty folder keeps: %q (%v)", why, err)
			}
		})
	}
}

func TestUnseenSubmoduleFiles_AFolderThatCannotBeReadKeeps(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads it")
	}
	for name, judge := range unseenJudges {
		t.Run(name, func(t *testing.T) {
			root, st := unseenFixture(t, "sub")
			sub := filepath.Join(st.WorktreePath, "sub")
			if err := os.Chmod(sub, 0o300); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(sub, 0o755) })
			if why, err := judge(root, st, StdGitInvoker{}); err == nil {
				t.Errorf("no error, and kept for %q", why)
			}
			if _, err := os.Stat(sub); err != nil {
				t.Errorf("the folder is gone: %v", err)
			}
		})
	}
}

// failingIndex fails the read of the index that lists the submodules.
type failingIndex struct{ StdGitInvoker }

func (f failingIndex) CommandContext(ctx context.Context, args ...string) *exec.Cmd {
	if strings.Contains(strings.Join(args, " "), "ls-files -s") {
		return exec.CommandContext(ctx, "false")
	}
	return f.StdGitInvoker.CommandContext(ctx, args...)
}

func TestUnseenSubmoduleFiles_AnIndexThatCannotBeReadKeeps(t *testing.T) {
	for name, judge := range unseenJudges {
		t.Run(name, func(t *testing.T) {
			root, st := unseenFixture(t, "sub")
			if why, err := judge(root, st, failingIndex{}); err == nil {
				t.Errorf("no error, and kept for %q", why)
			}
			if _, err := os.Stat(st.WorktreePath); err != nil {
				t.Errorf("the worktree is gone: %v", err)
			}
		})
	}
}

func TestUnseenSubmoduleFiles_NamesFiveAndCountsTheRest(t *testing.T) {
	names := []string{"a\x1b[31m"}
	for i := range 6 {
		names = append(names, fmt.Sprintf("b%d", i))
	}
	_, st := unseenFixture(t, names...)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(st.WorktreePath, name, "f"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := unseenSubmoduleFiles(context.Background(), st.WorktreePath, StdGitInvoker{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "b0/, b1/, b2/, b3/ and 2 more") || strings.Contains(got, "\x1b") {
		t.Errorf("got %q", got)
	}
}

// Files in a folder mounted over the submodule's are no reason to offer --force,
// which doesn't let go of a mount.
func TestUnseenSubmoduleFiles_AMountIsNamedAsOne(t *testing.T) {
	root, st := unseenFixture(t, "sub")
	sub := filepath.Join(st.WorktreePath, "sub")
	if err := os.WriteFile(filepath.Join(sub, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	defer mounts.SetListForTest(func() ([]string, error) { return []string{"/", sub}, nil })()
	why, err := unseenJudges["unforced destroy"](root, st, StdGitInvoker{})
	if err == nil || !strings.Contains(err.Error(), "unmount "+sub+" first") {
		t.Errorf("kept for %q (%v)", why, err)
	}
}

func TestDestroySession_AStatusNiwaDoesNotKnowIsNotAnEnd(t *testing.T) {
	root, st := unseenFixture(t)
	st.Status = "paused"
	if err := WriteSessionLifecycleState(filepath.Join(root, ".niwa", "sessions"), st); err != nil {
		t.Fatal(err)
	}
	if id, found, err := LiveAt(root, st.WorktreePath); id != st.SessionID || !found || err != nil {
		t.Errorf("LiveAt = %q, %v, %v", id, found, err)
	}
	if why, err := unseenJudges["unforced destroy"](root, st, StdGitInvoker{}); why != "" || err != nil {
		t.Errorf("kept for %q (%v)", why, err)
	}
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

func TestDestroySession_AnAbandonedRecordLeavesTheFolder(t *testing.T) {
	root, st := unseenFixture(t)
	st.Status = SessionStatusAbandoned
	if err := WriteSessionLifecycleState(filepath.Join(root, ".niwa", "sessions"), st); err != nil {
		t.Fatal(err)
	}
	if why, err := unseenJudges["unforced destroy"](root, st, StdGitInvoker{}); why != "" || err != nil {
		t.Errorf("kept for %q (%v)", why, err)
	}
	if _, err := os.Stat(st.WorktreePath); err != nil {
		t.Errorf("the folder went: %v", err)
	}
}
