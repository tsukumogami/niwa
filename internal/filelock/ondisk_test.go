package filelock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every spelling of one directory has one canonical path, and a path below it
// that isn't there yet is rejoined to it.
func TestCanonicalPath_OneForEverySpelling(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "Work", "inst")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "Work"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	want := CanonicalPath(dir)
	if !strings.HasSuffix(want, "/Work/inst") {
		t.Fatalf("CanonicalPath(%s) = %s", dir, want)
	}
	spellings := []string{dir + "/", dir + "/../inst", filepath.Join(base, "link", "inst")}
	other := filepath.Join(base, "WORK", "INST")
	if _, err := os.Stat(other); err == nil {
		spellings = append(spellings, other, filepath.Join(base, "LINK", "inst"))
	} else if got := CanonicalPath(other); got == want {
		t.Errorf("CanonicalPath(%s) = %s on a file system that tells cases apart", other, got)
	}
	for _, s := range spellings {
		if got := CanonicalPath(s); got != want {
			t.Errorf("CanonicalPath(%s) = %s, want %s", s, got, want)
		}
		if got, err := ResolvePath(s); err != nil || got != want {
			t.Errorf("ResolvePath(%s) = %s, %v, want %s", s, got, err, want)
		}
		if got := CanonicalPath(filepath.Join(s, "Gone", "x")); got != want+"/Gone/x" {
			t.Errorf("CanonicalPath(%s/Gone/x) = %s, want it under %s", s, got, want)
		}
	}
}

// ResolvePath never hands back a path it couldn't read.
func TestResolvePath_RefusesWhatItCannotRead(t *testing.T) {
	base := t.TempDir()
	if got, err := ResolvePath(filepath.Join(base, "gone")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing path: %q, %v, want a not-exist error", got, err)
	}
	loop := filepath.Join(base, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	got, err := ResolvePath(filepath.Join(loop, "inst"))
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a path through a link to itself: %q, %v, want an error that isn't not-exist", got, err)
	}
}
