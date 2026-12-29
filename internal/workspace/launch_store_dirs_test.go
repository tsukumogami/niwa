package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	storeTestSession  = "abcdef12-3456-7890-abcd-ef1234567890"
	storeTestSession2 = "abcdef12-3456-7890-abcd-ef1234567891"
	storeTestHolder   = "store test"
)

var storeTestRecord = LaunchRecord{
	DispatchID: "0b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d", SessionID: storeTestSession,
	Agent: "claude", InstanceName: "test-ws+fix-0123abcd",
}

// seedLaunchStore fills root's launch store the way niwa does: a launch
// record, a hold, a stop note, a running mode, a session-state file and a wake
// marker.
func seedLaunchStore(t *testing.T, root string) {
	t.Helper()
	ctx := context.Background()
	if err := WriteLaunchRecord(root, storeTestRecord); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteHold(root, storeTestSession, "waiting on a review"); err != nil {
		t.Fatal(err)
	}
	if err := WriteStopNote(root, StopNote{SessionID: storeTestSession, By: StopNoteByNiwaStop}); err != nil {
		t.Fatal(err)
	}
	if err := RecordRunningMode(root, storeTestSession, "plan", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := AppendSessionLedger(ctx, root, storeTestSession, storeTestHolder, LedgerKindResume, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := MarkWakeAuthority(ctx, root, storeTestSession, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// linkStoreDir moves the store directory named by sub ("" for the store
// itself) to a directory outside root, puts a symlink to it in its place,
// and loosens the target's mode so a chmod through the link shows. It
// returns the target.
func linkStoreDir(t *testing.T, root, sub string) string {
	t.Helper()
	dir := filepath.Join(LaunchDir(root), sub)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(dir, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	return target
}

// snapshotDir lists every name under dir with its mode and size, dir's own
// mode included, without following a link.
func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[rel] = fmt.Sprintf("%v %d", info.Mode(), info.Size())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func diffSnapshots(before, after map[string]string) []string {
	var diffs []string
	for name, was := range before {
		if now, ok := after[name]; !ok {
			diffs = append(diffs, name+" removed")
		} else if now != was {
			diffs = append(diffs, name+": "+was+" -> "+now)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			diffs = append(diffs, name+" added")
		}
	}
	return diffs
}

// storeOp is one way niwa reaches the launch store. run reports whether the
// operation was refused; a read must also not report "no record", since a
// caller reads that as nothing being there.
type storeOp struct {
	name string
	// subs are the store directories the operation goes through; a link at
	// the store itself or at any of them is refused.
	subs []string
	run  func(root string) (refused bool, detail string)
}

func refusedBy(err error) (bool, string) { return err != nil, fmt.Sprint(err) }

func refusedRead(err error) (bool, string) {
	return err != nil && !errors.Is(err, fs.ErrNotExist), fmt.Sprint(err)
}

func launchStoreOps() []storeOp {
	ctx := context.Background()
	return []storeOp{
		{"WriteLaunchRecord", nil, func(root string) (bool, string) {
			rec := storeTestRecord
			rec.DispatchID = "1b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d"
			return refusedBy(WriteLaunchRecord(root, rec))
		}},
		{"RemoveLaunchRecord", nil, func(root string) (bool, string) {
			return refusedBy(RemoveLaunchRecord(root, storeTestRecord.DispatchID))
		}},
		{"WriteHold", []string{HoldDirName}, func(root string) (bool, string) {
			_, err := WriteHold(root, storeTestSession2, "waiting on a review")
			return refusedBy(err)
		}},
		{"ReadHold", []string{HoldDirName}, func(root string) (bool, string) {
			_, err := ReadHold(root, storeTestSession)
			return refusedRead(err)
		}},
		{"RemoveHold", []string{HoldDirName}, func(root string) (bool, string) {
			_, err := RemoveHold(root, storeTestSession)
			return refusedBy(err)
		}},
		{"MoveHold", []string{HoldDirName}, func(root string) (bool, string) {
			_, err := MoveHold(root, storeTestSession, storeTestSession2)
			return refusedBy(err)
		}},
		{"WriteStopNote", []string{StopNoteDirName}, func(root string) (bool, string) {
			return refusedBy(WriteStopNote(root, StopNote{SessionID: storeTestSession2, By: StopNoteByNiwaStop}))
		}},
		{"ReadStopNote", []string{StopNoteDirName}, func(root string) (bool, string) {
			_, err := ReadStopNote(root, storeTestSession)
			return refusedRead(err)
		}},
		{"RemoveStopNote", []string{StopNoteDirName}, func(root string) (bool, string) {
			return refusedBy(RemoveStopNote(root, storeTestSession))
		}},
		{"RecordRunningMode", []string{RunningModeDirName}, func(root string) (bool, string) {
			return refusedBy(RecordRunningMode(root, storeTestSession2, "plan", time.Now()))
		}},
		{"ReadRunningMode", []string{RunningModeDirName}, func(root string) (bool, string) {
			_, err := ReadRunningMode(root, storeTestSession)
			return refusedRead(err)
		}},
		{"RemoveRunningMode", []string{RunningModeDirName}, func(root string) (bool, string) {
			return refusedBy(RemoveRunningMode(root, storeTestSession))
		}},
		{"SweepRunningModes", []string{RunningModeDirName}, func(root string) (bool, string) {
			return refusedBy(SweepRunningModes(root, nil, time.Now().Add(2*RunningModeKeep)))
		}},
		{"LockHold", []string{SessionStateDirName}, func(root string) (bool, string) {
			release, err := LockHold(ctx, root, storeTestSession2, storeTestHolder)
			if err == nil {
				release()
			}
			return refusedBy(err)
		}},
		{"AppendSessionLedger", []string{SessionStateDirName}, func(root string) (bool, string) {
			return refusedBy(AppendSessionLedger(ctx, root, storeTestSession, storeTestHolder, LedgerKindResume, time.Now()))
		}},
		{"ReadSessionState", []string{SessionStateDirName}, func(root string) (bool, string) {
			_, err := ReadSessionState(root, storeTestSession)
			return refusedRead(err)
		}},
		{"RemoveSessionState", []string{SessionStateDirName}, func(root string) (bool, string) {
			return refusedBy(RemoveSessionState(root, storeTestSession))
		}},
		{"MoveSessionState", []string{SessionStateDirName}, func(root string) (bool, string) {
			return refusedBy(MoveSessionState(ctx, root, storeTestSession, storeTestSession2, storeTestHolder))
		}},
		{"MarkWakeAuthority", []string{SessionStateDirName}, func(root string) (bool, string) {
			return refusedBy(MarkWakeAuthority(ctx, root, storeTestSession2, time.Now()))
		}},
		{"TakeWakeAuthority", []string{SessionStateDirName}, func(root string) (bool, string) {
			took := TakeWakeAuthority(root, storeTestSession, time.Now(), time.Hour)
			return !took, fmt.Sprintf("took = %v", took)
		}},
		{"ClearWakeAuthority", []string{SessionStateDirName}, func(root string) (bool, string) {
			return refusedBy(ClearWakeAuthority(root, storeTestSession))
		}},
	}
}

// Every path that reads, writes, chmods or removes in the launch store
// refuses a store, or a directory in it, that is a symlink, before anything
// goes through the link: the directory the link names is left exactly as it
// was.
func TestLaunchStoreSymlinkIsRefusedOnEveryPath(t *testing.T) {
	for _, op := range launchStoreOps() {
		for _, sub := range append([]string{""}, op.subs...) {
			where := "the store"
			if sub != "" {
				where = sub
			}
			t.Run(op.name+"/"+where, func(t *testing.T) {
				root := t.TempDir()
				seedLaunchStore(t, root)
				target := linkStoreDir(t, root, sub)
				before := snapshotDir(t, target)

				refused, detail := op.run(root)
				if !refused {
					t.Errorf("%s went through a symlinked %s: %s", op.name, where, detail)
				}
				if diffs := diffSnapshots(before, snapshotDir(t, target)); len(diffs) > 0 {
					t.Errorf("%s changed the directory the link names: %s", op.name, strings.Join(diffs, "; "))
				}
			})
		}
	}
}

// The refusal names the directory and says how to clear it, so a person who
// meets it isn't stuck.
func TestLaunchStoreSymlinkRefusalSaysHowToClearIt(t *testing.T) {
	root := t.TempDir()
	seedLaunchStore(t, root)
	linkStoreDir(t, root, HoldDirName)
	_, err := WriteHold(root, storeTestSession2, "waiting on a review")
	if err == nil {
		t.Fatal("the write went through a symlinked hold store")
	}
	dir := filepath.Join(LaunchDir(root), HoldDirName)
	for _, want := range []string{dir, "symbolic link", "remove the link"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
	// A caller tells a refused store from a broken record by the sentinel,
	// on a read as on a write.
	if !errors.Is(err, ErrLaunchStoreRefused) {
		t.Errorf("write refusal %q isn't ErrLaunchStoreRefused", err)
	}
	if _, err := ReadHold(root, storeTestSession); !errors.Is(err, ErrLaunchStoreRefused) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read error = %v, want ErrLaunchStoreRefused and not not-exist", err)
	}
}

// A store directory that isn't a directory, or that another user owns, is
// refused the same way, by writers and readers alike.
func TestLaunchStoreRefusesANonDirectoryOrAnotherOwner(t *testing.T) {
	t.Run("a file in place of the hold store", func(t *testing.T) {
		root := t.TempDir()
		seedLaunchStore(t, root)
		dir := filepath.Join(LaunchDir(root), HoldDirName)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteHold(root, storeTestSession2, "waiting on a review"); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("write error = %v, want a not-a-directory refusal", err)
		}
		if _, err := ReadHold(root, storeTestSession); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("read error = %v, want a refusal that isn't not-exist", err)
		}
	})
	// Not parallel: currentUID is package state.
	t.Run("another owner", func(t *testing.T) {
		root := t.TempDir()
		seedLaunchStore(t, root)
		other := os.Getuid() + 1
		currentUID = func() int { return other }
		t.Cleanup(func() { currentUID = os.Getuid })
		if _, err := WriteHold(root, storeTestSession2, "waiting on a review"); err == nil || !strings.Contains(err.Error(), "owned by another user") {
			t.Errorf("write error = %v, want an owner refusal", err)
		}
		if _, err := os.Lstat(filepath.Join(HoldDir(root), storeTestSession2+".json")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the hold was written under another owner's store: %v", err)
		}
		if _, err := ReadStopNote(root, storeTestSession); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("read error = %v, want a refusal that isn't not-exist", err)
		}
		if err := RemoveStopNote(root, storeTestSession); err == nil {
			t.Error("the stop note was removed from another owner's store")
		}
	})
}

// A file of another user in the store is refused, and not as one that isn't
// there. A holder record like that counts as one niwa can't read.
// Not parallel: currentUID is package state.
func TestReadStoreFileRefusesAnotherOwnersFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.json")
	if err := WriteStoreFile(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadStoreFile(path, 16); err != nil || string(data) != "{}" {
		t.Fatalf("its owner reads %q, %v", data, err)
	}
	other := os.Getuid() + 1
	currentUID = func() int { return other }
	t.Cleanup(func() { currentUID = os.Getuid })
	if _, err := ReadStoreFile(path, 16); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "not owned by the current user") {
		t.Errorf("read error = %v, want an owner refusal", err)
	}
}

// A writer repairs a loose mode on a real store directory rather than
// refusing it, and a missing store still reads as nothing there.
func TestLaunchStoreWriterRepairsALooseModeAndAMissingStoreReadsAsNone(t *testing.T) {
	root := t.TempDir()
	seedLaunchStore(t, root)
	for _, dir := range []string{LaunchDir(root), HoldDir(root)} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := WriteHold(root, storeTestSession2, "waiting on a review"); err != nil {
		t.Fatalf("the write refused a store with a loose mode: %v", err)
	}
	for _, dir := range []string{LaunchDir(root), HoldDir(root)} {
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("%s mode = %04o after the write, want 0700", dir, got)
		}
	}

	empty := t.TempDir()
	if _, err := ReadHold(empty, storeTestSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing store's hold read as %v, want not-exist", err)
	}
	if _, err := ReadSessionState(empty, storeTestSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing store's state read as %v, want not-exist", err)
	}
	if took := TakeWakeAuthority(empty, storeTestSession, time.Now(), time.Hour); took {
		t.Error("a missing store gave a wake marker")
	}
	if err := RemoveStopNote(empty, storeTestSession); err != nil {
		t.Errorf("removing from a missing store: %v", err)
	}
}
