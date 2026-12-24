package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// retryTreeOutside returns retrySnapshotTree of dir without the entries at or
// below any of the relative paths in skip.
func retryTreeOutside(t *testing.T, dir string, skip ...string) map[string]string {
	t.Helper()
	tree := retrySnapshotTree(t, dir)
	for rel := range tree {
		for _, s := range skip {
			if rel == s || strings.HasPrefix(rel, s+string(filepath.Separator)) {
				delete(tree, rel)
			}
		}
	}
	return tree
}

// retryTreesDiffer reports each entry that was added, removed or changed
// between before and after.
func retryTreesDiffer(t *testing.T, before, after map[string]string) {
	t.Helper()
	for rel, entry := range before {
		if got, ok := after[rel]; !ok {
			t.Errorf("%s is gone; it was %q", rel, entry)
		} else if got != entry {
			t.Errorf("%s went from %q to %q", rel, entry, got)
		}
	}
	for rel, entry := range after {
		if _, ok := before[rel]; !ok {
			t.Errorf("%s was added: %q", rel, entry)
		}
	}
}

// Undoing a step puts back every file, mode, link and directory it changed
// outside the repository directories and removes what it added there, never
// follows a link, and leaves a repository directory alone; the snapshot
// records nothing outside its root and finds nothing different afterwards.
func TestRetryWrites_UndoPutsBackWhatTheRunChanged(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "kept.txt")
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(outsideFile, "outside\n", 0o644)
	write(filepath.Join(root, "notes.md"), "before\n", 0o644)
	write(filepath.Join(root, "run.sh"), "#!/bin/sh\n", 0o755)
	write(filepath.Join(root, "gone.txt"), "removed by the run\n", 0o644)
	write(filepath.Join(root, "sub", "inner.txt"), "inner\n", 0o600)
	write(filepath.Join(root, "swapped", "inside.txt"), "inside\n", 0o644)
	write(filepath.Join(root, "g", "r", "repo-file"), "repository\n", 0o644)
	if err := os.Symlink(outsideFile, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(root, "g", "r")

	snap, err := takeRetrySnapshot(root, map[string]bool{repoDir: true})
	if err != nil {
		t.Fatalf("takeRetrySnapshot: %v", err)
	}
	for path := range snap.entries {
		if !pathUnder(root, path) {
			t.Errorf("the snapshot recorded %s, outside its root", path)
		}
		if pathUnder(repoDir, path) {
			t.Errorf("the snapshot recorded %s, in a repository directory", path)
		}
	}
	before := retryTreeOutside(t, root, filepath.Join("g", "r"))
	outsideBefore := retrySnapshotTree(t, outside)

	// What a step of a failed run might do.
	writes := &retryWrites{root: root, repoDirs: map[string]bool{repoDir: true}}
	var paths []string
	for _, name := range []string{"notes.md", "run.sh", "gone.txt", "sub", "link", "dirlink", "swapped", "created.txt", "created-dir", "g"} {
		paths = append(paths, filepath.Join(root, name))
	}
	done := writes.begin(paths...)
	write(filepath.Join(root, "notes.md"), "changed by the run\n", 0o644)
	if err := os.Chmod(filepath.Join(root, "run.sh"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "link"), "a file where the link was\n", 0o644)
	if err := os.Remove(filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "swapped")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "swapped")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "created.txt"), "created by the run\n", 0o644)
	write(filepath.Join(root, "created-dir", "deep", "file"), "created by the run\n", 0o644)
	write(filepath.Join(repoDir, "written-by-the-run"), "repository\n", 0o644)

	done()

	if err := writes.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if kept := snap.changed(); len(kept) != 0 {
		t.Errorf("changed = %v, want nothing", kept)
	}
	retryTreesDiffer(t, before, retryTreeOutside(t, root, filepath.Join("g", "r")))
	retryTreesDiffer(t, outsideBefore, retrySnapshotTree(t, outside))
	if _, err := os.Stat(filepath.Join(repoDir, "written-by-the-run")); err != nil {
		t.Errorf("the undo touched the repository directory: %v", err)
	}
}

