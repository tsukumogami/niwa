package removal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
		{"only a config", []string{"HEAD", "objects", "refs"}},
		{"no HEAD and no config", []string{"HEAD", "config"}},
		{"only its objects", []string{"HEAD", "config", "refs", "logs", "index"}},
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

// goes checks that nothing keeps the instance, and that a later look finds nothing
// new in it.
func (f moduleFixture) goes(t *testing.T) {
	t.Helper()
	pol := f.policy(t)
	v := Evaluate(context.Background(), f.unit(), pol)
	if v.Kind != Reap {
		t.Errorf("verdict %s, checks %+v; want reap", v.Kind, v.Checks)
	}
	if diffs := pol.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v); len(diffs) != 0 {
		t.Errorf("differences %q with nothing changed", diffs)
	}
}

func TestPushedSubmodulesDontKeep(t *testing.T) {
	putAway := func(t *testing.T, dir, name string) {
		t.Helper()
		gitRun(t, dir, "submodule", "deinit", "-q", "-f", name)
	}
	for _, c := range []struct {
		name string
		put  func(t *testing.T, f moduleFixture)
	}{
		{"put away", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "lib")
			putAway(t, f.clone, "lib")
		}},
		{"a slash in the name", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "third/lib")
			putAway(t, f.clone, "third/lib")
		}},
		{"names git uses in a store", func(t *testing.T, f moduleFixture) {
			for _, name := range []string{"third/objects", "fourth/objects/pack", "fifth/refs"} {
				f.addModule(t, name)
				putAway(t, f.clone, name)
			}
		}},
		{"a branch named config", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "lib")
			lib := filepath.Join(f.clone, "lib")
			for _, branch := range []string{"config", "topic/config"} {
				gitRun(t, lib, "checkout", "-q", "-b", branch)
				gitRun(t, lib, "push", "-q", "origin", branch)
			}
			putAway(t, f.clone, "lib")
		}},
		{"the submodule's folder gone", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "deep/lib")
			dropAll(t, filepath.Join(f.clone, "deep"))
			gitRun(t, f.clone, "rm", "-q", "--cached", "deep/lib")
			gitRun(t, f.clone, "commit", "-q", "-a", "-m", "without it")
			gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
		}},
		{"in a worktree, put away", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "lib")
			tree := f.addWorktree(t)
			putAway(t, f.clone, "lib")
			putAway(t, tree, "lib")
			gitRun(t, tree, "push", "-q", "origin", "side")
		}},
		{"in a worktree whose folder is gone", func(t *testing.T, f moduleFixture) {
			f.addModule(t, "lib")
			tree := f.addWorktree(t)
			putAway(t, f.clone, "lib")
			gitRun(t, tree, "push", "-q", "origin", "side")
			dropAll(t, tree)
		}},
		{"a worktree without submodules", func(t *testing.T, f moduleFixture) {
			gitRun(t, f.addWorktree(t), "push", "-q", "origin", "side")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			c.put(t, f)
			f.goes(t)
		})
	}
}

// What was staged in a submodule is still in its store when the files are gone.
func TestStagedChangeInASubmodulePutAwayKeeps(t *testing.T) {
	const why = "staged changes in a submodule's repository with no work tree: staged.txt"
	stage := func(t *testing.T, dir string) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "staged.txt"), "staged\n")
		gitRun(t, dir, "add", "staged.txt")
	}
	for _, c := range []struct {
		name, rel string
		put       func(t *testing.T, f moduleFixture)
	}{
		{"its folder deleted", "modules/lib", func(t *testing.T, f moduleFixture) {
			stage(t, filepath.Join(f.clone, "lib"))
			dropAll(t, filepath.Join(f.clone, "lib"))
		}},
		{"after deinit", "modules/lib", func(t *testing.T, f moduleFixture) {
			stage(t, filepath.Join(f.clone, "lib"))
			gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
		}},
		{"in a worktree whose folder is gone", "worktrees/side/modules/lib", func(t *testing.T, f moduleFixture) {
			tree := f.addWorktree(t)
			stage(t, filepath.Join(tree, "lib"))
			dropAll(t, tree)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "lib")
			c.put(t, f)
			if kept := f.keptFor(t, c.rel, "has a staged change"); !kept.Held() || !strings.Contains(kept.Evidence, why) {
				t.Errorf("kept as %+v, want %q", kept, why)
			}
		})
	}
}

