package filelock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every spelling of one directory has one on-disk path, and a path below it
// that isn't there yet is rejoined to it.
func TestOnDiskPath(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "Work", "inst")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "Work"), link); err != nil {
		t.Fatal(err)
	}
	want := OnDiskPath(dir)
	if !strings.HasSuffix(want, "/Work/inst") {
		t.Fatalf("OnDiskPath(%s) = %s", dir, want)
	}
	spellings := []string{dir + "/", filepath.Join(link, "inst")}
	other := filepath.Join(base, "WORK", "INST")
	if _, err := os.Stat(other); err == nil {
		spellings = append(spellings, other, filepath.Join(base, "LINK", "inst"))
	} else if got := OnDiskPath(other); got == want {
		t.Errorf("OnDiskPath(%s) = %s on a file system that tells cases apart", other, got)
	}
	for _, s := range spellings {
		if got := OnDiskPath(s); got != want {
			t.Errorf("OnDiskPath(%s) = %s, want %s", s, got, want)
		}
		if got := OnDiskPath(filepath.Join(s, "Gone", "x")); got != want+"/Gone/x" {
			t.Errorf("OnDiskPath(%s/Gone/x) = %s, want it under %s", s, got, want)
		}
	}
}
