package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// An unforced niwa destroy counts a local branch as unpushed work only when
// it holds commits no remote has. A branch with no upstream whose tip is
// already on the remote is not work at risk, whether it is checked out in a
// linked worktree under .niwa/worktrees/ or not; one with a commit the
// remote lacks still refuses.
//
// Each fixture is a clone inside the instance whose origin is a local bare
// repository named by a file:// URL, read through a removal environment that
// admits file remotes, with the home directory under t.TempDir().

// noUpstreamFixture builds instance alpha holding myrepo, cloned from a bare
// remote that holds main, and a clean linked worktree under
// alpha/.niwa/worktrees/ on branch session/abc, made from main with no
// upstream. It returns the instance directory, the clone and the worktree.
func noUpstreamFixture(t *testing.T) (inst, repo, wt string) {
	t.Helper()
	return noUpstreamFixtureAt(t, filepath.Join(".niwa", "worktrees", "myrepo-abc"))
}

// noUpstreamFixtureAt is noUpstreamFixture with the linked worktree at
// wtRel inside the instance. The removal rule keeps an instance holding a
// .niwa/worktrees directory (its outside check names it, as niwa reap's
// keep line does), so a test that needs an unforced destroy to go through
// puts the worktree somewhere else.
func noUpstreamFixtureAt(t *testing.T, wtRel string) (inst, repo, wt string) {
	t.Helper()
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst = filepath.Join(root, "alpha")

	home := canonicalTempDir(t)
	prevHome, prevEnv := userHomeDir, newRemovalEnv
	userHomeDir = func() string { return home }
	newRemovalEnv = func(r, _, pathEnv string) *removal.Env {
		return removal.NewEnv(r, home, pathEnv, removal.WithFileRemotes())
	}
	t.Cleanup(func() { userHomeDir, newRemovalEnv = prevHome, prevEnv })

	bare := filepath.Join(canonicalTempDir(t), "myrepo.git")
	gitRunForCLITest(t, root, "init", "-q", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(canonicalTempDir(t), "seed")
	gitRunForCLITest(t, root, "init", "-q", "--initial-branch=main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, seed, "add", "README.md")
	gitRunForCLITest(t, seed, "commit", "-q", "-m", "initial")
	gitRunForCLITest(t, seed, "push", "-q", "file://"+bare, "main")

	repo = filepath.Join(inst, "myrepo")
	gitRunForCLITest(t, inst, "clone", "-q", "file://"+bare, repo)
	declareRepoURL(t, root, "myrepo", "file://"+bare)

	wt = filepath.Join(inst, wtRel)
	gitRunForCLITest(t, repo, "worktree", "add", "-q", "--no-track", "-b", "session/abc", wt, "origin/main")
	return inst, repo, wt
}

// TestRunDestroy_NoUpstreamBranchOnRemoteDestroys: a worktree on a branch
// with no upstream, clean, whose tip the remote's main already holds, is no
// unpushed work, so an unforced destroy removes the instance.
func TestRunDestroy_NoUpstreamBranchOnRemoteDestroys(t *testing.T) {
	inst, _, wt := noUpstreamFixtureAt(t, filepath.Join("checkouts", "myrepo-abc"))
	if up := gitOutForCLITest(t, wt, "for-each-ref", "--format=%(upstream)", "refs/heads/session/abc"); up != "" {
		t.Fatalf("fixture branch has upstream %q, want none", up)
	}

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused a clean no-upstream branch already on the remote: %v\nstderr: %s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

// TestRunDestroy_NoUpstreamBranchWithUnpushedCommitRefuses: the same branch
// with one commit no remote ref holds is unpushed work, and the destroy
// refuses, naming the branch.
func TestRunDestroy_NoUpstreamBranchWithUnpushedCommitRefuses(t *testing.T) {
	inst, _, wt := noUpstreamFixture(t)
	if err := os.WriteFile(filepath.Join(wt, "work.txt"), []byte("local only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, wt, "add", "work.txt")
	gitRunForCLITest(t, wt, "commit", "-q", "-m", "local only")

	err, stderr := runDestroyQuiet(t, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
		t.Fatalf("want an unpushed-work refusal; got %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(err.Error(), "branch session/abc") {
		t.Errorf("refusal should name branch session/abc; got: %v", err)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_RefusalNamesWhatItCounted: the refusal itself names each
// thing destroy counted, where it is and what it is: a branch by name, the
// modified and untracked files by count with their paths, and the stash.
func TestRunDestroy_RefusalNamesWhatItCounted(t *testing.T) {
	inst, repo, wt := noUpstreamFixture(t)
	writeFileForCLITest(t, filepath.Join(wt, "work.txt"), "local only\n")
	gitRunForCLITest(t, wt, "add", "work.txt")
	gitRunForCLITest(t, wt, "commit", "-q", "-m", "local only")
	writeFileForCLITest(t, filepath.Join(repo, "README.md"), "stashed\n")
	gitRunForCLITest(t, repo, "stash", "push", "-q", "-m", "kept aside")
	writeFileForCLITest(t, filepath.Join(repo, "README.md"), "edited\n")
	writeFileForCLITest(t, filepath.Join(repo, "new.txt"), "new\n")

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy removed an instance holding unpushed work")
	}
	msg := err.Error()
	if strings.Contains(msg, "--force") {
		t.Errorf("a refusal with no terminal names the waiver:\n%s", msg)
	}
	for _, want := range []string{
		"instance alpha holds work that isn't safe to lose; nothing was destroyed.",
		"destroy counted:",
		"myrepo: branch session/abc (checked out at .niwa/worktrees/myrepo-abc): 1 commit not on origin/main",
		"myrepo: 1 modified or staged file: README.md",
		"myrepo: 1 untracked file: new.txt",
		"myrepo: 1 stash entry",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "hidden from your own git status") {
		t.Errorf("refusal marks files hidden when none is:\n%s", msg)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_RefusalMarksFilesOnlyTheUsersIgnoreHides: a clean
// no-upstream worktree holding a file that only the person's own ignore
// file ignores still refuses, since --force would delete the file, and the
// refusal names the file as one the person's git status doesn't show. Both
// ways git finds that file are covered: its default place, and
// core.excludesFile in ~/.gitconfig.
func TestRunDestroy_RefusalMarksFilesOnlyTheUsersIgnoreHides(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string)
	}{
		{"default ignore file", func(t *testing.T, home string) {
			writeFileForCLITest(t, filepath.Join(home, ".config", "git", "ignore"), "notes.local\n")
		}},
		{"core.excludesFile in gitconfig", func(t *testing.T, home string) {
			ignore := filepath.Join(home, "my-ignores")
			writeFileForCLITest(t, ignore, "notes.local\n")
			writeFileForCLITest(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+ignore+"\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", "")
			inst, _, wt := noUpstreamFixture(t)
			tc.setup(t, userHomeDir())
			writeFileForCLITest(t, filepath.Join(wt, "notes.local"), "scratch\n")
			writeFileForCLITest(t, filepath.Join(wt, "seen.txt"), "visible\n")

			err, _ := runDestroyQuiet(t, []string{"alpha"})
			if err == nil {
				t.Fatal("destroy removed a worktree holding a file only the person's ignore file hides")
			}
			msg := err.Error()
			for _, want := range []string{
				".niwa/worktrees/myrepo-abc: 2 untracked files: notes.local, seen.txt; 1 of them hidden from your git status, ignored only by your own ignore file: notes.local",
				"hidden from your own git status (only your own ignore file ignores them), and deleted by a forced destroy:\n  .niwa/worktrees/myrepo-abc: notes.local",
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal doesn't say %q:\n%s", want, msg)
				}
			}
			if _, err := os.Stat(filepath.Join(wt, "notes.local")); err != nil {
				t.Errorf("the hidden file is gone after a refusal: %v", err)
			}
			if _, err := os.Stat(inst); err != nil {
				t.Errorf("instance should still exist; Stat err = %v", err)
			}
		})
	}
}

// TestRunDestroy_RepositoryIgnoreIsNotCounted: a file the repository's own
// .gitignore ignores is no work at risk, as before, so a clean no-upstream
// worktree holding one destroys.
func TestRunDestroy_RepositoryIgnoreIsNotCounted(t *testing.T) {
	inst, _, wt := noUpstreamFixtureAt(t, filepath.Join("checkouts", "myrepo-abc"))
	gitDir := gitOutForCLITest(t, wt, "rev-parse", "--git-common-dir")
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wt, gitDir)
	}
	writeFileForCLITest(t, filepath.Join(gitDir, "info", "exclude"), "build.log\n")
	writeFileForCLITest(t, filepath.Join(wt, "build.log"), "noise\n")

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused over a file the repository ignores: %v\nstderr: %s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

func writeFileForCLITest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitOutForCLITest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(gitIn(t, dir, args...))
}
