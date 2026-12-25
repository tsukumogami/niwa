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
	acquireSnapshotLock = func(configDir string) (func(), error) {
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

	saveWorkspaceRootDisclosures(root, nil, []string{"a-notice"})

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
		saveWorkspaceRootDisclosures(root, nil, []string{"a-notice"})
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
