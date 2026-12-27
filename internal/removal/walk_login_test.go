package removal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// putLogin stores the made-up login in the git directory or work tree dir.
func putLogin(t *testing.T, dir string) {
	t.Helper()
	gitRun(t, dir, "config", "http.extraHeader", "X-Key: "+madeUpLogin)
}

// bareWithLogin makes a bare repository that stores the made-up login.
func bareWithLogin(t *testing.T, dir string) {
	t.Helper()
	gitRun(t, filepath.Dir(filepath.Dir(dir)), "init", "-q", "--bare", dir)
	putLogin(t, dir)
}

// dropAll removes each path.
func dropAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// replaceByLink moves name in dir aside and puts a link to it there.
func replaceByLink(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, name+"-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name+"-real", filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

// closeDir sets dir's mode for the test.
func closeDir(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a closed folder")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// removalFinds checks which repositories a removal's walk finds in the
// instance, and that it keeps on nothing.
func removalFinds(t *testing.T, f fixture, want ...string) {
	t.Helper()
	w := walkUnit(context.Background(), Unit{InstancePath: f.instance}, Policy{})
	var got []string
	for _, r := range w.repos {
		got = append(got, r.Rel)
	}
	if !slices.Equal(got, want) || len(w.keeps)+len(w.errs) != 0 {
		t.Errorf("a removal's walk finds %v, keeps on %v and can't read %v, want %v and neither", got, w.keeps, w.errs, want)
	}
}

// Outside git directories, a folder with the parts of a git directory in any
// form is judged, and so is a repository in it. A removal goes by isGitDir.
func TestCheckStoredLogins_FoldersThatLookLikeAStore(t *testing.T) {
	const store = "tools/store"
	for _, c := range []struct {
		name    string
		put     func(t *testing.T, f fixture, bare string)
		text    string
		removal []string
	}{
		{"no link", func(t *testing.T, _ fixture, bare string) { putLogin(t, bare) },
			store + " holds a login", []string{"tools/app", store}},
		{"a link to a branch as HEAD", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			dropAll(t, filepath.Join(bare, "HEAD"))
			if err := os.Symlink("refs/heads/main", filepath.Join(bare, "HEAD")); err != nil {
				t.Fatal(err)
			}
		}, store + " holds a login", []string{"tools/app"}},
		{"a link as objects", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			replaceByLink(t, bare, "objects")
		}, store + " holds a login", []string{"tools/app"}},
		{"a link as refs", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			replaceByLink(t, bare, "refs")
		}, store + " holds a login", []string{"tools/app"}},
		{"a file git can enter as refs", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			refs := filepath.Join(bare, "refs")
			dropAll(t, refs)
			writeFile(t, refs, "")
			if err := os.Chmod(refs, 0o755); err != nil {
				t.Fatal(err)
			}
		}, store + " holds a login", []string{"tools/app"}},
		{"a commondir file", func(t *testing.T, f fixture, bare string) {
			outside := filepath.Join(f.root, "outside")
			bareWithLogin(t, outside)
			dropAll(t, filepath.Join(bare, "objects"), filepath.Join(bare, "refs"))
			writeFile(t, filepath.Join(bare, "commondir"), outside+"\n")
		}, "the git configuration of " + store + " ", []string{"tools/app"}},
		{"no HEAD", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			dropAll(t, filepath.Join(bare, "HEAD"))
		}, store + " is an incomplete git directory", []string{"tools/app"}},
		{"no objects", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			dropAll(t, filepath.Join(bare, "objects"))
		}, store + " is an incomplete git directory", []string{"tools/app"}},
		{"no refs", func(t *testing.T, _ fixture, bare string) {
			putLogin(t, bare)
			dropAll(t, filepath.Join(bare, "refs"))
		}, store + " is an incomplete git directory", []string{"tools/app"}},
		{"a repository inside", func(t *testing.T, _ fixture, bare string) {
			inner := filepath.Join(bare, "inner")
			gitRun(t, bare, "init", "-q", inner)
			putLogin(t, inner)
		}, store + "/inner/.git holds a login", []string{"tools/app", store}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			bare := filepath.Join(f.instance, filepath.FromSlash(store))
			gitRun(t, f.instance, "init", "-q", "--bare", bare)
			if err := f.checkStoredLogins(); err != nil {
				t.Fatalf("an ordinary bare repository is refused: %v", err)
			}
			c.put(t, f, bare)
			refusedFor(t, f.checkStoredLogins(), c.text)
			removalFinds(t, f, c.removal...)
		})
	}

	t.Run("a pull request's files", func(t *testing.T) {
		f := newFixture(t)
		clone := filepath.Join(f.instance, "pr-clone")
		gitRun(t, f.instance, "init", "-q", clone)
		bare := filepath.Join(clone, "store")
		bareWithLogin(t, bare)
		replaceByLink(t, bare, "objects")
		check := func() error {
			return CheckStoredLogins(context.Background(), f.instance, "pr-clone", f.home, os.Getenv("PATH"))
		}
		if err := check(); err != nil {
			t.Fatalf("a folder that only looks like a git directory is refused: %v", err)
		}
		left := filepath.Join(clone, "left")
		bareWithLogin(t, left)
		dropAll(t, filepath.Join(left, "HEAD"))
		if err := check(); err != nil {
			t.Fatalf("what is left of a git directory is refused: %v", err)
		}
		writeFile(t, filepath.Join(clone, "tree", ".git"), "gitdir: "+bare+"\n")
		refusedFor(t, check(), "pr-clone/tree holds a login")
	})
}

