package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func putWatchSettings(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Every removal of an instance takes the settings file its watched session was
// launched with, and no other instance's.
func TestDestroyInstanceRemovesTheWatchSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	inst := destroySetupInstance(t, root, "doomed")
	file, other := hostdir.WatchSettingsPath(home, root, "doomed"), hostdir.WatchSettingsPath(home, root, "other")
	putWatchSettings(t, file)
	putWatchSettings(t, other)
	if err := DestroyInstance(root, inst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Errorf("the settings file survived: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Errorf("another instance's settings file went too: %v", err)
	}
}

// A settings file that can't be removed is told with its path, and the
// instance goes all the same.
func TestDestroyInstanceTellsOfWatchSettingsThatStay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	inst := destroySetupInstance(t, root, "doomed")
	stuck := hostdir.WatchSettingsPath(home, root, "doomed")
	putWatchSettings(t, filepath.Join(stuck, "in the way"))

	var said bytes.Buffer
	if err := DestroyInstance(root, inst, WithDestroyReporter(NewWarningReporter(&said))); err != nil {
		t.Fatalf("the destroy stopped: %v", err)
	}
	if _, err := os.Lstat(inst); !os.IsNotExist(err) {
		t.Errorf("the instance survived: %v", err)
	}
	for _, want := range []string{stuck, "by hand"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("the warning lacks %q: %s", want, said.String())
		}
	}
}

// Destroying the workspace takes every settings file left in it.
func TestDestroyWorkspaceRemovesTheWatchSettings(t *testing.T) {
	f := newStoreFixture(t)
	putWatchSettings(t, hostdir.WatchSettingsPath(f.home, f.root, "left-over"))
	if out := f.destroy(t); out != "" {
		t.Errorf("printed %q, want nothing", out)
	}
	if _, err := os.Lstat(f.keyDir); !os.IsNotExist(err) {
		t.Errorf("%s survived: %v", f.keyDir, err)
	}
}

// A removal that stops at a mount part way has taken the settings files of the
// instances that are gone, and left the others'.
func TestDestroyWorkspaceStoppedPartWayRemovesTheWatchSettings(t *testing.T) {
	home, root := t.TempDir(), mountTestWorkspace(t)
	a, b := destroySetupInstance(t, root, "alpha"), destroySetupInstance(t, root, "beta")
	gone, kept := hostdir.WatchSettingsPath(home, root, "alpha"), hostdir.WatchSettingsPath(home, root, "beta")
	putWatchSettings(t, gone)
	putWatchSettings(t, kept)
	useMounts(t, func() ([]string, error) {
		if _, err := os.Lstat(a); os.IsNotExist(err) {
			return []string{"/", b}, nil
		}
		return []string{"/"}, nil
	})
	assertStoppedAtMount(t, DestroyWorkspace(root, DestroyWorkspaceOpts{Home: home}), b)
	assertStillThere(t, b, kept)
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Errorf("the settings file of the instance that is gone survived: %v", err)
	}
}

// One that can't be removed is told with its path even when a mount then stops
// the removal, before the whole directory's turn.
func TestDestroyWorkspaceStoppedPartWayTellsOfWatchSettingsThatStay(t *testing.T) {
	home, root := t.TempDir(), mountTestWorkspace(t)
	a, b := destroySetupInstance(t, root, "alpha"), destroySetupInstance(t, root, "beta")
	stuck := hostdir.WatchSettingsPath(home, root, "alpha")
	putWatchSettings(t, filepath.Join(stuck, "in the way"))
	useMounts(t, func() ([]string, error) {
		if _, err := os.Lstat(a); os.IsNotExist(err) {
			return []string{"/", b}, nil
		}
		return []string{"/"}, nil
	})
	var said bytes.Buffer
	assertStoppedAtMount(t, DestroyWorkspace(root, DestroyWorkspaceOpts{Home: home, Reporter: NewWarningReporter(&said)}), b)
	for _, want := range []string{stuck, "by hand"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("the warning lacks %q: %s", want, said.String())
		}
	}
}

// One that can't be removed is told with its path; the workspace still goes.
func TestDestroyWorkspaceTellsOfWatchSettingsThatStay(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes from a read-only directory")
	}
	f := newStoreFixture(t)
	file := hostdir.WatchSettingsPath(f.home, f.root, "left-over")
	putWatchSettings(t, file)
	if err := os.Chmod(filepath.Dir(file), 0o500); err != nil {
		t.Fatal(err)
	}
	out := f.destroy(t)
	for _, want := range []string{file, "by hand"} {
		if !strings.Contains(out, want) {
			t.Errorf("the warning lacks %q: %s", want, out)
		}
	}
}
