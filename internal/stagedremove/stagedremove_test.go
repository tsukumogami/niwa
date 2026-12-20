package stagedremove

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkfile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newInstance(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mkfile(t, filepath.Join(dir, NiwaDir, "instance.json"), "{}")
	return dir
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func asStop(t *testing.T, err error) *Stop {
	t.Helper()
	var s *Stop
	if !errors.As(err, &s) {
		t.Fatalf("error = %v, want a *Stop", err)
	}
	return s
}

func TestStageEntry_MovesTheEntryWholeIntoStagingUnderAUniqueName(t *testing.T) {
	dir := newInstance(t)
	mkfile(t, filepath.Join(dir, "tools", "app", "a.txt"), "a")
	first, err := StageEntry(dir, "tools/app")
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, "tools", "app")) {
		t.Error("the entry is still at its own path")
	}
	if !strings.HasSuffix(first, "-app") {
		t.Errorf("staged name %q doesn't end in the entry's name", first)
	}
	if !exists(filepath.Join(dir, StagingRel, first, "a.txt")) {
		t.Error("the entry's contents didn't move whole into staging")
	}
	mkfile(t, filepath.Join(dir, "other", "app", "b.txt"), "b")
	second, err := StageEntry(dir, "other/app")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Errorf("two entries named app staged under one name %q", first)
	}
	if !HasStaging(dir) {
		t.Error("HasStaging is false with two staged entries")
	}
}

func TestStageEntry_RefusesWhatItMustNotStage(t *testing.T) {
	dir := newInstance(t)
	mkfile(t, filepath.Join(dir, "keep", "f"), "f")
	for _, rel := range []string{"", ".", "/abs", "../up", "a/../b", "a//b", ".niwa", ".niwa/instance.json", ".niwa/removing/x"} {
		if _, err := StageEntry(dir, rel); err == nil {
			t.Errorf("StageEntry(%q) succeeded", rel)
		}
	}
	if !exists(filepath.Join(dir, "keep", "f")) || !exists(filepath.Join(dir, NiwaDir, "instance.json")) {
		t.Error("a refused stage moved something")
	}
}