// How the index of a submodule put away is read when it isn't as a checkout left
// it.
func TestIndexOfASubmodulePutAway(t *testing.T) {
	putAway := func(t *testing.T) moduleFixture {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
		return f
	}
	t.Run("missing", func(t *testing.T) {
		f := putAway(t)
		dropAll(t, f.store("modules/lib/index"))
		f.goes(t)
	})
	for _, c := range []struct {
		name string
		put  func(t *testing.T, index string)
	}{
		{"damaged", func(t *testing.T, index string) { writeFile(t, index, "no index\n") }},
		{"a folder in its place", func(t *testing.T, index string) {
			dropAll(t, index)
			if err := os.Mkdir(index, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link", func(t *testing.T, index string) { replaceByLink(t, filepath.Dir(index), "index") }},
		{"a link to nothing", func(t *testing.T, index string) {
			dropAll(t, index)
			if err := os.Symlink("gone", index); err != nil {
				t.Fatal(err)
			}
		}},
		{"closed", func(t *testing.T, index string) { closeDir(t, index, 0) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := putAway(t)
			c.put(t, f.store("modules/lib/index"))
			kept := f.keptFor(t, "modules/lib", "has an index that can't be read")
			if kept.Held() || !strings.Contains(kept.Evidence, "reading the index of a submodule's repository with no work tree") {
				t.Errorf("kept as %+v, want as a read that failed", kept)
			}
		})
	}
	t.Run("no commit and no index", func(t *testing.T) {
		f := putAway(t)
		store := f.store("modules/lib")
		gitRun(t, t.TempDir(), "--git-dir="+store, "--work-tree=.", "symbolic-ref", "HEAD", "refs/heads/fresh")
		dropAll(t, filepath.Join(store, "index"))
		f.goes(t)
	})
	t.Run("staged before the first commit", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		lib := filepath.Join(f.clone, "lib")
		gitRun(t, lib, "checkout", "-q", "--orphan", "fresh")
		gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
		f.keptFor(t, "modules/lib", "has staged files and no commit")
	})
}

// Another program's config in a submodule's store says nothing about a submodule.
// One that git wrote does, and so does one beside another part of a store.
func TestConfigInASubmodulesStore(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
	for _, dir := range []string{"tool", "hooks", "tool/part"} {
		writeFile(t, f.store("modules/lib/"+dir+"/config"), "text\n")
	}
	f.goes(t)

	inner := f.store("modules/lib/inner")
	writeFile(t, filepath.Join(inner, "config"), "[core]\n\trepositoryformatversion = 0\n")
	f.keptFor(t, "modules/lib/inner", "is left of a repository")
	writeFile(t, filepath.Join(inner, "config"), "text\n")
	f.goes(t)
	writeFile(t, filepath.Join(inner, "HEAD"), "ref: refs/heads/main\n")
	c := f.keptFor(t, "modules/lib/inner", "is left of a repository")
	if !strings.Contains(c.Evidence, "delete that folder if nothing in it is needed") {
		t.Errorf("%q doesn't say what to do", c.Evidence)
	}
}

// A config too large to read can't be told from one git wrote, so it keeps. A link
// isn't one git wrote.
func TestConfigInASubmodulesStoreThatCantBeJudged(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
	inner := f.store("modules/lib/inner")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../config", filepath.Join(inner, "config")); err != nil {
		t.Fatal(err)
	}
	f.goes(t)
	dropAll(t, filepath.Join(inner, "config"))
	// One byte more than the search reads of a config.
	writeFile(t, filepath.Join(inner, "config"), strings.Repeat("#", 1<<20+1))
	f.keptFor(t, "modules/lib/inner", "is left of a repository")
}

// A folder the search can't read is named, and keeps the instance.
func TestUnreadableSubmoduleFolderKeeps(t *testing.T) {
	for _, c := range []struct {
		dir  string
		mode os.FileMode
	}{
		{"modules", 0o300},
		{"modules/third", 0},
		{"modules/third/lib", 0o400},
		{"modules/third/lib/hooks", 0},
		{"worktrees/side/modules", 0o300},
		{"worktrees/side/modules/third", 0},
	} {
		t.Run(c.dir, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "third/lib")
			f.addWorktree(t)
			closeDir(t, f.store(c.dir), c.mode)
			if kept := f.keptFor(t, c.dir, "can't be read"); kept.Class != KeepCouldNotCheck || !strings.HasPrefix(kept.Evidence, "unreadable") {
				t.Errorf("kept as %+v, want as unreadable", kept)
			}
		})
	}
}

