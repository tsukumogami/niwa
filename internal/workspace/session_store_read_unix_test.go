//go:build unix

package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

const (
	storedID = "aaaaaaaa-1111-4111-8111-111111111111"
	otherID  = "bbbbbbbb-2222-4222-8222-222222222222"
)

// recordedStoreAside is a workspace with one recorded session, whose .niwa a
// refresh left at .niwa.prev between its two renames.
func recordedStoreAside(t *testing.T) string {
	t.Helper()
	root := recordedStore(t)
	staging := filepath.Join(root, StateDir+".next")
	if err := os.Mkdir(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	release, err := LockSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	crashBetweenRenames(t, filepath.Join(root, StateDir), staging)
	release()
	return root
}

// recordedStore is a workspace with its config, a file "marker" and one
// recorded session.
func recordedStore(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	configuredWorkspace(t, root)
	snapshotWriteFile(t, filepath.Join(root, StateDir, "marker"), "old")
	if err := WriteSessionMapping(root, SessionMapping{SessionID: storedID, InstanceName: "one", InstancePath: filepath.Join(root, "one"), Ephemeral: true}); err != nil {
		t.Fatal(err)
	}
	return root
}

func sessionIDs(ms []SessionMapping) []string {
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.SessionID)
	}
	return ids
}

// TestSessionStore_NoSessionsFolder: a workspace that never recorded a
// session has none, for every reader.
func TestSessionStore_NoSessionsFolder(t *testing.T) {
	root := t.TempDir()
	configuredWorkspace(t, root)
	for name, list := range map[string]func(string) ([]SessionMapping, error){
		"ListSessionMappings": ListSessionMappings, "ListSessionMappingsOrNone": ListSessionMappingsOrNone, "ListSessionMappingsLocked": ListSessionMappingsLocked,
	} {
		if ms, err := list(root); err != nil || len(ms) != 0 {
			t.Errorf("%s = %v, %v; want no records", name, ms, err)
		}
	}
	if _, err := ReadSessionMapping(root, storedID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadSessionMapping: %v, want fs.ErrNotExist", err)
	}
}

// TestSessionStore_NoConfigFolder: without a .niwa the plain readers give an
// error and the OrNone ones no records.
func TestSessionStore_NoConfigFolder(t *testing.T) {
	root := t.TempDir()
	for name, list := range map[string]func(string) ([]SessionMapping, error){
		"ListSessionMappings": ListSessionMappings, "ListSessionMappingsLocked": ListSessionMappingsLocked,
	} {
		if _, err := list(root); !errors.Is(err, config.ErrConfigDirMissing) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: err = %v, want ErrConfigDirMissing", name, err)
		}
	}
	if _, err := ReadSessionMapping(root, storedID); !errors.Is(err, config.ErrConfigDirMissing) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadSessionMapping: %v, want ErrConfigDirMissing", err)
	}
	if ms, err := ListSessionMappingsOrNone(root); err != nil || len(ms) != 0 {
		t.Errorf("ListSessionMappingsOrNone = %v, %v", ms, err)
	}
	for name, read := range map[string]func(string, string) (SessionMapping, error){
		"ReadSessionMappingOrNone": ReadSessionMappingOrNone, "ReadSessionMappingLockedOrNone": ReadSessionMappingLockedOrNone,
	} {
		if _, err := read(root, storedID); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want fs.ErrNotExist", name, err)
		}
	}
}

// TestSessionStore_FolderAside: with .niwa at .niwa.prev every reader gives an
// error, the OrNone ones included.
func TestSessionStore_FolderAside(t *testing.T) {
	root := recordedStoreAside(t)
	for name, list := range map[string]func(string) ([]SessionMapping, error){
		"ListSessionMappings": ListSessionMappings, "ListSessionMappingsOrNone": ListSessionMappingsOrNone, "ListSessionMappingsLocked": ListSessionMappingsLocked,
	} {
		if ms, err := list(root); !errors.Is(err, config.ErrConfigDirBusy) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s = %v, %v; want ErrConfigDirBusy", name, ms, err)
		}
	}
	for name, read := range map[string]func(string, string) (SessionMapping, error){
		"ReadSessionMapping": ReadSessionMapping, "ReadSessionMappingOrNone": ReadSessionMappingOrNone, "ReadSessionMappingLockedOrNone": ReadSessionMappingLockedOrNone,
	} {
		if _, err := read(root, storedID); !errors.Is(err, config.ErrConfigDirBusy) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want ErrConfigDirBusy", name, err)
		}
	}
}

// TestSessionStore_LockedReadersUnderTheLock: the Locked readers read while
// the caller holds the store's lock.
func TestSessionStore_LockedReadersUnderTheLock(t *testing.T) {
	root := recordedStore(t)
	release, err := LockSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if ms, err := ListSessionMappingsLocked(root); err != nil || len(ms) != 1 {
		t.Errorf("ListSessionMappingsLocked = %v, %v", sessionIDs(ms), err)
	}
	if m, err := ReadSessionMappingLockedOrNone(root, storedID); err != nil || m.SessionID != storedID {
		t.Errorf("ReadSessionMappingLockedOrNone = %q, %v", m.SessionID, err)
	}
}

// TestWriteSessionMapping_FolderAside: a record written while .niwa is at
// .niwa.prev lands in the restored folder, beside what it held.
func TestWriteSessionMapping_FolderAside(t *testing.T) {
	root := recordedStoreAside(t)
	if err := WriteSessionMapping(root, SessionMapping{SessionID: otherID, InstanceName: "two", InstancePath: filepath.Join(root, "two")}); err != nil {
		t.Fatal(err)
	}
	snapshotReadFile(t, filepath.Join(root, StateDir, "marker"), "old")
	snapshotMustNotExist(t, filepath.Join(root, StateDir+config.PrevSuffix))
	ms, err := ListSessionMappings(root)
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(ms); len(ids) != 2 || ids[0] != storedID || ids[1] != otherID {
		t.Errorf("records = %v, want both", ids)
	}
}

// TestDeleteSessionMapping_FolderAside: a record deleted while .niwa is at
// .niwa.prev is gone from the restored folder.
func TestDeleteSessionMapping_FolderAside(t *testing.T) {
	root := recordedStoreAside(t)
	if err := DeleteSessionMapping(root, storedID); err != nil {
		t.Fatal(err)
	}
	snapshotReadFile(t, filepath.Join(root, StateDir, "marker"), "old")
	snapshotMustNotExist(t, filepath.Join(root, StateDir+config.PrevSuffix))
	if ms, err := ListSessionMappings(root); err != nil || len(ms) != 0 {
		t.Errorf("records = %v, %v; want none", sessionIDs(ms), err)
	}
}

// configuredWorkspace gives root a .niwa with a workspace config.
func configuredWorkspace(t *testing.T, root string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	snapshotWriteFile(t, filepath.Join(root, StateDir, config.ConfigFile), "[workspace]\nname = \"ws\"\n")
}