// Every folder under a modules/ that holds a config is judged or refused.
func TestCheckStoredLogins_Modules(t *testing.T) {
	const modules = "tools/app/.git/modules/"
	for _, c := range []struct {
		name  string
		store string // the store that is made, under modules/
		put   func(t *testing.T, f fixture, dir string)
		text  string
		// removal is what a removal's walk finds beside the clone.
		removal []string
	}{
		{"no HEAD", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "lib is an incomplete git directory", nil},
		{"no objects", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "objects"))
		}, modules + "lib is an incomplete git directory", nil},
		{"only a config", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"), filepath.Join(dir, "objects"), filepath.Join(dir, "refs"))
		}, modules + "lib is an incomplete git directory", nil},
		{"no HEAD, a / in the name", "third/lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "third/lib is an incomplete git directory", nil},
		{"a commondir file", "lib", func(t *testing.T, f fixture, dir string) {
			outside := filepath.Join(f.root, "outside")
			bareWithLogin(t, outside)
			dropAll(t, filepath.Join(dir, "config"), filepath.Join(dir, "objects"), filepath.Join(dir, "refs"))
			writeFile(t, filepath.Join(dir, "commondir"), outside+"\n")
		}, "the git configuration of " + modules + "lib ", nil},
		{"a store in another", "lib/inner", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
		}, modules + "lib/inner holds a login", []string{modules + "lib"}},
		{"a store in another's logs", "lib/logs", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
		}, modules + "lib/logs holds a login", []string{modules + "lib"}},
		{"what is left of one in another's objects", "lib/objects", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "lib/objects is an incomplete git directory", []string{modules + "lib"}},
		{"a link to a store in another", "lib/inner", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
			replaceByLink(t, filepath.Dir(dir), "inner")
		}, modules + "lib/inner is a symlink", []string{modules + "lib"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			dir := filepath.Join(f.clone, ".git", "modules", filepath.FromSlash(c.store))
			gitRun(t, f.instance, "init", "-q", "--bare", dir)
			putLogin(t, dir)
			c.put(t, f, dir)
			refusedFor(t, f.checkStoredLogins(), c.text)
			removalFinds(t, f, append([]string{"tools/app"}, c.removal...)...)
		})
	}

	for name, shown := range map[string]string{"modules": "modules", "worktrees": "worktrees/lib"} {
		t.Run("a "+name+" folder that can't be entered", func(t *testing.T) {
			f := newFixture(t)
			dir := filepath.Join(f.clone, ".git", name)
			if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
			closeDir(t, dir, 0o400)
			refusedFor(t, f.checkStoredLogins(), "unreadable: tools/app/.git/"+shown+": permission denied")
		})
	}
}

// A linked worktree's submodules have their stores in its admin directory,
// where they stay when the submodule or the work tree is gone.
func TestCheckStoredLogins_WorktreeModules(t *testing.T) {
	const store = "tools/app/.git/worktrees/tree/modules/lib"
	for _, c := range []struct {
		name string
		put  func(t *testing.T, tree string)
		text string
	}{
		{"checked out", func(*testing.T, string) {}, "tree/lib holds a login"},
		{"the submodule put away", func(t *testing.T, tree string) {
			gitRun(t, tree, "submodule", "deinit", "-q", "-f", "lib")
		}, store + " holds a login"},
		{"the work tree gone", func(t *testing.T, tree string) { dropAll(t, tree) }, "the git configuration of " + store + " can't be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			src := filepath.Join(outsideDir(t), "src")
			commitRepo(t, src)
			tree := filepath.Join(f.instance, "tree")
			gitRun(t, f.clone, "worktree", "add", "-q", tree)
			gitRun(t, tree, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "lib")
			gitRun(t, tree, "commit", "-q", "-m", "sub")
			if err := f.checkStoredLogins(); err != nil {
				t.Fatalf("a submodule in a linked worktree is refused: %v", err)
			}
			putLogin(t, filepath.Join(tree, "lib"))
			c.put(t, tree)
			refusedFor(t, f.checkStoredLogins(), c.text)
		})
	}
}