func TestStageEntry_ErrorPaths(t *testing.T) {
	t.Run("the instance directory is missing", func(t *testing.T) {
		_, err := StageEntry(filepath.Join(t.TempDir(), "nope"), "x")
		if s := asStop(t, err); !strings.Contains(s.Reason, "can't open the instance directory") {
			t.Errorf("reason = %q", s.Reason)
		}
	})
	t.Run("the instance is a link", func(t *testing.T) {
		real := newInstance(t)
		mkfile(t, filepath.Join(real, "x"), "x")
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := StageEntry(link, "x"); err == nil {
			t.Error("a linked instance was staged from")
		}
		if !exists(filepath.Join(real, "x")) {
			t.Error("the entry moved through a link")
		}
	})
	t.Run(".niwa is a link", func(t *testing.T) {
		dir := t.TempDir()
		elsewhere := t.TempDir()
		if err := os.Symlink(elsewhere, filepath.Join(dir, NiwaDir)); err != nil {
			t.Fatal(err)
		}
		mkfile(t, filepath.Join(dir, "x"), "x")
		if _, err := StageEntry(dir, "x"); err == nil {
			t.Error("staged through a linked .niwa")
		}
		if exists(filepath.Join(elsewhere, StagingDirName)) {
			t.Error("a staging directory was made through the link")
		}
	})
	t.Run("the staging directory is a link", func(t *testing.T) {
		dir := newInstance(t)
		elsewhere := t.TempDir()
		if err := os.Symlink(elsewhere, filepath.Join(dir, StagingRel)); err != nil {
			t.Fatal(err)
		}
		mkfile(t, filepath.Join(dir, "x"), "x")
		if _, err := StageEntry(dir, "x"); err == nil {
			t.Error("staged into a linked staging directory")
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
			t.Errorf("the link's target received %d entries", len(entries))
		}
	})
	t.Run("a parent on the way is a link", func(t *testing.T) {
		dir := newInstance(t)
		elsewhere := t.TempDir()
		mkfile(t, filepath.Join(elsewhere, "app", "f"), "f")
		if err := os.Symlink(elsewhere, filepath.Join(dir, "tools")); err != nil {
			t.Fatal(err)
		}
		if _, err := StageEntry(dir, "tools/app"); err == nil {
			t.Error("walked through a linked parent")
		}
		if !exists(filepath.Join(elsewhere, "app", "f")) {
			t.Error("the link's target lost its contents")
		}
	})
	t.Run("a parent on the way is a file", func(t *testing.T) {
		dir := newInstance(t)
		mkfile(t, filepath.Join(dir, "tools"), "not a dir")
		s := asStopOf(t, dir, "tools/app")
		if !strings.Contains(s.Reason, "not a real directory") {
			t.Errorf("reason = %q", s.Reason)
		}
	})
	t.Run("the entry isn't there", func(t *testing.T) {
		dir := newInstance(t)
		s := asStopOf(t, dir, "ghost")
		if !strings.Contains(s.Reason, "can't read") {
			t.Errorf("reason = %q", s.Reason)
		}
	})
	t.Run("staging can't be made", func(t *testing.T) {
		dir := newInstance(t)
		mkfile(t, filepath.Join(dir, "x"), "x")
		if err := os.Chmod(filepath.Join(dir, NiwaDir), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, NiwaDir), 0o755) })
		if os.Geteuid() == 0 {
			t.Skip("root writes through a read-only directory")
		}
		s := asStopOf(t, dir, "x")
		if !strings.Contains(s.Reason, "can't make") {
			t.Errorf("reason = %q", s.Reason)
		}
		if !exists(filepath.Join(dir, "x")) {
			t.Error("the entry moved though staging couldn't be made")
		}
	})
	t.Run("the move into staging fails", func(t *testing.T) {
		dir := newInstance(t)
		mkfile(t, filepath.Join(dir, "tools", "app", "f"), "f")
		if err := os.Chmod(filepath.Join(dir, "tools"), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "tools"), 0o755) })
		if os.Geteuid() == 0 {
			t.Skip("root writes through a read-only directory")
		}
		s := asStopOf(t, dir, "tools/app")
		if !strings.Contains(s.Reason, "can't move into staging") {
			t.Errorf("reason = %q", s.Reason)
		}
		if !exists(filepath.Join(dir, "tools", "app", "f")) {
			t.Error("a failed move lost the entry")
		}
	})
}

func asStopOf(t *testing.T, dir, rel string) *Stop {
	t.Helper()
	_, err := StageEntry(dir, rel)
	return asStop(t, err)
}

func TestRemoveStaged_DeletesOnlyTheNamedStagedEntry(t *testing.T) {
	dir := newInstance(t)
	mkfile(t, filepath.Join(dir, "a", "deep", "f"), "f")
	mkfile(t, filepath.Join(dir, "b", "g"), "g")
	sa, err := StageEntry(dir, "a")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := StageEntry(dir, "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveStaged(dir, sa); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, StagingRel, sa)) {
		t.Error("the named entry is still staged")
	}
	if !exists(filepath.Join(dir, StagingRel, sb, "g")) {
		t.Error("RemoveStaged took another staged entry")
	}
	if err := RemoveStaged(dir, sa); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a second RemoveStaged = %v, want not-exist", err)
	}
}

func TestRemoveStagingDir_DeletesEverythingAndAMissingOneIsNotAnError(t *testing.T) {
	dir := newInstance(t)
	if err := RemoveStagingDir(dir); err != nil {
		t.Errorf("no staging directory: %v", err)
	}
	if HasStaging(dir) {
		t.Error("HasStaging is true with no staging directory")
	}
	mkfile(t, filepath.Join(dir, "a", "f"), "f")
	mkfile(t, filepath.Join(dir, "b", "sub", "g"), "g")
	for _, rel := range []string{"a", "b"} {
		if _, err := StageEntry(dir, rel); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveStagingDir(dir); err != nil {
		t.Fatal(err)
	}
	if HasStaging(dir) {
		t.Error("staging is still there")
	}
	if !exists(filepath.Join(dir, NiwaDir, "instance.json")) {
		t.Error("RemoveStagingDir took the marker with it")
	}
}

func TestHasStaging_ReadsAnyEntryTypeWithoutFollowingALink(t *testing.T) {
	dir := newInstance(t)
	if err := os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, StagingRel)); err != nil {
		t.Fatal(err)
	}
	if !HasStaging(dir) {
		t.Error("a dangling link at the staging name isn't reported")
	}
}

