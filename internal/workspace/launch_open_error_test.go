package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A record the open itself is refused for (mode 0000 here; another user's
// 0600 file fails the same way) carries ErrLaunchRecordUnchecked, so a caller
// names it rather than passing it over as unreadable.
func TestLaunchRecordThatCannotBeOpenedIsUnchecked(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a mode 0000 file")
	}
	root := t.TempDir()
	rec := LaunchRecord{DispatchID: testLaunchDispatchID, SessionID: "s", Agent: "claude", InstanceName: "i"}
	if err := WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	name := testLaunchDispatchID + ".json"
	path := filepath.Join(LaunchDir(root), name)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o600) })

	e := listedEntry(t, root, name)
	if !errors.Is(e.Err, ErrLaunchRecordUnchecked) {
		t.Errorf("a record that can't be opened listed with %v, want ErrLaunchRecordUnchecked", e.Err)
	}
	if _, err := ReadLaunchRecordChecked(root, testLaunchDispatchID); !errors.Is(err, ErrLaunchRecordUnchecked) {
		t.Errorf("ReadLaunchRecordChecked: %v, want ErrLaunchRecordUnchecked", err)
	}
}

// A record that isn't there is not a record that failed its checks: a
// listing that raced a removal, or a read by a dispatch id with no record,
// says not-exist.
func TestMissingLaunchRecordIsNotUnchecked(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := ReadLaunchRecordChecked(root, testLaunchDispatchID)
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrLaunchRecordUnchecked) {
		t.Errorf("a missing record: %v, want not-exist without ErrLaunchRecordUnchecked", err)
	}
}
