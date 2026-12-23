package removaltest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// RespellGit renames the .git entry in dir, a file or a directory, to .GIT,
// and returns its new path. The new name must be the one dir's listing
// returns: a disk that keeps the old case on a rename can't hold the case
// the test needs. Such a test is skipped, except on macOS in CI (GOOS darwin
// with CI set), where it fails: the runners' disk ignores letter case, a
// skip there wouldn't show in the log, and no other job runs the test.
func RespellGit(t *testing.T, dir string) string {
	t.Helper()
	to := filepath.Join(dir, ".GIT")
	if err := os.Rename(filepath.Join(dir, ".git"), to); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == ".GIT" {
			return to
		}
	}
	notHeldHere(t, "the disk kept .git on a rename to .GIT")
	return to
}

// LookupFolds requires that a lookup of dir/.git finds the entry dir's
// listing returns as .GIT, as on a disk that ignores letter case. Where the
// disk tells the cases apart the test is skipped, except on macOS in CI,
// where it fails as RespellGit's does.
func LookupFolds(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		notHeldHere(t, "a lookup of .git doesn't find .GIT: "+err.Error())
	}
}

func notHeldHere(t *testing.T, why string) {
	t.Helper()
	if runtime.GOOS == "darwin" && os.Getenv("CI") != "" {
		t.Fatalf("this disk can't hold the case the test needs, so it tests nothing: %s", why)
	}
	t.Skipf("this disk can't hold the case the test needs: %s", why)
}
