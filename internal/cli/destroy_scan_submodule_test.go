package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The scan that cleanup and an unforced destroy or reset run is asked alone here,
// without the removal rule beside it: neither may count on the other to find a
// submodule's work.

// scanSubmodules is an instance whose clone holds the submodule sub, and sub the
// submodule nested, everything pushed.
type scanSubmodules struct{ root, clone, sub, nested string }

func newScanSubmodules(t *testing.T) scanSubmodules {
	t.Helper()
	remote := func(name string) (url, seed string) {
		bare := filepath.Join(canonicalTempDir(t), name+".git")
		seed = filepath.Join(canonicalTempDir(t), name)
		resetCheckRepo(t, seed)
		passGit(t, seed, "init", "-q", "--bare", "-b", "main", bare)
		passGit(t, seed, "remote", "add", "origin", "file://"+bare)
		passGit(t, seed, "push", "-q", "origin", "main")
		return "file://" + bare, seed
	}
	nestedURL, _ := remote("nested")
	subURL, subSeed := remote("sub")
	passGit(t, subSeed, "-c", "protocol.file.allow=always", "submodule", "add", "-q", nestedURL, "nested")
	passGit(t, subSeed, "commit", "-q", "-m", "add nested")
	passGit(t, subSeed, "push", "-q", "origin", "main")
	root, clone := destroyScanInstance(t, func(src string) {
		passGit(t, src, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subURL, "sub")
	})
	passGit(t, clone, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", "--recursive")
	sub := filepath.Join(clone, "sub")
	return scanSubmodules{root: root, clone: clone, sub: sub, nested: filepath.Join(sub, "nested")}
}

// scan runs the scan alone and returns its findings, each with the repository it
// is for.
func (s scanSubmodules) scan(t *testing.T) []string {
	t.Helper()
	got, err := s.tryScan(t)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// tryScan is scan for a case in which the scan itself may fail.
func (s scanSubmodules) tryScan(t *testing.T) ([]string, error) {
	t.Helper()
	inst := filepath.Join(s.root, "alpha")
	env := removalpass.NewRemovalEnv(s.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	worktrees := removalpass.NewDestroyWorktrees(context.Background(), s.root, inst, false)
	defer worktrees.Close()
	res := removalpass.RunDestroyScan(context.Background(), env, s.root, inst, worktrees, release.Set{}, false)
	return findingsOf(res), res.Err
}

// found checks that the scan has a finding of the kind for the repository rel in
// the clone.
func (s scanSubmodules) found(t *testing.T, rel string, kind workspace.LossKind) {
	t.Helper()
	got := s.scan(t)
	want := "app/" + rel + "|" + string(kind) + "|"
	for _, f := range got {
		if strings.HasPrefix(filepath.ToSlash(f), want) {
			return
		}
	}
	t.Errorf("findings %q; want one that starts with %q", got, want)
}

func TestDestroyScanSubmodule_CleanAndPushedHasNoFinding(t *testing.T) {
	if got := newScanSubmodules(t).scan(t); len(got) != 0 {
		t.Errorf("findings %q, want none", got)
	}
}

// scanWork is kinds of work the repository at dir can hold only on this disk, and
// the kind of finding the scan has for each.
var scanWork = []struct {
	name string
	kind workspace.LossKind
	put  func(t *testing.T, dir string)
}{
	{"a commit on the branch checked out", workspace.LossLocalOnlyBranch, func(t *testing.T, dir string) {
		passGit(t, dir, "checkout", "-q", "-b", "work")
		commitScanWork(t, dir)
	}},
	{"a commit on a branch that isn't checked out", workspace.LossLocalOnlyBranch, func(t *testing.T, dir string) {
		passGit(t, dir, "checkout", "-q", "-b", "work")
		commitScanWork(t, dir)
		passGit(t, dir, "checkout", "-q", "--detach", "HEAD~1")
	}},
	{"a commit on a detached HEAD", workspace.LossDetachedOrphan, func(t *testing.T, dir string) {
		passGit(t, dir, "checkout", "-q", "--detach")
		commitScanWork(t, dir)
	}},
	{"a stash", workspace.LossStash, func(t *testing.T, dir string) {
		writeTestFile(t, filepath.Join(dir, "README"), "stashed\n")
		passGit(t, dir, "stash", "-q")
	}},
	{"a staged change", workspace.LossWorkingTreeDirty, func(t *testing.T, dir string) {
		writeTestFile(t, filepath.Join(dir, "README"), "staged\n")
		passGit(t, dir, "add", "README")
	}},
	{"a changed file", workspace.LossWorkingTreeDirty, func(t *testing.T, dir string) {
		writeTestFile(t, filepath.Join(dir, "README"), "changed\n")
	}},
	{"an untracked file", workspace.LossUntracked, func(t *testing.T, dir string) {
		writeTestFile(t, filepath.Join(dir, "new.txt"), "new\n")
	}},
}

func commitScanWork(t *testing.T, dir string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "work.txt"), "only here\n")
	passGit(t, dir, "add", "work.txt")
	passGit(t, dir, "commit", "-q", "-m", "only here")
}

func TestDestroyScanSubmodule_FindsEachKindOfWork(t *testing.T) {
	for _, c := range scanWork {
		t.Run(c.name, func(t *testing.T) {
			t.Run("in the clone's submodule", func(t *testing.T) {
				s := newScanSubmodules(t)
				c.put(t, s.sub)
				s.found(t, "sub", c.kind)
			})
			t.Run("in a submodule's submodule", func(t *testing.T) {
				s := newScanSubmodules(t)
				c.put(t, s.nested)
				s.found(t, "sub/nested", c.kind)
			})
		})
	}
}

// A worktree made from a submodule is read too.
func TestDestroyScanSubmodule_FindsTheWorkOfItsOwnWorktree(t *testing.T) {
	s := newScanSubmodules(t)
	own := filepath.Join(s.root, "alpha", "own")
	passGit(t, s.sub, "worktree", "add", "-q", "--detach", own)
	writeTestFile(t, filepath.Join(own, "README"), "changed\n")
	got := s.scan(t)
	for _, f := range got {
		if strings.Contains(f, "|"+string(workspace.LossWorkingTreeDirty)+"|") {
			return
		}
	}
	t.Errorf("findings %q; want the changed file of the worktree", got)
}

// The scan reads no repository that has nothing checked out, so it lists each,
// whatever it holds.
func TestDestroyScanSubmodule_ListsOnePutAway(t *testing.T) {
	s := newScanSubmodules(t)
	writeTestFile(t, filepath.Join(s.nested, "README"), "stashed\n")
	passGit(t, s.nested, "stash", "-q")
	passGit(t, s.clone, "submodule", "deinit", "-q", "-f", "sub")
	s.found(t, ".git/modules/sub", workspace.LossScanError)
	s.found(t, ".git/modules/sub/modules/nested", workspace.LossScanError)
}

func TestDestroyScanSubmodule_ListsOneItCantRead(t *testing.T) {
	for _, c := range []struct{ name, file string }{
		{"its index", "index"},
		{"its configuration", "config"},
		{"its branch", "refs/heads/main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScanSubmodules(t)
			writeTestFile(t, filepath.Join(s.clone, ".git", "modules", "sub", filepath.FromSlash(c.file)), "[broken\n")
			s.found(t, "sub", workspace.LossScanError)
		})
	}
}
