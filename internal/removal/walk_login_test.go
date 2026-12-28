package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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
	if w := removalWalk(t, f, want); len(w.keeps)+len(w.errs) != 0 {
		t.Errorf("a removal's walk keeps on %v and can't read %v, want neither", w.keeps, w.errs)
	}
}

// removalKeeps is removalFinds for a walk that keeps on the folder kept alone.
func removalKeeps(t *testing.T, f fixture, kept string, want ...string) {
	t.Helper()
	w := removalWalk(t, f, want)
	if len(w.errs) != 0 || len(w.keeps) != 1 || !slices.Equal(w.keeps[0].Paths, []string{kept}) {
		t.Errorf("a removal's walk keeps on %v and can't read %v, want a keep on %s alone", w.keeps, w.errs, kept)
	}
}

// removalWalk is a removal's walk of the instance, which must find the
// repositories in want.
func removalWalk(t *testing.T, f fixture, want []string) found {
	t.Helper()
	w := walkUnit(context.Background(), Unit{InstancePath: f.instance}, Policy{})
	var got []string
	for _, r := range w.repos {
		got = append(got, r.Rel)
	}
	if !slices.Equal(got, want) {
		t.Errorf("a removal's walk finds %v, want %v", got, want)
	}
	return w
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

// The instance's own folder is looked at like any other in it. Empty files there
// don't count, since a session's sandbox can leave some.
func TestCheckStoredLogins_InstanceFolder(t *testing.T) {
	parts := []string{"HEAD", "objects", "refs", "config"}
	bare := func(t *testing.T, f fixture) {
		gitRun(t, f.root, "init", "-q", "--bare", f.instance)
	}
	for _, c := range []struct {
		name string
		put  func(t *testing.T, f fixture)
		text string // "" for an instance that passes
	}{
		{"a bare repository", bare, ""},
		{"a bare repository with a login", func(t *testing.T, f fixture) {
			bare(t, f)
			putLogin(t, f.instance)
		}, "the git configuration of . holds a login"},
		{"one without its HEAD", func(t *testing.T, f fixture) {
			bare(t, f)
			putLogin(t, f.instance)
			dropAll(t, filepath.Join(f.instance, "HEAD"))
		}, ". is an incomplete git directory"},
		{"one with an empty HEAD", func(t *testing.T, f fixture) {
			bare(t, f)
			putLogin(t, f.instance)
			writeFile(t, filepath.Join(f.instance, "HEAD"), "")
		}, ". is an incomplete git directory"},
		{"a config of something else", func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, "config"), "text\n")
		}, ""},
		{"empty files", func(t *testing.T, f fixture) {
			for _, name := range parts {
				writeFile(t, filepath.Join(f.instance, name), "")
			}
		}, ""},
		{"empty files beside a config", func(t *testing.T, f fixture) {
			for _, name := range parts[:3] {
				writeFile(t, filepath.Join(f.instance, name), "")
			}
			writeFile(t, filepath.Join(f.instance, "config"), "text\n")
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			gitRun(t, f.instance, "init", "-q", filepath.Join(f.instance, "pr-clone"))
			c.put(t, f)
			for _, reviewClone := range []string{"", "pr-clone"} {
				err := CheckStoredLogins(context.Background(), f.instance, reviewClone, f.home, os.Getenv("PATH"))
				if c.text != "" {
					refusedFor(t, err, c.text)
				} else if err != nil {
					t.Errorf("refused with the review clone %q: %v", reviewClone, err)
				}
			}
			removalFinds(t, f, "pr-clone", "tools/app")
		})
	}
}

// A folder with the parts of a git directory and no configuration passes, unless
// a .git file names it.
func TestCheckStoredLogins_FixtureWithoutConfig(t *testing.T) {
	f := newFixture(t)
	bare := filepath.Join(f.clone, "testdata", "bare")
	gitRun(t, f.instance, "init", "-q", "--bare", bare)
	dropAll(t, filepath.Join(bare, "config"))
	if err := f.checkStoredLogins(); err != nil {
		t.Fatalf("refused: %v", err)
	}
	removalFinds(t, f, "tools/app", "tools/app/testdata/bare")
	writeFile(t, filepath.Join(f.instance, "tools", "tree", ".git"), "gitdir: "+bare+"\n")
	refusedFor(t, f.checkStoredLogins(), "the git configuration of tools/tree can't be read")
}

