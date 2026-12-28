package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// worktreeWithSubmodule is an instance whose clone has a linked worktree with a
// submodule checked out in it, everything pushed. It returns the root, the
// worktree and the submodule's repository in the clone's .git folder.
func worktreeWithSubmodule(t *testing.T) (root, tree, store string) {
	t.Helper()
	root, inst, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	nameSubmoduleRemote(t, root, sub)
	passGit(t, clone, "config", "submodule.sub.url", strings.TrimSpace(passGitOut(t, sub, "remote", "get-url", "origin")))
	passGit(t, clone, "push", "-q", "origin", "HEAD:main")
	passGit(t, clone, "fetch", "-q")
	tree = filepath.Join(inst, ".niwa", "worktrees", "wt")
	passGit(t, clone, "worktree", "add", "-q", "--detach", tree)
	passGit(t, tree, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	return root, tree, filepath.Join(clone, ".git", "worktrees", "wt", "modules", "sub")
}

// niwa removes a linked worktree before the instance, and that step enters no
// repository. So a worktree with a submodule in it refuses the reset, also with
// everything pushed.
func TestResetCheck_AWorktreeWithACheckedOutSubmoduleIsRefused(t *testing.T) {
	root, _, _ := worktreeWithSubmodule(t)
	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "a repository at .niwa/worktrees/wt/sub/.git")
}

func TestResetCheck_AWorktreeWithASubmodulePutAwayIsRefused(t *testing.T) {
	root, tree, _ := worktreeWithSubmodule(t)
	passGit(t, tree, "submodule", "deinit", "-q", "sub")
	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr,
		"a repository at app/.git/worktrees/wt/modules/sub",
		"check repository app/.git/worktrees/wt/modules/sub: ")
}

// The guide's way past that refusal: see that the submodule holds nothing, put it
// away without -f, and delete its repository.
func TestResetCheck_AWorktreeGoesOnceItsSubmodulesRepositoryIsDeleted(t *testing.T) {
	root, tree, store := worktreeWithSubmodule(t)
	sub := filepath.Join(tree, "sub")
	for _, look := range [][]string{
		{"status", "--short", "--ignored", "--untracked-files=normal"},
		{"diff-index", "--cached", "HEAD"},
		{"log", "--oneline", "--reflog", "--all", "HEAD", "--not", "--remotes"},
	} {
		if out := passGitOut(t, sub, look...); out != "" {
			t.Fatalf("git %s: %s", strings.Join(look, " "), out)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(passGitOut(t, sub, "ls-files", "-v")), "\n") {
		if !strings.HasPrefix(line, "H") {
			t.Fatalf("git ls-files -v: %s", line)
		}
	}
	gitDir := strings.TrimSpace(passGitOut(t, tree, "rev-parse", "--git-dir"))
	if got := filepath.Join(gitDir, "modules", "sub"); got != store {
		t.Fatalf("the submodule's repository is %s, want %s", got, store)
	}
	passGit(t, tree, "submodule", "deinit", "-q", "sub")
	if err := os.RemoveAll(store); err != nil {
		t.Fatal(err)
	}
	err, stderr := runResetCheck(t)
	assertResetChecked(t, root, err, stderr)
}
