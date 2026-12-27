//go:build unix

package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// rootWithState makes a workspace root whose state names an overlay, and
// returns it with the state file's path.
func rootWithState(t *testing.T) (root, stateFile string) {
	t.Helper()
	root = t.TempDir()
	if err := SaveState(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/overlay"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, StateDir)
	if err := os.WriteFile(filepath.Join(dir, WorkspaceConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(dir, StateFile)
}

// shortLockWait makes the saves' wait for the lock run out after limit.
func shortLockWait(t *testing.T, limit time.Duration) {
	t.Helper()
	orig := acquireSnapshotLock
	acquireSnapshotLock = func(configDir string, _ time.Duration) (func(), error) {
		return config.AcquireSnapshotLockWithin(configDir, limit)
	}
	t.Cleanup(func() { acquireSnapshotLock = orig })
}

// While another process holds the lock, a save gives up when its limit is
// over, says which lock it waited for, and leaves the state file as it was.
func TestRootSaves_StopAtTheLimitAndLeaveTheStateFile(t *testing.T) {
	t.Setenv("NIWA_TEST_FAULT", "")
	root, stateFile := rootWithState(t)
	before, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	holdWorkspaceSnapshotLock(t, root)
	shortLockWait(t, 100*time.Millisecond)

	err = SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/other"})
	if err == nil {
		t.Fatal("the save succeeded while the lock was held")
	}
	lock := config.SnapshotLockPath(filepath.Join(root, StateDir))
	for _, want := range []string{"timed out after 100ms", lock, "another niwa command is refreshing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't say %q", err, want)
		}
	}

	saveWorkspaceRootDisclosures(root, []string{"a-notice"})

	after, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the state file changed:\n%s\nwas:\n%s", after, before)
	}
	entries, err := os.ReadDir(filepath.Join(root, StateDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("the saves left something in the folder: %v", entries)
	}
}

// A notice saved while a refresh has the folder moved aside waits until it is
// back, and makes no folder in the meantime.
func TestRootNoticeSave_WaitsWhileTheFolderIsMovedAside(t *testing.T) {
	root, _ := rootWithState(t)
	dir := filepath.Join(root, StateDir)
	release := holdWorkspaceSnapshotLock(t, root)
	if err := os.Rename(dir, dir+config.PrevSuffix); err != nil {
		t.Fatal(err)
	}
	p := parkAtLockWait(t)
	done := make(chan error, 1)
	go func() {
		saveWorkspaceRootDisclosures(root, []string{"a-notice"})
		done <- nil
	}()
	awaitParked(t, p, done)
	if pathExists(dir) {
		t.Fatal("the save made the folder")
	}
	if err := os.Rename(dir+config.PrevSuffix, dir); err != nil {
		t.Fatal(err)
	}
	if err := letGo(t, release, p, done); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.OverlayURL != "org/overlay" || !sliceContains(st.DisclosedNotices, "a-notice") {
		t.Errorf("state = %+v, want the overlay kept and the notice added", st)
	}
}

// A save that only records notices asks for a short wait, and any other save
// for the full one.
func TestRootSaves_WaitForDifferentTimes(t *testing.T) {
	root, _ := rootWithState(t)
	var limits []time.Duration
	orig := acquireSnapshotLock
	acquireSnapshotLock = func(_ string, limit time.Duration) (func(), error) {
		limits = append(limits, limit)
		return func() {}, nil
	}
	t.Cleanup(func() { acquireSnapshotLock = orig })

	saveWorkspaceRootDisclosures(root, []string{"a-notice"})
	if err := SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if len(limits) != 2 || limits[0] != time.Second || limits[1] != 30*time.Second {
		t.Errorf("limits = %v, want 1s for the notice and 30s for the save", limits)
	}
}

// With the lock held, a notice save returns after its own short wait and
// leaves the state file as it was.
func TestRootNoticeSave_GivesUpQuickly(t *testing.T) {
	t.Setenv("NIWA_TEST_FAULT", "")
	root, stateFile := rootWithState(t)
	before, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	holdWorkspaceSnapshotLock(t, root)

	start := time.Now()
	saveWorkspaceRootDisclosures(root, []string{"a-notice"})
	if took := time.Since(start); took >= config.SnapshotLockTimeout/2 {
		t.Errorf("the notice save took %s", took)
	}
	after, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the state file changed:\n%s\nwas:\n%s", after, before)
	}
}

// The first refresh of a root starts right after a save looked at the root,
// when there is no lock file yet. The two still take turns.
func TestRootSaves_TakeTurnsWithTheFirstRefresh(t *testing.T) {
	saves := map[string]func(root string) error{
		"notice": func(root string) error {
			saveWorkspaceRootDisclosures(root, []string{"a-notice"})
			return nil
		},
		"state": func(root string) error {
			return SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/overlay", DisclosedNotices: []string{"a-notice"}})
		},
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			root, _ := rootWithState(t)
			dir := filepath.Join(root, StateDir)
			p := parkAtLockWait(t)

			// The seam runs once the save has decided to take the lock, and the
			// refresh begins there: it makes the lock file and moves the folder.
			began := make(chan func(), 1)
			orig := acquireSnapshotLock
			acquireSnapshotLock = func(configDir string, limit time.Duration) (func(), error) {
				if pathExists(config.SnapshotLockPath(configDir)) {
					t.Error("the lock file was there before the refresh")
				}
				release, err := config.AcquireSnapshotLock(configDir)
				if err != nil {
					return nil, err
				}
				if err := os.Rename(dir, dir+config.PrevSuffix); err != nil {
					release()
					return nil, err
				}
				began <- release
				return config.AcquireSnapshotLockWithin(configDir, limit)
			}
			t.Cleanup(func() { acquireSnapshotLock = orig })

			done := make(chan error, 1)
			go func() { done <- save(root) }()
			awaitParked(t, p, done)
			if pathExists(dir) {
				t.Fatal("the save made the folder")
			}
			if err := os.Rename(dir+config.PrevSuffix, dir); err != nil {
				t.Fatal(err)
			}
			if err := letGo(t, <-began, p, done); err != nil {
				t.Fatal(err)
			}
			st, err := LoadState(root)
			if err != nil {
				t.Fatal(err)
			}
			if st.OverlayURL != "org/overlay" || !sliceContains(st.DisclosedNotices, "a-notice") {
				t.Errorf("state = %+v, want the overlay kept and the notice added", st)
			}
		})
	}
}

// Where the lock file isn't there and can't be made, both saves write without
// it. A lock file that is there but refused stops them.
func TestRootSaves_WhenTheLockFileCannotBeUsed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	root, _ := rootWithState(t)
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if err := SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/other"}); err != nil {
		t.Fatalf("the save in a root that can't be written to: %v", err)
	}
	saveWorkspaceRootDisclosures(root, []string{"a-notice"})
	st, err := LoadState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.OverlayURL != "org/other" || !sliceContains(st.DisclosedNotices, "a-notice") {
		t.Errorf("state = %+v, want both saves in it", st)
	}

	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), config.SnapshotLockPath(filepath.Join(root, StateDir))); err != nil {
		t.Fatal(err)
	}
	if err := SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion}); err == nil {
		t.Error("the save went on past a lock file that is a symlink")
	}
}
