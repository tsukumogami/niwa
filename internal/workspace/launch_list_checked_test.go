package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// listedEntry returns the entry ListLaunchRecords gives for name, failing the
// test when the file isn't listed. A listing that blocks (a FIFO opened for
// reading waits for a writer) fails the test instead of hanging it.
func listedEntry(t *testing.T, root, name string) LaunchRecordEntry {
	t.Helper()
	type result struct {
		entries []LaunchRecordEntry
		err     error
	}
	done := make(chan result, 1)
	go func() {
		entries, err := ListLaunchRecords(root)
		done <- result{entries, err}
	}()
	var res result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		// Open the write side so the blocked reader returns, then fail.
		if w, err := os.OpenFile(filepath.Join(LaunchDir(root), name), os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
		t.Fatalf("ListLaunchRecords blocked on %s", name)
	}
	if res.err != nil {
		t.Fatalf("ListLaunchRecords: %v", res.err)
	}
	for _, e := range res.entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("%s isn't listed: %+v", name, res.entries)
	return LaunchRecordEntry{}
}

// ListLaunchRecords reads each record the way niwa authority check and resume
// do: no symlink followed, a regular file, owned by the current user, mode
// 0600. A file that fails lists with an error and no record, the way a file
// that doesn't parse already does.
func TestListLaunchRecordsChecksEachFile(t *testing.T) {
	rec := LaunchRecord{DispatchID: testLaunchDispatchID, SessionID: "s", Agent: "claude", InstanceName: "i", PermissionMode: "bypassPermissions"}
	name := testLaunchDispatchID + ".json"

	t.Run("a checked record lists", func(t *testing.T) {
		root := t.TempDir()
		if err := WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		e := listedEntry(t, root, name)
		if e.Err != nil || e.Record.SessionID != "s" {
			t.Fatalf("entry = %+v", e)
		}
	})

	t.Run("mode 0644", func(t *testing.T) {
		root := t.TempDir()
		if err := WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(LaunchDir(root), name), 0o644); err != nil {
			t.Fatal(err)
		}
		e := listedEntry(t, root, name)
		if e.Err == nil || !strings.Contains(e.Err.Error(), "mode") {
			t.Errorf("a 0644 record listed as %+v", e)
		}
		if e.Record.PermissionMode != "" {
			t.Errorf("a 0644 record's contents were read: %+v", e.Record)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		if err := WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(LaunchDir(root), name)
		moved := filepath.Join(t.TempDir(), "rec.json")
		if err := os.Rename(path, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, path); err != nil {
			t.Fatal(err)
		}
		e := listedEntry(t, root, name)
		if e.Err == nil {
			t.Errorf("a symlinked record listed as readable: %+v", e)
		}
		if e.Record.PermissionMode != "" {
			t.Errorf("a symlinked record's target was read: %+v", e.Record)
		}
	})

	t.Run("not a regular file", func(t *testing.T) {
		root := t.TempDir()
		if err := WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(LaunchDir(root), name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		e := listedEntry(t, root, name)
		if e.Err == nil || !strings.Contains(e.Err.Error(), "regular file") {
			t.Errorf("a FIFO listed as %+v", e)
		}
	})

	// A file another user owns can't be made without root, so the record
	// stays this user's and the check is told another user is running.
	// That makes the store another user's too, and ListLaunchRecords
	// refuses it before any file (TestLaunchStoreIsCheckedBeforeAnyRead),
	// so this reads the files of a store whose check has passed, as
	// ListLaunchRecords does next.
	// Not parallel: currentUID is package state.
	t.Run("another owner", func(t *testing.T) {
		root := t.TempDir()
		if err := WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		other := os.Getuid() + 1
		currentUID = func() int { return other }
		t.Cleanup(func() { currentUID = os.Getuid })
		entries, err := listCheckedStore(t.Context(), root)
		if err != nil || len(entries) != 1 || entries[0].Name != name {
			t.Fatalf("listed %+v, %v", entries, err)
		}
		e := entries[0]
		if e.Err == nil || !strings.Contains(e.Err.Error(), "not owned by the current user") {
			t.Errorf("a record another user owns listed as %+v", e)
		}
		if !errors.Is(e.Err, ErrLaunchRecordUnchecked) {
			t.Errorf("error = %v, want ErrLaunchRecordUnchecked", e.Err)
		}
		if e.Record.PermissionMode != "" {
			t.Errorf("a record another user owns was read: %+v", e.Record)
		}
	})
}

// ReadLaunchRecord, the read by dispatch id, makes the same checks.
func TestReadLaunchRecordChecksTheFile(t *testing.T) {
	root := t.TempDir()
	rec := LaunchRecord{DispatchID: testLaunchDispatchID, SessionID: "s", Agent: "claude", InstanceName: "i"}
	if err := WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(LaunchDir(root), testLaunchDispatchID+".json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLaunchRecord(root, testLaunchDispatchID); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Errorf("ReadLaunchRecord read a 0644 record: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "rec.json")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLaunchRecord(root, testLaunchDispatchID); err == nil {
		t.Error("ReadLaunchRecord followed a symlink")
	}
}