// A link among the submodules' stores keeps the instance. A store's own links,
// such as one to a hook, don't. Neither is followed.
func TestLinkAmongSubmodulesIsNotFollowed(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
	outside := filepath.Join(outsideDir(t), "store")
	commitRepo(t, outside)
	link := func(at string) {
		if err := os.Symlink(filepath.Join(outside, ".git"), f.store(at)); err != nil {
			t.Fatal(err)
		}
	}
	link("modules/lib/tool")
	f.goes(t)
	link("modules/linked")
	c := f.keptFor(t, "modules/linked", "is a link")
	if !strings.HasSuffix(c.Evidence, " is a symlink") {
		t.Errorf("kept with %q", c.Evidence)
	}
	for _, r := range walkUnit(context.Background(), f.unit(), f.policy(t)).repos {
		if name := filepath.Base(r.GitDir); name == "tool" || name == "linked" || strings.HasPrefix(r.GitDir, outside) {
			t.Errorf("the walk followed a link to %s", r.GitDir)
		}
	}
}

// A name from disk with characters that don't print is shown quoted, with those
// characters spelled out.
func TestSubmoduleNameIsShownQuoted(t *testing.T) {
	const shown = `"tools/app/.git/modules/l\x1b[2Kib"`
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	commitWork(t, filepath.Join(f.clone, "lib"))
	gitRun(t, f.clone, "submodule", "deinit", "-q", "-f", "lib")
	odd := f.store("modules/l\x1b[2Kib")
	if err := os.Rename(f.store("modules/lib"), odd); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	keepWith(t, v, shown+": ", "branch main")
	noKeepWith(t, v, "\x1b")
	dropAll(t, filepath.Join(odd, "HEAD"))
	v = Evaluate(context.Background(), f.unit(), f.policy(t))
	keepWith(t, v, shown+" is an incomplete git directory")
	noKeepWith(t, v, "\x1b")
}

