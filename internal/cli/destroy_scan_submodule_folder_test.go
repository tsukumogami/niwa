package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// scanPlace is a submodule checked out in the repository at owner.
type scanPlace struct {
	scanSubmodules
	owner, name string
	// repo is the repository the scan files the finding under, and store the
	// submodule's own.
	repo, store string
}

func (p scanPlace) dir() string { return filepath.Join(p.owner, p.name) }

// drop deletes what is at each path, which has to be there.
func (p scanPlace) drop(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// uninitialized leaves the submodule as a clone that never checked it out has it.
func (p scanPlace) uninitialized(t *testing.T) {
	t.Helper()
	passGit(t, p.owner, "submodule", "deinit", "-q", "-f", p.name)
	p.drop(t, p.store)
}

// eachScanPlace runs test for a submodule of the clone, of another submodule and
// of a linked worktree.
func eachScanPlace(t *testing.T, test func(t *testing.T, p scanPlace)) {
	t.Helper()
	t.Run("in the clone", func(t *testing.T) {
		s := newScanSubmodules(t)
		test(t, scanPlace{s, s.clone, "sub", "app", filepath.Join(s.clone, ".git", "modules", "sub")})
	})
	t.Run("in another submodule", func(t *testing.T) {
		s := newScanSubmodules(t)
		test(t, scanPlace{s, s.sub, "nested", "app/sub", filepath.Join(s.clone, ".git", "modules", "sub", "modules", "nested")})
	})
	t.Run("in a worktree", func(t *testing.T) {
		s := newScanSubmodules(t)
		side := filepath.Join(s.root, "alpha", "side")
		passGit(t, s.clone, "worktree", "add", "-q", "--detach", side)
		passGit(t, side, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
		test(t, scanPlace{s, side, "sub", "app", filepath.Join(s.clone, ".git", "worktrees", "side", "modules", "sub")})
	})
}

func TestDestroyScanSubmodule_FindsFilesWhereItHasNoRepository(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, p scanPlace)
		// file is whether a file or link stands in the folder's place.
		file bool
	}{
		{"never checked out", func(t *testing.T, p scanPlace) {
			p.uninitialized(t)
			writeTestFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		}, false},
		{"put away", func(t *testing.T, p scanPlace) {
			passGit(t, p.owner, "submodule", "deinit", "-q", "-f", p.name)
			writeTestFile(t, filepath.Join(p.dir(), "new.txt"), "new\n")
		}, false},
		{"its .git file deleted", func(t *testing.T, p scanPlace) {
			p.drop(t, filepath.Join(p.dir(), ".git"))
			writeTestFile(t, filepath.Join(p.dir(), "README"), "changed\n")
		}, false},
		{"its .git file and repository deleted", func(t *testing.T, p scanPlace) {
			p.drop(t, filepath.Join(p.dir(), ".git"), p.store)
			writeTestFile(t, filepath.Join(p.dir(), "README"), "changed\n")
		}, false},
		{"a file in its place", func(t *testing.T, p scanPlace) {
			p.uninitialized(t)
			p.drop(t, p.dir())
			writeTestFile(t, p.dir(), "new\n")
		}, true},
		{"a link in its place", func(t *testing.T, p scanPlace) {
			p.uninitialized(t)
			p.drop(t, p.dir())
			if err := os.Symlink(t.TempDir(), p.dir()); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachScanPlace(t, func(t *testing.T, p scanPlace) {
				c.put(t, p)
				shown := p.name + "/"
				if c.file {
					shown = p.name
				}
				want := p.repo + "|" + string(workspace.LossUntracked) + "||content git's status doesn't show, where a submodule has no repository: " + shown
				got := p.scan(t)
				for _, f := range got {
					if filepath.ToSlash(f) == want {
						return
					}
				}
				t.Errorf("findings %q; want %q", got, want)
			})
		})
	}
}

// A path with characters that don't print is shown quoted, with those characters
// spelled out.
func TestDestroyScanSubmodule_ShowsTheFolderQuoted(t *testing.T) {
	const name = "s\x1b[2Kub"
	s := newScanSubmodules(t)
	head := passGitOut(t, s.clone, "rev-parse", "HEAD")
	passGit(t, s.clone, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(head)+","+name)
	passGit(t, s.clone, "commit", "-q", "-m", "add a submodule")
	passGit(t, s.clone, "push", "-q", "origin", "HEAD")
	writeTestFile(t, filepath.Join(s.clone, name, "new.txt"), "new\n")
	const want = `where a submodule has no repository: "s\x1b[2Kub/"`
	if got := s.scan(t); len(got) != 1 || !strings.HasSuffix(got[0], want) {
		t.Errorf("findings %q; want one that ends with %q", got, want)
	}
}

func TestDestroyScanSubmodule_EmptyOrMissingFolderHasNoFinding(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "empty"
		if missing {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			eachScanPlace(t, func(t *testing.T, p scanPlace) {
				p.uninitialized(t)
				if missing {
					p.drop(t, p.dir())
				}
				if got := p.scan(t); len(got) != 0 {
					t.Errorf("findings %q, want none", got)
				}
			})
		})
	}
}

// An unreadable folder stops the destroy: as a finding, or, in a linked worktree,
// as an error of the scan. It did so before the scan looked into these folders too.
func TestDestroyScanSubmodule_ListsAFolderItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a closed folder")
	}
	eachScanPlace(t, func(t *testing.T, p scanPlace) {
		p.uninitialized(t)
		if err := os.Chmod(p.dir(), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p.dir(), 0o755) })
		rel, err := filepath.Rel(filepath.Join(p.root, "alpha"), p.dir())
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.tryScan(t)
		if err != nil {
			got = append(got, err.Error())
		}
		if !strings.Contains(filepath.ToSlash(strings.Join(got, "\n")), filepath.ToSlash(rel)) {
			t.Errorf("findings %q; want one that names %s", got, rel)
		}
	})
}

// The refusal a person reads names the folder and says why git doesn't show it.
func TestResetCheck_FilesWhereASubmoduleHasNoRepositoryRefuse(t *testing.T) {
	root, _, clone := resetCheckInstance(t, nil)
	sub := addResetSubmodule(t, clone)
	passGit(t, clone, "push", "-q", "origin", "main")
	passGit(t, clone, "submodule", "deinit", "-q", "-f", "sub")
	if err := os.RemoveAll(filepath.Join(clone, ".git", "modules", "sub")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(sub, "new.txt"), "new\n")
	err, stderr := runResetCheck(t)
	assertResetRefused(t, root, err, stderr, "app: content git's status doesn't show, where a submodule has no repository: sub/")
}
