package removal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A submodule's folder can hold files with no repository there, and git's status
// says nothing of them.

// submodulePlace is a submodule checked out in the repository at owner.
type submodulePlace struct {
	moduleFixture
	owner, name string
	// rel is the owner in the instance, and store the submodule's repository.
	rel, store string
}

func (p submodulePlace) dir() string { return filepath.Join(p.owner, p.name) }

// uninitialized leaves the submodule as a clone that never checked it out has it:
// an empty folder and no repository.
func (p submodulePlace) uninitialized(t *testing.T) {
	t.Helper()
	gitRun(t, p.owner, "submodule", "deinit", "-q", "-f", p.name)
	dropAll(t, p.store)
}

// keepsNaming checks that the instance is kept, by a check that names the
// submodule's folder and says why.
func (p submodulePlace) keepsNaming(t *testing.T, why string) {
	t.Helper()
	folder := p.rel + "/" + p.name
	v := Evaluate(context.Background(), p.unit(), p.policy(t))
	if v.Kind == Reap || !slices.ContainsFunc(v.Checks, func(c Check) bool {
		return strings.Contains(strings.Join(append(c.Paths, c.Evidence), "\n"), folder) && strings.Contains(c.Evidence, why)
	}) {
		t.Errorf("verdict %s, checks %+v; want one that names %s with %q", v.Kind, v.Checks, folder, why)
	}
}

// eachSubmodulePlace runs test for a submodule of the clone, of another submodule
// and of a linked worktree, everything pushed.
func eachSubmodulePlace(t *testing.T, test func(t *testing.T, p submodulePlace)) {
	t.Helper()
	t.Run("in the clone", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		test(t, submodulePlace{f, f.clone, "lib", "tools/app", f.store("modules/lib")})
	})
	t.Run("in another submodule", func(t *testing.T) {
		f := newModuleFixture(t)
		f.nestedModule(t)
		test(t, submodulePlace{f, filepath.Join(f.clone, "lib"), "nested", "tools/app/lib", f.store("modules/lib/modules/nested")})
	})
	t.Run("in a worktree", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		tree := f.addWorktree(t)
		gitRun(t, tree, "push", "-q", "origin", "side")
		test(t, submodulePlace{f, tree, "lib", "tools/side", f.store("worktrees/side/modules/lib")})
	})
}

// The cases share an instance with a submodule in each place, put back before each.
// One walk judges the three, and each keep names the repository its place is in.
func TestFilesWhereASubmoduleHasNoRepositoryKeep(t *testing.T) {
	const unseen = "content git's status doesn't show, where a submodule has no repository: "
	f := newModuleFixture(t)
	f.nestedModule(t)
	f.addModule(t, "flat")
	tree := f.addWorktree(t)
	gitRun(t, tree, "push", "-q", "origin", "side")
	places := []struct {
		where string
		submodulePlace
	}{
		{"in the clone", submodulePlace{f, f.clone, "flat", "tools/app", f.store("modules/flat")}},
		{"in another submodule", submodulePlace{f, filepath.Join(f.clone, "lib"), "nested", "tools/app/lib", f.store("modules/lib/modules/nested")}},
		{"in a worktree", submodulePlace{f, tree, "lib", "tools/side", f.store("worktrees/side/modules/lib")}},
	}
	putBack := f.keeper(t)
	for _, c := range []struct {
		name string
		put  func(t *testing.T, p submodulePlace)
		// file is whether a file or link stands in the folder's place.
		file bool
	}{
		{"never checked out", func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			writeFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		}, false},
		{"put away", func(t *testing.T, p submodulePlace) {
			gitRun(t, p.owner, "submodule", "deinit", "-q", "-f", p.name)
			writeFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		}, false},
		{"its .git file deleted", func(t *testing.T, p submodulePlace) {
			dropAll(t, filepath.Join(p.dir(), ".git"))
			writeFile(t, filepath.Join(p.dir(), "lib.txt"), "changed\n")
		}, false},
		{"its .git file and repository deleted", func(t *testing.T, p submodulePlace) {
			dropAll(t, filepath.Join(p.dir(), ".git"), p.store)
			writeFile(t, filepath.Join(p.dir(), "lib.txt"), "changed\n")
		}, false},
		{"beside a bare repository's own files", func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			gitRun(t, p.dir(), "init", "-q", "--bare")
			writeFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		}, false},
		{"a file in its place", func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			dropAll(t, p.dir())
			writeFile(t, p.dir(), "new\n")
		}, true},
		{"a link in its place", func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			dropAll(t, p.dir())
			if err := os.Symlink(t.TempDir(), p.dir()); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			putBack(t)
			for _, p := range places {
				c.put(t, p.submodulePlace)
			}
			v := f.judgeWork(t)
			for _, p := range places {
				t.Run(p.where, func(t *testing.T) {
					shown := p.name + "/"
					if c.file {
						shown = p.name
					}
					keptForWork(t, v, p.rel, unseen+shown)
				})
			}
		})
	}
}