func TestRemoveEntry_FileLinkAndDirectory(t *testing.T) {
	dir := newInstance(t)
	outside := t.TempDir()
	mkfile(t, filepath.Join(outside, "precious"), "keep me")
	mkfile(t, filepath.Join(dir, "plain"), "x")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	mkfile(t, filepath.Join(dir, "tree", "a", "b", "f"), "f")
	if err := os.Symlink(outside, filepath.Join(dir, "tree", "a", "inner-link")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"plain", "link", "tree"} {
		if err := RemoveEntry(dir, rel); err != nil {
			t.Fatalf("RemoveEntry(%q) = %v", rel, err)
		}
		if exists(filepath.Join(dir, rel)) {
			t.Errorf("%s is still there", rel)
		}
	}
	if !exists(filepath.Join(outside, "precious")) {
		t.Error("a link's target was deleted through the link")
	}
}

func TestRemoveEntry_ErrorPaths(t *testing.T) {
	t.Run("an entry that isn't there is not-exist", func(t *testing.T) {
		dir := newInstance(t)
		if err := RemoveEntry(dir, "ghost"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("= %v, want not-exist", err)
		}
	})
	t.Run("a missing parent is not-exist", func(t *testing.T) {
		dir := newInstance(t)
		if err := RemoveEntry(dir, "no/such/entry"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("= %v, want not-exist", err)
		}
	})
	t.Run("a parent that is a link stops the walk and isn't not-exist", func(t *testing.T) {
		dir := newInstance(t)
		elsewhere := t.TempDir()
		mkfile(t, filepath.Join(elsewhere, "f"), "f")
		if err := os.Symlink(elsewhere, filepath.Join(dir, "tools")); err != nil {
			t.Fatal(err)
		}
		err := RemoveEntry(dir, "tools/f")
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("= %v, want a stop that isn't not-exist", err)
		}
		if !exists(filepath.Join(elsewhere, "f")) {
			t.Error("deleted through a linked parent")
		}
	})
	t.Run("a path that isn't below the instance", func(t *testing.T) {
		dir := newInstance(t)
		for _, rel := range []string{"", ".", "/etc", "..", "../x", "a/../b"} {
			if err := RemoveEntry(dir, rel); err == nil {
				t.Errorf("RemoveEntry(%q) succeeded", rel)
			}
		}
	})
	t.Run("the instance directory is missing", func(t *testing.T) {
		if err := RemoveEntry(filepath.Join(t.TempDir(), "nope"), "x"); err == nil {
			t.Error("succeeded without an instance")
		}
	})
	t.Run("a read-only directory stops the walk, leaves the rest, and a retry finishes", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes through a read-only directory")
		}
		dir := newInstance(t)
		mkfile(t, filepath.Join(dir, "tree", "ok", "f"), "f")
		mkfile(t, filepath.Join(dir, "tree", "zz-locked", "g"), "g")
		locked := filepath.Join(dir, "tree", "zz-locked")
		if err := os.Chmod(locked, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		s := asStop(t, RemoveEntry(dir, "tree"))
		if !strings.Contains(s.Reason, "can't remove") || !strings.Contains(s.Path, "zz-locked") {
			t.Errorf("stop = %+v", s)
		}
		if !exists(filepath.Join(locked, "g")) {
			t.Error("the locked directory's file is gone")
		}
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := RemoveEntry(dir, "tree"); err != nil {
			t.Fatalf("the retry = %v", err)
		}
		if exists(filepath.Join(dir, "tree")) {
			t.Error("the retry left the tree")
		}
	})
}

func TestStop_ErrorIsItsReason(t *testing.T) {
	s := &Stop{Path: "a/b", Reason: "can't remove: a/b"}
	if s.Error() != "can't remove: a/b" {
		t.Errorf("Error() = %q", s.Error())
	}
}
