package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The listing and the checked read check the launch store itself before
// reading anything from it: a store that is a symlink, has a loose mode or
// belongs to another user gives an error and no record. A missing store
// still lists as empty and reads as a missing record.
func TestLaunchStoreIsCheckedBeforeAnyRead(t *testing.T) {
	rec := LaunchRecord{
		DispatchID: "0b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d", SessionID: "abcdef12-3456-7890-abcd-ef1234567890",
		Agent: "claude", InstanceName: "test-ws+fix-0123abcd",
	}
	cases := []struct {
		name  string
		spoil func(t *testing.T, root string)
	}{
		{"a symlink", func(t *testing.T, root string) {
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Rename(LaunchDir(root), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, LaunchDir(root)); err != nil {
				t.Fatal(err)
			}
		}},
		{"a loose mode", func(t *testing.T, root string) {
			if err := os.Chmod(LaunchDir(root), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		// Not parallel: currentUID is package state.
		{"another owner", func(t *testing.T, root string) {
			other := os.Getuid() + 1
			currentUID = func() int { return other }
			t.Cleanup(func() { currentUID = os.Getuid })
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteLaunchRecord(root, rec); err != nil {
				t.Fatal(err)
			}
			c.spoil(t, root)
			entries, err := ListLaunchRecords(root)
			if err == nil {
				t.Errorf("listed %d entries from the store", len(entries))
			}
			got, err := ReadLaunchRecordChecked(root, rec.DispatchID)
			if err == nil {
				t.Errorf("read %+v from the store", got)
			} else if !errors.Is(err, ErrLaunchRecordUnchecked) {
				t.Errorf("read error = %v, want ErrLaunchRecordUnchecked", err)
			}
			if _, err := ReadLaunchRecordStrict(root, rec.DispatchID); err == nil {
				t.Error("the strict read read the record")
			}
		})
	}

	t.Run("missing", func(t *testing.T) {
		root := t.TempDir()
		if entries, err := ListLaunchRecords(root); err != nil || len(entries) != 0 {
			t.Errorf("a missing store listed %+v, %v", entries, err)
		}
		if _, err := ReadLaunchRecordChecked(root, rec.DispatchID); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a missing store read as %v, want not-exist", err)
		}
	})
}