func TestEmptyFolderOfASubmoduleDoesntKeep(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, p submodulePlace)
	}{
		{"never checked out", func(t *testing.T, p submodulePlace) { p.uninitialized(t) }},
		{"folder deleted", func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			dropAll(t, p.dir())
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
				c.put(t, p)
				p.goes(t)
			})
		})
	}
}

func TestSubmoduleFolderThatCantBeReadKeeps(t *testing.T) {
	eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
		p.uninitialized(t)
		closeDir(t, p.dir(), 0)
		p.keepsNaming(t, "permission denied")
	})
	// Its entries can be listed, but nothing says whether a .git is one of them.
	t.Run("but can be listed", func(t *testing.T) {
		eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
			p.uninitialized(t)
			closeDir(t, p.dir(), 0o400)
			v := Evaluate(context.Background(), p.unit(), p.policy(t))
			keepWith(t, v, p.rel+": looking into the submodule's folder "+p.name+": permission denied")
		})
	})
}

// A path with characters that don't print is shown quoted, with those characters
// spelled out.
func TestSubmoduleFolderIsShownQuoted(t *testing.T) {
	const name = "l\x1b[2Kib"
	f := newModuleFixture(t)
	head := strings.TrimSpace(gitRun(t, f.clone, "rev-parse", "HEAD"))
	gitRun(t, f.clone, "update-index", "--add", "--cacheinfo", "160000,"+head+","+name)
	gitRun(t, f.clone, "commit", "-q", "-m", "add a submodule")
	gitRun(t, f.clone, "push", "-q", "origin", "main")
	dir := filepath.Join(f.clone, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pol := f.policy(t)
	empty := Evaluate(context.Background(), f.unit(), pol)
	if empty.Kind != Reap {
		t.Fatalf("verdict %s: %+v", empty.Kind, empty.Checks)
	}
	writeFile(t, filepath.Join(dir, "new.txt"), "new\n")
	v := Evaluate(context.Background(), f.unit(), pol)
	keepWith(t, v, "tools/app: content git's status doesn't show, where a submodule has no repository: ", `"l\x1b[2Kib/"`)
	noKeepWith(t, v, "\x1b")
	dropAll(t, filepath.Join(dir, "new.txt"))
	gitRun(t, dir, "init", "-q")
	diffs := pol.Env.TakeSnapshot(context.Background(), empty, f.instance, f.instance, nil).RuleDifferences(empty)
	if want := `"tools/app/l\x1b[2Kib/.git" (new)`; !slices.Contains(diffs, want) {
		t.Errorf("differences %q; want %q", diffs, want)
	}
}

// A .git entry that leads to no repository keeps too: the search for repositories
// says so.
func TestSubmoduleFolderWhoseGitEntryLeadsNowhereKeeps(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, p submodulePlace)
	}{
		{"an empty folder", func(t *testing.T, p submodulePlace) {
			if err := os.Mkdir(filepath.Join(p.dir(), ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file that names no repository", func(t *testing.T, p submodulePlace) {
			writeFile(t, filepath.Join(p.dir(), ".git"), "gitdir: ../none\n")
		}},
		{"a link", func(t *testing.T, p submodulePlace) {
			if err := os.Symlink("none", filepath.Join(p.dir(), ".git")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
				p.uninitialized(t)
				c.put(t, p)
				writeFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
				p.keepsNaming(t, "")
			})
		})
	}
}

// The second look and the look at a worktree before it is deleted read the
// folders again.
func TestLaterLooksSeeFilesWhereASubmoduleHasNoRepository(t *testing.T) {
	eachSubmodulePlace(t, func(t *testing.T, p submodulePlace) {
		p.uninitialized(t)
		pol := p.policy(t)
		v := Evaluate(context.Background(), p.unit(), pol)
		if v.Kind != Reap {
			t.Fatalf("verdict %s: %+v", v.Kind, v.Checks)
		}
		writeFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		diffs := pol.Env.TakeSnapshot(context.Background(), v, p.instance, p.instance, nil).RuleDifferences(v)
		if !strings.Contains(strings.Join(diffs, "\n"), p.name+"/") {
			t.Errorf("differences %q; want %s/", diffs, p.name)
		}
	})
	t.Run("before a worktree is deleted", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		tree := filepath.Join(f.instance, "tools", "side")
		gitRun(t, f.clone, "worktree", "add", "-q", "-b", "side", tree)
		writeFile(t, filepath.Join(tree, "lib", "new.txt"), "new\n")
		trees := FindWorktrees(context.Background(), f.instance)
		if len(trees) != 1 {
			t.Fatalf("worktrees %+v; want one", trees)
		}
		got, err := f.policy(t).Env.WorktreeStatus(context.Background(), trees[0])
		if err != nil || !slices.Contains(got, "untracked lib/") {
			t.Errorf("status %q, %v; want untracked lib/", got, err)
		}
	})
}