// The look right before a removal covers the same repositories: one that arrived,
// and work that arrived in one that was there.
func TestSecondLookCoversAWorktreesSubmodule(t *testing.T) {
	const rel = "worktrees/side/modules/lib"
	named := func(t *testing.T, l LateWork) {
		t.Helper()
		diffs, unread := l.Differences()
		if !strings.Contains(strings.Join(append(diffs, unread...), "\n"), "tools/app/.git/"+rel) {
			t.Errorf("the second look names %v and %v, not the submodule's repository", diffs, unread)
		}
	}
	setUp := func(t *testing.T) (moduleFixture, string) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		tree := f.addWorktree(t)
		gitRun(t, tree, "push", "-q", "origin", "side")
		for _, dir := range []string{f.clone, tree} {
			gitRun(t, dir, "submodule", "deinit", "-q", "-f", "lib")
		}
		return f, tree
	}
	t.Run("a new repository", func(t *testing.T) {
		f, tree := setUp(t)
		dropAll(t, f.store("worktrees/side/modules"))
		named(t, late(t, f.fixture, f.policy(t), func() {
			gitRun(t, tree, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
			commitWork(t, filepath.Join(tree, "lib"))
			gitRun(t, tree, "submodule", "deinit", "-q", "-f", "lib")
		}))
	})
	for _, c := range []struct {
		name string
		put  []string
	}{
		{"a commit", []string{"commit", "-q", "--allow-empty", "-m", "late"}},
		{"a staged change", []string{"rm", "-q", "--cached", "lib.txt"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := setUp(t)
			p := f.policy(t)
			v := Evaluate(context.Background(), f.unit(), p)
			if v.Kind != Reap {
				t.Fatalf("verdict %s %+v before anything arrived; want reap", v.Kind, v.Checks)
			}
			gitRun(t, t.TempDir(), append([]string{"--git-dir=" + f.store(rel), "--work-tree=."}, c.put...)...)
			named(t, LookAgainByHand(context.Background(), f.unit(), p, v))
		})
	}
}

// Removing one worktree deletes its submodules' stores with it.
func TestEvaluateWorktree_KeepsASubmodulePutAway(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	tree := f.addWorktree(t)
	commitWork(t, filepath.Join(tree, "lib"))
	gitRun(t, tree, "submodule", "deinit", "-q", "-f", "lib")
	p := f.policy(t)
	s, v := p.Env.EvaluateWorktree(context.Background(), WorktreeQuery{Instance: f.instance, WorkTree: tree, Branch: "side"}, p)
	wantKeep(t, s, v, "tools/app/.git/worktrees/side/modules/lib")
}

// An unforced destroy says how to have such a repository read.
func TestScanRepositories_NamesASubmodulePutAway(t *testing.T) {
	const rel = "tools/app/.git/worktrees/side/modules/lib"
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	tree := f.addWorktree(t)
	gitRun(t, tree, "submodule", "deinit", "-q", "-f", "lib")
	for _, r := range f.policy(t).Env.ScanRepositories(context.Background(), f.instance) {
		if r.Rel == rel {
			if !strings.Contains(r.Reason, "no work tree") || !strings.Contains(r.Reason, "git submodule update --init") {
				t.Errorf("reason %q", r.Reason)
			}
			return
		}
	}
	t.Errorf("the scan doesn't name %s", rel)
}

// eachCheckout runs test for a checked-out submodule of the clone and for one of
// a linked worktree, everything pushed. lib is its folder and rel its repository
// in the clone's .git folder.
func eachCheckout(t *testing.T, test func(t *testing.T, f moduleFixture, lib, rel string)) {
	t.Helper()
	t.Run("in the clone", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		test(t, f, filepath.Join(f.clone, "lib"), "modules/lib")
	})
	t.Run("in a worktree", func(t *testing.T) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		tree := f.addWorktree(t)
		gitRun(t, tree, "push", "-q", "origin", "side")
		test(t, f, filepath.Join(tree, "lib"), "worktrees/side/modules/lib")
	})
}

func TestCheckedOutSubmoduleDoesntKeep(t *testing.T) {
	eachCheckout(t, func(t *testing.T, f moduleFixture, _, _ string) { f.goes(t) })
}

