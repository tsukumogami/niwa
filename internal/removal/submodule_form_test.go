package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The forms a submodule's repository can have in which a clean, pushed one goes.
// Each has to keep for work too.
func TestSubmoduleFormsThatGoWhenClean(t *testing.T) {
	config := func(t *testing.T, f moduleFixture, gitDir string, args ...string) {
		t.Helper()
		gitRun(t, f.root, append([]string{"config", "--file", filepath.Join(gitDir, "config")}, args...)...)
	}
	for _, c := range []struct {
		name string
		// shape gives the submodule at lib its form, and returns the folder work is
		// put in and its name in the instance.
		shape func(t *testing.T, f moduleFixture, lib string) (dir, rel string)
	}{
		{"a worktree of its own, with worktree configuration on", func(t *testing.T, f moduleFixture, lib string) (string, string) {
			config(t, f, f.store("modules/lib"), "--unset", "core.worktree")
			config(t, f, f.store("modules/lib"), "extensions.worktreeConfig", "true")
			own := filepath.Join(f.instance, "own")
			gitRun(t, lib, "worktree", "add", "-q", "--detach", own)
			return own, "own"
		}},
		{"core.worktree is absolute", func(t *testing.T, f moduleFixture, lib string) (string, string) {
			config(t, f, f.store("modules/lib"), "core.worktree", lib)
			return lib, "tools/app/lib"
		}},
		{"core.worktree isn't set", func(t *testing.T, f moduleFixture, lib string) (string, string) {
			config(t, f, f.store("modules/lib"), "--unset", "core.worktree")
			return lib, "tools/app/lib"
		}},
		{"moved with git mv", func(t *testing.T, f moduleFixture, _ string) (string, string) {
			gitRun(t, f.clone, "mv", "lib", "moved")
			gitRun(t, f.clone, "commit", "-q", "-m", "move lib")
			gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
			return filepath.Join(f.clone, "moved"), "tools/app/moved"
		}},
		{"its repository is its own .git folder", func(t *testing.T, f moduleFixture, lib string) (string, string) {
			dropAll(t, filepath.Join(lib, ".git"))
			if err := os.Rename(f.store("modules/lib"), filepath.Join(lib, ".git")); err != nil {
				t.Fatal(err)
			}
			config(t, f, filepath.Join(lib, ".git"), "--unset", "core.worktree")
			return lib, "tools/app/lib"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			shaped := func(t *testing.T) (moduleFixture, string, string) {
				f := newModuleFixture(t)
				f.addModule(t, "lib")
				dir, rel := c.shape(t, f, filepath.Join(f.clone, "lib"))
				return f, dir, rel
			}
			t.Run("clean", func(t *testing.T) {
				f, _, _ := shaped(t)
				f.goes(t)
			})
			for _, w := range moduleWork {
				t.Run(w.name, func(t *testing.T) {
					f, dir, rel := shaped(t)
					w.put(t, dir)
					f.keepsFor(t, rel, w.why)
				})
			}
		})
	}
}

// The rule lets an instance go whose linked worktree has a clean, pushed
// submodule. The step that deletes the worktree enters no repository, so it stops
// there, and the instance stays.
func TestWorktreeWithASubmoduleStopsTheStepThatDeletesIt(t *testing.T) {
	for _, putAway := range []bool{false, true} {
		name, at := "checked out", "a repository at tools/side/lib/.git"
		if putAway {
			name, at = "put away", "a repository at tools/app/.git/worktrees/side/modules/lib"
		}
		t.Run(name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			tree := f.addWorktree(t)
			gitRun(t, tree, "push", "-q", "origin", "side")
			if putAway {
				gitRun(t, tree, "submodule", "deinit", "-q", "lib")
			}
			f.goes(t)
			trees := FindWorktrees(context.Background(), f.instance)
			if len(trees) != 1 {
				t.Fatalf("worktrees %+v; want one", trees)
			}
			err := CheckWorktree(f.instance, trees[0].WorkTree, trees[0].AdminDir)
			if err == nil || !strings.Contains(err.Error(), at) {
				t.Errorf("the step says %v; want it stopped at %q", err, at)
			}
		})
	}
}
