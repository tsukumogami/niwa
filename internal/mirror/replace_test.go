package mirror

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A store with a shallow file passes every check, so nothing rebuilds it by
// itself. Removing the state file is the way the guide gives a person to have
// it rebuilt (docs/guides/reference-clones.md): the link and the old store
// stay in place until the new one is linked, so a borrower reads all the
// while, and what only the old store held comes along.
func TestRemovingTheStateFileReplacesABrokenStore(t *testing.T) {
	f := seeded(t)
	work := filepath.Join(t.TempDir(), "work")
	testGit(t, filepath.Dir(work), "clone", "--quiet", f.remote, work)
	testGit(t, work, "commit", "--quiet", "--allow-empty", "-m", "second")
	testGit(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	old := f.store(t)
	// A commit the remote doesn't have, which only this store holds.
	kept := testGit(t, old, "--git-dir", old, "commit-tree", "-m", "only here", "refs/heads/main^{tree}")
	head := testGit(t, old, "--git-dir", old, "rev-parse", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(old, "shallow"), []byte(head+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.clone, "init", "--quiet")
	f.borrow(t)
	testGit(t, f.clone, "update-ref", "refs/heads/mine", kept)

	ensure := func() Result {
		t.Helper()
		res := EnsureHealthy(context.Background(), f.opts(), []Repo{f.repo()})
		if len(res) != 1 {
			t.Fatalf("results %+v, want one", res)
		}
		return res[0]
	}
	if res := ensure(); res.Outcome != OutcomeHealthy {
		t.Fatalf("with a shallow file: %+v; the guide says no check finds it", res)
	}

	if err := os.Remove(statePath(f.mdir(), "app")); err != nil {
		t.Fatal(err)
	}
	testGit(t, f.clone, "cat-file", "-e", kept)
	requireRestored(t, "after removing the state file", ensure())

	store := f.store(t)
	if store == old {
		t.Fatal("the link still names the old store")
	}
	if _, err := os.Lstat(filepath.Join(store, "shallow")); !os.IsNotExist(err) {
		t.Fatalf("the new store has a shallow file (%v)", err)
	}
	if _, err := os.Lstat(old); err != nil {
		t.Fatalf("the old store is gone: %v", err)
	}
	testGit(t, f.clone, "fsck", "--connectivity-only")
	testGit(t, f.clone, "cat-file", "-e", kept)
	if !f.storeHas(t, kept) {
		t.Fatal("the new store lacks the commit only the old one held")
	}
}