// A failed retry removes each group directory its run made, the clone
// target's and any other group's, and keeps one that was there before or
// that still holds something.
func TestRestoreFailedRetry_RemovesTheGroupDirectoryTheRunMade(t *testing.T) {
	root := t.TempDir()
	kept := filepath.Join(root, "kept")
	if err := os.Mkdir(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(root, "made")
	busy := filepath.Join(root, "busy")
	other := filepath.Join(root, "other")
	repoDirs := map[string]bool{
		filepath.Join(kept, "a"):  true,
		filepath.Join(made, "b"):  true,
		filepath.Join(busy, "c"):  true,
		filepath.Join(busy, "d"):  true,
		filepath.Join(other, "e"): true,
	}
	snap, err := takeRetrySnapshot(root, repoDirs)
	if err != nil {
		t.Fatalf("takeRetrySnapshot: %v", err)
	}

	// What a failed run might leave: a clone in each target's group, the
	// busy group also holding another repository's directory the restore
	// never touches, and an empty group made for a repository it didn't
	// clone, as the pipeline makes every group it classifies.
	writes := &retryWrites{root: root, repoDirs: repoDirs}
	done := writes.begin(kept, made, busy, other)
	for dir := range repoDirs {
		if dir == filepath.Join(other, "e") {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	done()
	targets := map[string]cloneTarget{
		filepath.Join(kept, "a"): {fresh: true},
		filepath.Join(made, "b"): {fresh: true},
		filepath.Join(busy, "c"): {fresh: true},
	}
	named, err := restoreFailedRetry(snap, writes, targets)
	if err != nil {
		t.Fatalf("restoreFailedRetry: %v", err)
	}
	if want := []string{`"busy" (added)`}; !slices.Equal(named, want) {
		t.Errorf("named = %v, want %v", named, want)
	}
	if _, err := os.Lstat(made); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the group directory the run made is still there: %v", err)
	}
	if _, err := os.Lstat(other); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty group directory the run made for another repository is still there: %v", err)
	}
	if fi, err := os.Lstat(kept); err != nil || !fi.IsDir() {
		t.Errorf("the group directory that was there before is gone: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(busy, "d")); err != nil {
		t.Errorf("a group directory still holding a repository directory lost it: %v", err)
	}
	for dir := range targets {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the clone target %s is still there: %v", dir, err)
		}
	}
}

// A snapshot that would hold more than the limit is refused with
// errRetrySnapshotTooLarge; a link's target never counts toward it.
func TestRetrySnapshot_RefusesOverTheLimit(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "big"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "big-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "small"), make([]byte, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := retrySnapshotLimit
	t.Cleanup(func() { retrySnapshotLimit = orig })

	retrySnapshotLimit = 1024
	if _, err := takeRetrySnapshot(root, nil); err != nil {
		t.Errorf("a snapshot under the limit, a link to a large directory beside it, failed: %v", err)
	}
	retrySnapshotLimit = 8
	if _, err := takeRetrySnapshot(root, nil); !errors.Is(err, errRetrySnapshotTooLarge) {
		t.Errorf("takeRetrySnapshot over the limit = %v, want errRetrySnapshotTooLarge", err)
	}
}

// The repository directories are every listed name under every group the
// configuration declares or a repository names.
func TestRetryRepoDirs(t *testing.T) {
	cfg := &config.WorkspaceConfig{
		Groups: map[string]config.GroupConfig{"all": {}},
		Repos:  map[string]config.RepoOverride{"web": {URL: "file:///x/web.git", Group: "tools"}},
	}
	state := &InstanceState{Repos: map[string]RepoState{"api": {}}}
	got := retryRepoDirs(cfg, state, "/inst")
	for _, want := range []string{"/inst/all/web", "/inst/all/api", "/inst/tools/web", "/inst/tools/api"} {
		if !got[filepath.FromSlash(want)] {
			t.Errorf("%s isn't a repository directory: %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Errorf("got %d repository directories, want 4: %v", len(got), got)
	}
}
