package removal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// nestedModule adds the submodule lib to the clone, and in it the submodule
// nested, everything pushed. It returns nested's folder.
func (f moduleFixture) nestedModule(t *testing.T) string {
	t.Helper()
	f.addModule(t, "lib")
	lib := filepath.Join(f.clone, "lib")
	gitRun(t, lib, "-c", "protocol.file.allow=always", "submodule", "add", "-q", f.libURL, "nested")
	gitRun(t, lib, "commit", "-q", "-m", "add nested")
	gitRun(t, lib, "push", "-q", "origin", "HEAD:main")
	return filepath.Join(lib, "nested")
}

// moduleWork is kinds of work a submodule at dir can hold only on this disk, and what
// the message that keeps the instance for it says.
var moduleWork = []struct {
	name, why string
	put       func(t *testing.T, dir string)
	// files is work in the files alone, which goes when they are put away.
	files bool
}{
	{"a commit on a branch that isn't checked out", "branch work (isn't pushed)", func(t *testing.T, dir string) {
		gitRun(t, dir, "checkout", "-q", "-b", "work")
		commitWork(t, dir)
		gitRun(t, dir, "checkout", "-q", "--detach", "HEAD~1")
	}, false},
	{"a commit on a detached HEAD", "HEAD", func(t *testing.T, dir string) {
		gitRun(t, dir, "checkout", "-q", "--detach")
		commitWork(t, dir)
	}, false},
	{"a stash", "stash@{0}", func(t *testing.T, dir string) {
		writeFile(t, filepath.Join(dir, "lib.txt"), "stashed\n")
		gitRun(t, dir, "stash", "-q")
	}, false},
	{"a staged change", "lib.txt", func(t *testing.T, dir string) {
		writeFile(t, filepath.Join(dir, "lib.txt"), "staged\n")
		gitRun(t, dir, "add", "lib.txt")
	}, false},
	{"a changed file", "modified tracked files: lib.txt", func(t *testing.T, dir string) {
		writeFile(t, filepath.Join(dir, "lib.txt"), "changed\n")
	}, true},
	{"an untracked file", "untracked files: new.txt", func(t *testing.T, dir string) {
		writeFile(t, filepath.Join(dir, "new.txt"), "new\n")
	}, true},
	{"an ignored file the workspace counts as work", "git-ignored files counted as unique: run.log", func(t *testing.T, dir string) {
		gitDir := gitRun(t, dir, "rev-parse", "--absolute-git-dir")
		exclude := filepath.Join(strings.TrimSpace(gitDir), "info", "exclude")
		if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, exclude, "*.log\n")
		writeFile(t, filepath.Join(dir, "run.log"), "log\n")
	}, true},
}

// keepsFor checks that the instance is kept, by a check of the repository rel in
// the instance that says why.
func (f moduleFixture) keepsFor(t *testing.T, rel, why string) {
	t.Helper()
	p := f.policy(t)
	p.IgnoredUnique = true
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind == Reap || !slices.ContainsFunc(v.Checks, func(c Check) bool {
		return strings.HasPrefix(c.Evidence, rel+": ") && strings.Contains(c.Evidence, why)
	}) {
		t.Errorf("verdict %s, checks %+v; want one for %s with %q", v.Kind, v.Checks, rel, why)
	}
}

// A checked-out submodule, at any depth, keeps the instance for each kind of work.
func TestCheckedOutSubmoduleKeepsEachKindOfWork(t *testing.T) {
	for _, w := range moduleWork {
		t.Run(w.name, func(t *testing.T) {
			t.Run("in the clone", func(t *testing.T) {
				f := newModuleFixture(t)
				f.addModule(t, "lib")
				w.put(t, filepath.Join(f.clone, "lib"))
				f.keepsFor(t, "tools/app/lib", w.why)
			})
			t.Run("in another submodule", func(t *testing.T) {
				f := newModuleFixture(t)
				w.put(t, f.nestedModule(t))
				f.keepsFor(t, "tools/app/lib/nested", w.why)
			})
		})
	}
}

// A submodule put away keeps the instance for each kind its repository still has.
func TestSubmodulePutAwayKeepsEachKindOfWork(t *testing.T) {
	for _, w := range moduleWork {
		if w.files {
			continue
		}
		t.Run(w.name, func(t *testing.T) {
			t.Run("in the clone", func(t *testing.T) {
				f := newModuleFixture(t)
				f.addModule(t, "lib")
				w.put(t, filepath.Join(f.clone, "lib"))
				gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
				f.keepsFor(t, "tools/app/.git/modules/lib", w.why)
			})
			t.Run("in another submodule", func(t *testing.T) {
				f := newModuleFixture(t)
				w.put(t, f.nestedModule(t))
				gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
				f.keepsFor(t, "tools/app/.git/modules/lib/modules/nested", w.why)
			})
		})
	}
}

// A worktree made from a submodule that was put away since is still judged.
func TestSubmodulePutAwayKeepsTheWorkOfItsOwnWorktree(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	own := filepath.Join(f.instance, "own")
	gitRun(t, filepath.Join(f.clone, "lib"), "worktree", "add", "-q", "--detach", own)
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
	writeFile(t, filepath.Join(own, "lib.txt"), "changed\n")
	f.keepsFor(t, "own", "lib.txt")
}

// A checked-out submodule git can't read keeps the instance.
func TestCheckedOutSubmoduleThatCantBeReadKeeps(t *testing.T) {
	for _, c := range []struct {
		name   string
		damage func(t *testing.T, store string)
	}{
		{"its index", func(t *testing.T, store string) { writeFile(t, filepath.Join(store, "index"), "no index\n") }},
		{"its configuration", func(t *testing.T, store string) { writeFile(t, filepath.Join(store, "config"), "[core\n") }},
		{"its objects", func(t *testing.T, store string) { closeDir(t, filepath.Join(store, "objects"), 0) }},
		{"its branches", func(t *testing.T, store string) {
			writeFile(t, filepath.Join(store, "refs", "heads", "main"), "no commit\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			c.damage(t, f.store("modules/lib"))
			v := Evaluate(context.Background(), f.unit(), f.policy(t))
			if v.Kind == Reap || !slices.ContainsFunc(v.Checks, func(k Check) bool { return !k.Held() }) {
				t.Errorf("verdict %s, checks %+v; want one that couldn't be checked", v.Kind, v.Checks)
			}
		})
	}
}
