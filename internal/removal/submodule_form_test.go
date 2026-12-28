package removal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The forms a submodule's repository can have in which a clean, pushed one goes.
// Each has to keep for work too. A form's cases share an instance, which has a
// submodule for each kind of work: it goes while all are clean, and then one walk
// judges the work, where each keep names its own submodule.
func TestSubmoduleFormsThatGoWhenClean(t *testing.T) {
	f := newModuleFixture(t)
	var names []string
	for i := range moduleWork {
		names = append(names, fmt.Sprintf("lib%d", i))
		f.addModule(t, names[i])
	}
	putBack := f.keeper(t)
	config := func(t *testing.T, gitDir string, args ...string) {
		t.Helper()
		gitRun(t, f.root, append([]string{"config", "--file", filepath.Join(gitDir, "config")}, args...)...)
	}
	for _, c := range []struct {
		name string
		// shape gives the submodule name, at lib, its form, and returns the folder
		// work is put in and that folder's name in the instance.
		shape func(t *testing.T, name, lib string) (dir, rel string)
	}{
		{"a worktree of its own, with worktree configuration on", func(t *testing.T, name, lib string) (string, string) {
			config(t, f.store("modules/"+name), "--unset", "core.worktree")
			config(t, f.store("modules/"+name), "extensions.worktreeConfig", "true")
			own := filepath.Join(f.instance, "own-"+name)
			gitRun(t, lib, "worktree", "add", "-q", "--detach", own)
			return own, "own-" + name
		}},
		{"core.worktree is absolute", func(t *testing.T, name, lib string) (string, string) {
			config(t, f.store("modules/"+name), "core.worktree", lib)
			return lib, "tools/app/" + name
		}},
		{"core.worktree isn't set", func(t *testing.T, name, lib string) (string, string) {
			config(t, f.store("modules/"+name), "--unset", "core.worktree")
			return lib, "tools/app/" + name
		}},
		{"moved with git mv", func(t *testing.T, name, _ string) (string, string) {
			moved := "moved-" + name
			gitRun(t, f.clone, "mv", name, moved)
			gitRun(t, f.clone, "commit", "-q", "-m", "move "+name)
			gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
			return filepath.Join(f.clone, moved), "tools/app/" + moved
		}},
		{"its repository is its own .git folder", func(t *testing.T, name, lib string) (string, string) {
			dropAll(t, filepath.Join(lib, ".git"))
			if err := os.Rename(f.store("modules/"+name), filepath.Join(lib, ".git")); err != nil {
				t.Fatal(err)
			}
			config(t, filepath.Join(lib, ".git"), "--unset", "core.worktree")
			return lib, "tools/app/" + name
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			putBack(t)
			dirs, rels := make([]string, len(names)), make([]string, len(names))
			for i, name := range names {
				dirs[i], rels[i] = c.shape(t, name, filepath.Join(f.clone, name))
			}
			t.Run("clean", func(t *testing.T) { f.goes(t) })
			for i, w := range moduleWork {
				w.put(t, dirs[i])
			}
			v := f.judgeWork(t)
			for i, w := range moduleWork {
				t.Run(w.name, func(t *testing.T) { keptForWork(t, v, rels[i], w.why) })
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
