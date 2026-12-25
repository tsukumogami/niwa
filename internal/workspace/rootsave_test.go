package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// A save in place needs the state folder to be there, and makes nothing when
// it isn't.
func TestSaveStateInPlace_WithoutTheFolderFailsAndMakesNothing(t *testing.T) {
	root := t.TempDir()
	if err := SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion}); err == nil {
		t.Fatal("the save succeeded with no state folder")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the failed save left %v", entries)
	}
}

// Where no refresh has left a lock file the save writes as SaveState does and
// makes no lock file of its own.
func TestSaveStateInPlace_WithNoLockFileMakesNone(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveStateInPlace(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/overlay"}); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.OverlayURL != "org/overlay" {
		t.Errorf("overlay URL = %q", st.OverlayURL)
	}
	if pathExists(config.SnapshotLockPath(filepath.Join(root, StateDir))) {
		t.Error("the save made a lock file")
	}
}
