package hostdir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func TestObserverPaths(t *testing.T) {
	home := "/h"
	for got, want := range map[string]string{
		hostdir.ObserverDir(home):        "/h/.niwa/observer",
		hostdir.ObserverWatchedDir(home): "/h/.niwa/observer/watched",
		hostdir.ObserverRecordDir(home):  "/h/.niwa/observer/record",
		hostdir.ObserverLockPath(home):   "/h/.niwa/locks/o-observer.lock",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestEnsureObserverTree(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{hostdir.ObserverDir(home), hostdir.ObserverWatchedDir(home), hostdir.ObserverRecordDir(home)} {
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v, want a 0700 directory", dir, info.Mode())
		}
		if err := hostdir.CheckPrivateDir(dir); err != nil {
			t.Errorf("CheckPrivateDir(%s) = %v", dir, err)
		}
	}
	// A second call over the same tree is fine.
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureObserverTreeRefusesAFileOrALink(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hostdir.ObserverDir(home), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := hostdir.EnsureObserverTree(home); err == nil {
			t.Fatal("a regular file at the observer directory was accepted")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), hostdir.ObserverDir(home)); err != nil {
			t.Fatal(err)
		}
		if err := hostdir.EnsureObserverTree(home); err == nil {
			t.Fatal("a symlink at the observer directory was accepted")
		}
	})
	t.Run("no home", func(t *testing.T) {
		if err := hostdir.EnsureObserverTree(""); err == nil {
			t.Fatal("an empty home was accepted")
		}
	})
}

func TestCheckPrivateDirRefusesAWiderMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := hostdir.CheckPrivateDir(dir); err == nil {
		t.Fatal("a 0750 directory passed the private check")
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o750 {
		t.Fatalf("the check changed the mode to %v", info.Mode().Perm())
	}
}
