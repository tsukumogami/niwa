package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moduleFixture is a clone on main, everything pushed, with a remote whose
// repository its submodules are made from.
type moduleFixture struct {
	fixture
	libURL string
}

func newModuleFixture(t *testing.T) moduleFixture {
	t.Helper()
	f := moduleFixture{fixture: checkedOut(t)}
	base := filepath.Dir(f.root)
	remote := filepath.Join(base, "remote", "lib.git")
	seed := filepath.Join(base, "lib-seed")
	gitRun(t, base, "init", "-q", "--bare", "-b", "main", remote)
	gitRun(t, base, "init", "-q", "-b", "main", seed)
	writeFile(t, filepath.Join(seed, "lib.txt"), "lib\n")
	gitRun(t, seed, "add", "lib.txt")
	gitRun(t, seed, "commit", "-q", "-m", "lib")
	gitRun(t, seed, "push", "-q", remote, "main")
	f.libURL = "file://" + remote
	return f
}

// policy is fixture's, with the submodules' remote as one that proves a push.
func (f moduleFixture) policy(t *testing.T) Policy {
	t.Helper()
	p := f.fixture.policy(t)
	p.CloneURLs = []string{f.remoteURL, f.libURL}
	return p
}

// addModule adds a submodule to the clone, at a path that is its name, and
// pushes the clone.
func (f moduleFixture) addModule(t *testing.T, name string) {
	t.Helper()
	gitRun(t, f.clone, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "--name", name, f.libURL, name)
	gitRun(t, f.clone, "commit", "-q", "-m", "add "+name)
	gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
}

// addWorktree adds a linked worktree of the clone at tools/side, its submodules
// checked out, and returns its folder.
func (f moduleFixture) addWorktree(t *testing.T) string {
	t.Helper()
	tree := filepath.Join(f.instance, "tools", "side")
	gitRun(t, f.clone, "worktree", "add", "-q", "-b", "side", tree)
	gitRun(t, tree, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	return tree
}

// commitWork commits a new file in the work tree at dir and pushes it nowhere. A
// commit that changes nothing wouldn't keep an instance.
func commitWork(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "work.txt"), "work\n")
	gitRun(t, dir, "add", "work.txt")
	gitRun(t, dir, "commit", "-q", "-m", "only here")
}

// store is the submodule repository at rel in the clone's .git folder.
func (f moduleFixture) store(rel string) string {
	return filepath.Join(f.clone, ".git", filepath.FromSlash(rel))
}

// keptFor checks that the instance is kept for the repository or folder at rel
// in the clone's .git folder. what says what is at stake there.
func (f moduleFixture) keptFor(t *testing.T, rel, what string) Check {
	t.Helper()
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	named := "tools/app/.git/" + rel
	for _, c := range v.Checks {
		if strings.Contains(c.Evidence, named+": ") || strings.Contains(c.Evidence, named+" is ") {
			return c
		}
	}
	t.Fatalf("%s %s, and the verdict (%s) doesn't name it: %+v", named, what, v.Kind, v.Checks)
	return Check{}
}

// A linked worktree's submodules are kept in the clone, under the worktree's own
// folder there, and stay when nothing leads to them any more.
func TestSubmoduleOfAWorktreeKeepsItsUnpushedCommit(t *testing.T) {
	for _, c := range []struct {
		name  string
		leave func(t *testing.T, tree string)
	}{
		{"after deinit", func(t *testing.T, tree string) {
			gitRun(t, tree, "submodule", "deinit", "-q", "-f", "lib")
		}},
		{"after the worktree's folder is gone", func(t *testing.T, tree string) {
			dropAll(t, tree)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			tree := f.addWorktree(t)
			commitWork(t, filepath.Join(tree, "lib"))
			c.leave(t, tree)
			f.keptFor(t, "worktrees/side/modules/lib", "has an unpushed commit")
		})
	}
}

// A repository can lie directly in another submodule's, as lib/inner does in lib.
// git 2.43.0 doesn't make one there itself, so the test moves one that git made.
func TestSubmoduleInAnotherKeepsItsUnpushedCommit(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	f.addModule(t, "inner")
	commitWork(t, filepath.Join(f.clone, "inner"))
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "inner")
	if err := os.Rename(f.store("modules/inner"), f.store("modules/lib/inner")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.clone, "config", "--file", f.store("modules/lib/inner/config"), "core.worktree", "../../../../inner")
	f.keptFor(t, "modules/lib/inner", "has an unpushed commit")
}

// What is left of a submodule's repository may still hold commits, so it keeps the
// instance.
func TestDamagedSubmoduleKeeps(t *testing.T) {
	for _, c := range []struct {
		name string
		gone []string
	}{
		{"no HEAD", []string{"HEAD"}},
		{"no objects", []string{"objects"}},
		{"only a config, as a failed update leaves it", []string{"HEAD", "objects", "refs"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
			for _, name := range c.gone {
				dropAll(t, f.store("modules/lib/"+name))
			}
			f.keptFor(t, "modules/lib", "isn't a usable repository")
		})
	}
}