// A repository kept in a .git folder is read like any other. Anything else named
// .git there is refused. A linked worktree may lie in a bare repository.
func TestCheckStoredLogins_DotGitInAGitFolder(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, path string)
	}{
		{"a folder without its HEAD", func(t *testing.T, path string) {
			gitRun(t, filepath.Dir(path), "init", "-q")
			dropAll(t, filepath.Join(path, "HEAD"))
		}},
		{"a folder without a config", func(t *testing.T, path string) {
			gitRun(t, filepath.Dir(path), "init", "-q")
			dropAll(t, filepath.Join(path, "config"))
		}},
		{"an empty folder", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file", func(t *testing.T, path string) { writeFile(t, path, "text\n") }},
		{"a link", func(t *testing.T, path string) {
			if err := os.Symlink("nowhere", path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		for _, dir := range []string{"tool", "refs/heads", "objects/tool"} {
			t.Run(c.name+" in "+dir, func(t *testing.T) {
				f := newFixture(t)
				path := filepath.Join(f.clone, ".git", filepath.FromSlash(dir), ".git")
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				c.put(t, path)
				refusedFor(t, f.checkStoredLogins(), "tools/app/.git/"+dir+"/.git is inside a git directory")
				removalFinds(t, f, "tools/app")
			})
		}
	}

	for _, dir := range []string{"hooks", "refs/heads", "logs/refs", "objects/tool"} {
		t.Run("a repository in "+dir, func(t *testing.T) {
			f := newFixture(t)
			inner := filepath.Join(f.clone, ".git", filepath.FromSlash(dir))
			gitRun(t, f.instance, "init", "-q", inner)
			if err := f.checkStoredLogins(); err != nil {
				t.Fatalf("refused without a login: %v", err)
			}
			putLogin(t, inner)
			refusedFor(t, f.checkStoredLogins(), "the git configuration of tools/app/.git/"+dir+"/.git holds a login")
			removalFinds(t, f, "tools/app")
		})
	}

	t.Run("one below refs with a commondir file", func(t *testing.T) {
		f := newFixture(t)
		outside := filepath.Join(f.root, "outside")
		bareWithLogin(t, outside)
		inner := filepath.Join(f.clone, ".git", "refs", "heads", ".git")
		writeFile(t, filepath.Join(inner, "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(inner, "commondir"), outside+"\n")
		refusedFor(t, f.checkStoredLogins(), "the git configuration of tools/app/.git/refs/heads/.git ")
	})

	t.Run("a worktree in a bare repository", func(t *testing.T) {
		f := newFixture(t)
		bare := filepath.Join(f.instance, "tools", "bare")
		gitRun(t, f.clone, "commit", "-q", "--allow-empty", "-m", "one")
		gitRun(t, f.instance, "clone", "-q", "--bare", f.clone, bare)
		tree := filepath.Join(bare, "tree")
		gitRun(t, bare, "worktree", "add", "-q", "-b", "side", tree)
		if err := f.checkStoredLogins(); err != nil {
			t.Fatalf("refused: %v", err)
		}
		gitRun(t, bare, "config", "extensions.worktreeConfig", "true")
		gitRun(t, tree, "config", "--worktree", "http.extraHeader", "X-Key: "+madeUpLogin)
		refusedFor(t, f.checkStoredLogins(), "tools/bare/tree holds a login")
	})
}

// Below a repository's own refs, logs and objects a whole repository is judged,
// and nothing less counts.
func TestCheckStoredLogins_BelowOwnFolders(t *testing.T) {
	for _, store := range []string{"", "modules/lib/"} {
		for _, dir := range []string{"refs/heads", "logs/refs", "objects/pack"} {
			t.Run(store+dir, func(t *testing.T) {
				f := newFixture(t)
				finds := []string{"tools/app"}
				rel := store + dir + "/inner"
				if store != "" {
					gitRun(t, f.instance, "init", "-q", "--bare", filepath.Join(f.clone, ".git", "modules", "lib"))
					finds = append(finds, "tools/app/.git/modules/lib", "tools/app/.git/"+rel)
				}
				inner := filepath.Join(f.clone, ".git", filepath.FromSlash(rel))
				gitRun(t, f.instance, "init", "-q", "--bare", inner)
				putLogin(t, inner)
				refusedFor(t, f.checkStoredLogins(), "tools/app/.git/"+rel+" holds a login")
				removalFinds(t, f, finds...)
				dropAll(t, filepath.Join(inner, "objects"))
				if err := f.checkStoredLogins(); err != nil {
					t.Errorf("refused for less than a repository: %v", err)
				}
			})
		}
	}
}

// A branch may be named commondir.
func TestCheckStoredLogins_BranchNamedCommondir(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "commit", "-q", "--allow-empty", "-m", "one")
	gitRun(t, f.clone, "update-ref", "refs/remotes/origin/commondir", "HEAD")
	gitRun(t, f.clone, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/commondir")
	if err := f.checkStoredLogins(); err != nil {
		t.Errorf("refused: %v", err)
	}
}

// A folder that is gone by the time the walk reads it is passed over below refs,
// logs and objects. Anywhere else, or when it can't be read, it's refused.
func TestStoreVisitor_FolderNotRead(t *testing.T) {
	f := newFixture(t)
	gitDir := filepath.Join(f.clone, ".git")
	for _, c := range []struct {
		dir  string
		err  error
		want int
	}{
		{"refs/heads/topic", syscall.ENOENT, 0},
		{"logs/refs/heads", syscall.ENOENT, 0},
		{"objects/ab", syscall.ENOENT, 0},
		{"objects/ab", syscall.EACCES, 1},
		{"refs", syscall.ENOENT, 1},
		{"objects", syscall.ENOENT, 1},
		{"hooks", syscall.ENOENT, 1},
		{"modules/lib", syscall.ENOENT, 1},
	} {
		t.Run(c.dir+", "+c.err.Error(), func(t *testing.T) {
			path := filepath.Join(gitDir, filepath.FromSlash(c.dir))
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			w, visit, entry := visitorAt(t, f, gitDir, path)
			if got := visit(path, entry, &fs.PathError{Op: "open", Path: path, Err: c.err}); got != filepath.SkipDir {
				t.Errorf("the walk goes on with %v, want SkipDir", got)
			}
			if len(w.f.errs) != c.want {
				t.Errorf("%d folders unread, want %d", len(w.f.errs), c.want)
			}
		})
	}
}

// visitorAt is a walk of gitDir and its visitor, with the entry for path.
func visitorAt(t *testing.T, f fixture, gitDir, path string) (*walker, fs.WalkDirFunc, fs.DirEntry) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	w := newWalker(context.Background(), Unit{InstancePath: f.instance}, Policy{})
	w.everyStore = true
	return w, w.storeVisitor(gitDir), fs.FileInfoToDirEntry(info)
}

// A repository that was found is refused when it, or its config, is gone before
// it is read, below refs, logs and objects too.
func TestCheckStoredLogins_FoundRepositoryGone(t *testing.T) {
	for _, dir := range []string{"modules/lib", "objects/tool/lib"} {
		t.Run("during the walk, "+dir, func(t *testing.T) {
			f := newFixture(t)
			gitDir := filepath.Join(f.clone, ".git")
			store := filepath.Join(gitDir, filepath.FromSlash(dir))
			gitRun(t, f.instance, "init", "-q", "--bare", store)
			w, visit, entry := visitorAt(t, f, gitDir, store)
			if err := visit(store, entry, nil); err != nil || len(w.f.repos) != 1 {
				t.Fatalf("%d repositories found, want 1: %v", len(w.f.repos), err)
			}
			_ = visit(store, entry, &fs.PathError{Op: "open", Path: store, Err: syscall.ENOENT})
			if len(w.f.errs) != 1 {
				t.Errorf("%d folders unread, want 1", len(w.f.errs))
			}
		})
		for _, gone := range []string{"", "config"} {
			t.Run("after the walk, "+filepath.Join(dir, gone), func(t *testing.T) {
				f := newFixture(t)
				store := filepath.Join(f.clone, ".git", filepath.FromSlash(dir))
				gitRun(t, f.instance, "init", "-q", "--bare", store)
				ctx := context.Background()
				root := canonical(f.instance)
				dirs := filterPATH(os.Getenv("PATH"), root)
				e := &Env{Root: root, Home: f.home, PATH: strings.Join(dirs, ":"), Git: lookIn(dirs, "git", root)}
				found := walkLogins(ctx, root)
				if err := e.judgeLogins(ctx, ctx, found, 0); err != nil {
					t.Fatalf("refused while it's there: %v", err)
				}
				dropAll(t, filepath.Join(store, gone))
				refusedFor(t, e.judgeLogins(ctx, ctx, found, 0), "tools/app/.git/"+dir)
			})
		}
	}
}

// A program's own config in a submodule's store passes, as it does in a clone's
// .git.
func TestCheckStoredLogins_OtherConfigInAStore(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"lib", "third/lib"} {
		gitRun(t, f.instance, "init", "-q", "--bare", filepath.Join(f.clone, ".git", "modules", filepath.FromSlash(name)))
	}
	for _, dir := range []string{"", "modules/lib", "modules/third/lib"} {
		for _, own := range []string{"tool", "hooks", "tool/part"} {
			writeFile(t, filepath.Join(f.clone, ".git", filepath.FromSlash(dir), filepath.FromSlash(own), "config"), "text\n")
		}
	}
	if err := f.checkStoredLogins(); err != nil {
		t.Fatalf("refused: %v", err)
	}
	inner := filepath.Join(f.clone, ".git", "modules", "lib", "modules", "inner")
	writeFile(t, filepath.Join(inner, "config"), "text\n")
	refusedFor(t, f.checkStoredLogins(), "tools/app/.git/modules/lib/modules/inner is an incomplete git directory")
}

// Every folder under a modules/ that holds a config is judged or refused.
func TestCheckStoredLogins_Modules(t *testing.T) {
	const modules = "tools/app/.git/modules/"
	for _, c := range []struct {
		name  string
		store string // the store that is made, under modules/
		put   func(t *testing.T, f fixture, dir string)
		text  string
		// removal is what a removal's walk finds beside the clone, and kept what it
		// keeps on, under modules/.
		removal []string
		kept    string
	}{
		{"no HEAD", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "lib is an incomplete git directory", nil, "lib"},
		{"no objects", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "objects"))
		}, modules + "lib is an incomplete git directory", nil, "lib"},
		{"only a config", "lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"), filepath.Join(dir, "objects"), filepath.Join(dir, "refs"))
		}, modules + "lib is an incomplete git directory", nil, "lib"},
		{"no HEAD, a / in the name", "third/lib", func(t *testing.T, _ fixture, dir string) {
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "third/lib is an incomplete git directory", nil, "third/lib"},
		{"a commondir file", "lib", func(t *testing.T, f fixture, dir string) {
			outside := filepath.Join(f.root, "outside")
			bareWithLogin(t, outside)
			dropAll(t, filepath.Join(dir, "config"), filepath.Join(dir, "objects"), filepath.Join(dir, "refs"))
			writeFile(t, filepath.Join(dir, "commondir"), outside+"\n")
		}, "the git configuration of " + modules + "lib ", nil, "lib"},
		{"a store in another", "lib/inner", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
		}, modules + "lib/inner holds a login", []string{modules + "lib", modules + "lib/inner"}, ""},
		{"a store in another's logs", "lib/logs", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
		}, modules + "lib/logs holds a login", []string{modules + "lib", modules + "lib/logs"}, ""},
		{"what is left of one in another's objects", "lib/objects", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
			dropAll(t, filepath.Join(dir, "HEAD"))
		}, modules + "lib/objects is an incomplete git directory", []string{modules + "lib"}, "lib/objects"},
		{"a link to a store in another", "lib/inner", func(t *testing.T, f fixture, dir string) {
			gitRun(t, f.instance, "init", "-q", "--bare", filepath.Dir(dir))
			replaceByLink(t, filepath.Dir(dir), "inner")
		}, modules + "lib/inner is a symlink", []string{modules + "lib", modules + "lib/inner-real"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			dir := filepath.Join(f.clone, ".git", "modules", filepath.FromSlash(c.store))
			gitRun(t, f.instance, "init", "-q", "--bare", dir)
			putLogin(t, dir)
			c.put(t, f, dir)
			refusedFor(t, f.checkStoredLogins(), c.text)
			finds := append([]string{"tools/app"}, c.removal...)
			if c.kept == "" {
				removalFinds(t, f, finds...)
			} else {
				removalKeeps(t, f, modules+c.kept, finds...)
			}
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