// A folder a .git file names is searched whatever it looks like.
func TestCheckStoredLogins_NamedFolder(t *testing.T) {
	f := newFixture(t)
	named := filepath.Join(f.instance, "tools", "named")
	writeFile(t, filepath.Join(named, "config"), "")
	writeFile(t, filepath.Join(named, "modules", "lib", "config"), "")
	if err := f.checkStoredLogins(); err != nil {
		t.Fatalf("a folder no .git file names is refused: %v", err)
	}
	writeFile(t, filepath.Join(f.instance, "tools", "tree", ".git"), "gitdir: "+named+"\n")
	refusedFor(t, f.checkStoredLogins(), "tools/named/modules/lib is an incomplete git directory")
}

// The instance is the folder its path leads to.
func TestCheckStoredLogins_InstanceThroughALink(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "linked-instance")
	if err := os.Symlink(f.instance, link); err != nil {
		t.Fatal(err)
	}
	check := func(reviewClone string) error {
		return CheckStoredLogins(context.Background(), link, reviewClone, f.home, os.Getenv("PATH"))
	}
	for _, reviewClone := range []string{"", "pr-clone"} {
		if err := check(reviewClone); err != nil {
			t.Errorf("refused: %v", err)
		}
	}
	putLogin(t, f.clone)
	for _, reviewClone := range []string{"", "pr-clone"} {
		refusedFor(t, check(reviewClone), "tools/app holds a login")
	}
}

// Submodules, with a / in the name or not, a linked hook in each, and branches of
// any name pass.
func TestCheckStoredLogins_OrdinaryLayoutsPass(t *testing.T) {
	f := newFixture(t)
	src := filepath.Join(outsideDir(t), "src")
	commitRepo(t, src)
	tree := filepath.Join(f.instance, "tree")
	gitRun(t, f.clone, "worktree", "add", "-q", tree)
	dirs := []string{f.clone, tree}
	for _, name := range []string{"lib", "third/lib", "config/lib"} {
		for _, dir := range []string{f.clone, tree} {
			gitRun(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "--name", name, src, "sub/"+name)
			dirs = append(dirs, filepath.Join(dir, "sub", filepath.FromSlash(name)))
		}
	}
	hook := filepath.Join(outsideDir(t), "hook")
	writeFile(t, hook, "#!/bin/sh\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"modules/lib", "modules/third/lib", "worktrees/tree/modules/lib"} {
		hooks := filepath.Join(f.clone, ".git", filepath.FromSlash(module), "hooks")
		if err := os.MkdirAll(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(hook, filepath.Join(hooks, "pre-commit")); err != nil {
			t.Fatal(err)
		}
	}
	for i, dir := range dirs {
		gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
		for _, branch := range []string{"config", "modules/lib/config", "HEAD-1/config"} {
			if i == 1 {
				branch = "tree-" + branch // it shares its branches with the clone
			}
			gitRun(t, dir, "branch", branch)
		}
	}
	if err := f.checkStoredLogins(); err != nil {
		t.Errorf("refused: %v", err)
	}
}

// An instance with no repository says so, and nothing else does.
func TestCheckStoredLogins_NoRepository(t *testing.T) {
	for _, reviewClone := range []string{"", "pr-clone"} {
		f := newFixture(t)
		check := func() error {
			return CheckStoredLogins(context.Background(), f.instance, reviewClone, f.home, os.Getenv("PATH"))
		}
		if err := check(); err != nil {
			t.Errorf("refused with a clone: %v", err)
		}
		dropAll(t, f.clone)
		if err := check(); !errors.Is(err, ErrNoRepository) || !errors.Is(err, ErrStoredLogin) || errors.Is(err, ErrReviewFiles) {
			t.Errorf("without a clone: %v, want ErrNoRepository", err)
		}
		gitRun(t, f.instance, "init", "-q", f.clone)
		putLogin(t, f.clone)
		if err := check(); err == nil || errors.Is(err, ErrNoRepository) {
			t.Errorf("with a login: %v, want another refusal", err)
		}
	}
}