func TestCheckedOutSubmoduleKeepsItsWork(t *testing.T) {
	for _, c := range []struct {
		name, why string
		put       func(t *testing.T, f moduleFixture, lib string)
	}{
		{"an unpushed commit", "branch work (isn't pushed)", func(t *testing.T, _ moduleFixture, lib string) {
			gitRun(t, lib, "checkout", "-q", "-B", "work")
			commitWork(t, lib)
		}},
		{"an uncommitted change", "modified tracked files: lib.txt", func(t *testing.T, _ moduleFixture, lib string) {
			writeFile(t, filepath.Join(lib, "lib.txt"), "changed\n")
		}},
		{"an untracked file", "untracked files: new.txt", func(t *testing.T, _ moduleFixture, lib string) {
			writeFile(t, filepath.Join(lib, "new.txt"), "new\n")
		}},
		{"a stash", "stash@{0}", func(t *testing.T, _ moduleFixture, lib string) {
			writeFile(t, filepath.Join(lib, "lib.txt"), "stashed\n")
			gitRun(t, lib, "stash", "-q")
		}},
		{"an unpushed commit in a worktree of its own", "branch own (isn't pushed)", func(t *testing.T, f moduleFixture, lib string) {
			own := filepath.Join(f.instance, "tools", "own")
			gitRun(t, lib, "worktree", "add", "-q", "-b", "own", own)
			commitWork(t, own)
		}},
		{"a worktree of its own outside the instance", "worktree outside the instance", func(t *testing.T, f moduleFixture, lib string) {
			gitRun(t, lib, "worktree", "add", "-q", "-b", "own", filepath.Join(filepath.Dir(f.root), "own"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachCheckout(t, func(t *testing.T, f moduleFixture, lib, _ string) {
				c.put(t, f, lib)
				v := Evaluate(context.Background(), f.unit(), f.policy(t))
				if v.Kind == Reap || !strings.Contains(fmt.Sprintf("%+v", v.Checks), c.why) {
					t.Errorf("verdict %s, checks %+v; want one with %q", v.Kind, v.Checks, c.why)
				}
			})
		})
	}
}

// A worktree made from a submodule keeps the instance with nothing to lose too:
// it shares the submodule's configuration, and the work tree named there isn't
// its own.
func TestCheckedOutSubmodulesOwnWorktreeKeeps(t *testing.T) {
	eachCheckout(t, func(t *testing.T, f moduleFixture, lib, _ string) {
		gitRun(t, lib, "worktree", "add", "-q", "--detach", filepath.Join(f.instance, "tools", "own"))
		v := Evaluate(context.Background(), f.unit(), f.policy(t))
		if v.Kind == Reap || !strings.Contains(fmt.Sprintf("%+v", v.Checks), "tools/own: configured work tree is not the one the walk found") {
			t.Errorf("verdict %s, checks %+v; want one for tools/own", v.Kind, v.Checks)
		}
	})
}

// A submodule's repository that names another folder as its work tree is kept,
// whether files are checked out from it or not.
func TestSubmoduleWithAnotherWorkTreeKeeps(t *testing.T) {
	const checkedOut = "configured work tree is not the one the walk found"
	for _, c := range []struct {
		name, why string
		other     func(f moduleFixture) string
	}{
		{"in the instance", checkedOut, func(f moduleFixture) string { return filepath.Join(f.instance, "tools", "other") }},
		{"outside the instance", "work tree outside the instance", func(f moduleFixture) string { return filepath.Join(filepath.Dir(f.root), "other") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachCheckout(t, func(t *testing.T, f moduleFixture, _, rel string) {
				other := c.other(f)
				if err := os.MkdirAll(other, 0o755); err != nil {
					t.Fatal(err)
				}
				gitRun(t, f.clone, "config", "--file", filepath.Join(f.store(rel), "config"), "core.worktree", other)
				v := Evaluate(context.Background(), f.unit(), f.policy(t))
				if v.Kind == Reap || !strings.Contains(fmt.Sprintf("%+v", v.Checks), c.why) {
					t.Errorf("verdict %s, checks %+v; want one with %q", v.Kind, v.Checks, c.why)
				}
			})
		})
	}
}

// A submodule can have submodules of its own, checked out in it.
func TestNestedCheckedOutSubmodule(t *testing.T) {
	nest := func(t *testing.T) (moduleFixture, string) {
		f := newModuleFixture(t)
		f.addModule(t, "lib")
		lib := filepath.Join(f.clone, "lib")
		gitRun(t, lib, "-c", "protocol.file.allow=always", "submodule", "add", "-q", f.libURL, "nested")
		gitRun(t, lib, "commit", "-q", "-m", "add nested")
		gitRun(t, lib, "push", "-q", "origin", "HEAD:main")
		return f, filepath.Join(lib, "nested")
	}
	t.Run("everything pushed", func(t *testing.T) {
		f, _ := nest(t)
		f.goes(t)
	})
	t.Run("an unpushed commit", func(t *testing.T) {
		f, nested := nest(t)
		gitRun(t, nested, "checkout", "-q", "-B", "work")
		commitWork(t, nested)
		v := Evaluate(context.Background(), f.unit(), f.policy(t))
		if v.Kind == Reap || !strings.Contains(fmt.Sprintf("%+v", v.Checks), "lib/nested: commits the clone URL does not show: branch work") {
			t.Errorf("verdict %s, checks %+v; want the nested submodule's branch", v.Kind, v.Checks)
		}
	})
}

// A store whose work tree can't be read off its configuration, or can't be looked
// at, is kept as one that couldn't be checked.
func TestSubmoduleWhoseWorkTreeCantBeToldKeeps(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, f moduleFixture)
	}{
		{"its configuration can't be read", func(t *testing.T, f moduleFixture) {
			dropAll(t, filepath.Join(f.clone, "deep", "lib"))
			writeFile(t, filepath.Join(f.store("modules/deep/lib"), "config"), "[core\n\tworktree = ../../../../deep/lib\n")
		}},
		{"its folder can't be looked at", func(t *testing.T, f moduleFixture) {
			closeDir(t, filepath.Join(f.clone, "deep"), 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newModuleFixture(t)
			f.addModule(t, "deep/lib")
			c.put(t, f)
			v := Evaluate(context.Background(), f.unit(), f.policy(t))
			if v.Kind == Reap || !slices.ContainsFunc(v.Checks, func(k Check) bool { return !k.Held() }) {
				t.Errorf("verdict %s, checks %+v; want one that couldn't be checked", v.Kind, v.Checks)
			}
		})
	}
}

// Only a submodule's own store may stand for its work tree in git's listing: no
// other folder in the instance, no link to the store, and no repository that
// isn't a submodule.
func TestListedStoreHasToBeTheSubmodulesOwn(t *testing.T) {
	f := newModuleFixture(t)
	f.addModule(t, "lib")
	f.addModule(t, "other")
	link := filepath.Join(f.instance, "link")
	if err := os.Symlink(f.store("modules/lib"), link); err != nil {
		t.Fatal(err)
	}
	w := walkUnit(context.Background(), f.unit(), Policy{})
	i := slices.IndexFunc(w.repos, func(r foundRepo) bool { return r.GitDir == f.store("modules/lib") })
	if i < 0 {
		t.Fatalf("the walk didn't find the submodule: %+v", w.repos)
	}
	lib := w.repos[i]
	noModule := lib
	noModule.InModules = false
	for _, c := range []struct {
		name, path string
		repo       foundRepo
		keeps      bool
	}{
		{"its own store", f.store("modules/lib"), lib, false},
		{"another submodule's store", f.store("modules/other"), lib, true},
		{"a link to its store", link, lib, true},
		{"a folder that isn't there", filepath.Join(f.instance, "gone"), lib, true},
		{"the git directory of a repository that isn't a submodule", f.store("modules/lib"), noModule, true},
	} {
		if keeps := w.reach(c.repo, []worktreeEntry{{Path: c.path, Main: true}}); (len(keeps) != 0) != c.keeps {
			t.Errorf("%s: keeps %+v, want a keep = %v", c.name, keeps, c.keeps)
		}
	}
}
