package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

const (
	modeSID      = "11111111-2222-4333-8444-555555555555"
	modeOtherSID = "11111111-2222-4333-8444-666666666666"
)

func recordMode(t *testing.T, root, mode string, at time.Time) {
	t.Helper()
	if err := RecordRunningMode(root, modeSID, mode, at); err != nil {
		t.Fatal(err)
	}
}

func wantMode(t *testing.T, root, mode string, unsettled bool) {
	t.Helper()
	rec, err := ReadRunningMode(root, modeSID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Mode != mode || rec.Unsettled != unsettled {
		t.Errorf("read %q (unsettled %v), want %q (unsettled %v)", rec.Mode, rec.Unsettled, mode, unsettled)
	}
}

// block puts a directory that isn't empty at one of the session's paths, so
// nothing can be renamed to it or removed from it.
func block(t *testing.T, root, ext string) (unblock func()) {
	t.Helper()
	dir := filepath.Join(RunningModeDir(root), modeSID+ext)
	if err := os.MkdirAll(filepath.Join(dir, "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunningMode_FollowsTheSession(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	if _, err := ReadRunningMode(root, modeSID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no record reads as %v", err)
	}
	for i, mode := range []string{"bypassPermissions", "default", "bypassPermissions", RunningModeUnrecognized} {
		recordMode(t, root, mode, now.Add(time.Duration(i-10)*time.Second))
		wantMode(t, root, mode, false)
	}
	entries, err := os.ReadDir(RunningModeDir(root))
	if err != nil || len(entries) != 2 {
		t.Errorf("the directory holds %v (%v), want the record and the lock", entries, err)
	}
}

// The mode already on record isn't written again.
func TestRunningMode_WritesOnlyAChange(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "auto", now.Add(-time.Minute))
	path := filepath.Join(RunningModeDir(root), modeSID+".json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	recordMode(t, root, "auto", now)
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Error("an unchanged mode was written again")
	}
}

// A call that began before the one on record doesn't put its mode back, and a
// record from the future doesn't stop later ones.
func TestRunningMode_OrderOfCalls(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "default", now)
	recordMode(t, root, "bypassPermissions", now.Add(-time.Second))
	wantMode(t, root, "default", false)

	root = t.TempDir()
	recordMode(t, root, "bypassPermissions", now.Add(time.Hour))
	recordMode(t, root, "default", now)
	wantMode(t, root, "default", false)
}

// A change that can't be written keeps the last seen mode, marked, and the
// next one that can settles it, whether or not the mode is the same.
func TestRunningMode_FailedWriteKeepsTheLastMode(t *testing.T) {
	for _, next := range []string{"bypassPermissions", "plan"} {
		root, now := t.TempDir(), time.Now()
		recordMode(t, root, "plan", now.Add(-3*time.Second))
		unblock := block(t, root, ".tmp")
		if err := RecordRunningMode(root, modeSID, "bypassPermissions", time.Now()); err == nil {
			t.Fatal("the blocked write succeeded")
		}
		wantMode(t, root, "plan", true)
		unblock()
		recordMode(t, root, next, time.Now())
		wantMode(t, root, next, false)
	}
}

// A call that gives up waiting for the lock just after another has written
// leaves that record in place, and it reads as unsettled until a later call.
func TestRunningMode_LateCallKeepsTheRecord(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "bypassPermissions", now.Add(-3*time.Second))
	prev := runningModeWritten
	t.Cleanup(func() { runningModeWritten = prev })
	var late error
	runningModeWritten = func() {
		runningModeWritten = prev
		late = RecordRunningMode(root, modeSID, "default", now.Add(-time.Second))
	}
	recordMode(t, root, "plan", now.Add(-2*time.Second))
	if late == nil {
		t.Fatal("the late call got the lock")
	}
	wantMode(t, root, "plan", true)
	recordMode(t, root, "plan", time.Now())
	wantMode(t, root, "plan", false)
}

// A call without the lock changes no file but its own mark, and one that
// began before the mark doesn't settle the record.
func TestRunningMode_NoLockOnlyMarks(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "plan", now.Add(-time.Minute))
	path := filepath.Join(RunningModeDir(root), modeSID+".json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	release, err := filelock.WaitFileLock(context.Background(), filepath.Join(RunningModeDir(root), runningModeLockName), "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordRunningMode(root, modeSID, "default", now); err == nil {
		t.Fatal("the call got a lock that is held")
	}
	// The gate hook gives the whole write 100 ms, and the lock is polled every 50.
	if runningModeLockWait <= 0 || runningModeLockWait > 50*time.Millisecond {
		t.Errorf("a call waits %v for the lock; it should try twice and leave time to mark the change", runningModeLockWait)
	}
	release()
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the record was touched: %v", err)
	}
	wantMode(t, root, "plan", true)
	recordMode(t, root, "bypassPermissions", now.Add(-time.Second))
	wantMode(t, root, "bypassPermissions", true)
	recordMode(t, root, "default", time.Now())
	wantMode(t, root, "default", false)
}

// A call that waited for the lock looks again before it writes, so it doesn't
// replace the record of a later call that had it meanwhile.
func TestRunningMode_LooksAgainUnderTheLock(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "default", now.Add(-time.Minute))
	prevWait := runningModeLockWait
	runningModeLockWait = time.Minute
	t.Cleanup(func() { runningModeLockWait = prevWait })
	release, err := filelock.WaitFileLock(context.Background(), filepath.Join(RunningModeDir(root), runningModeLockName), "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- RecordRunningMode(root, modeSID, "bypassPermissions", now.Add(-2*time.Second)) }()
	// Long enough for the call to be waiting. If it isn't, it sees the later
	// record at its first look and the test still holds.
	time.Sleep(200 * time.Millisecond)
	data, err := json.Marshal(RunningMode{Schema: RunningModeSchema, SessionID: modeSID, Mode: "plan", SeenAt: now.Add(-time.Second).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(RunningModeDir(root), modeSID)
	if err := writeRunningModeFile(base+runningModeTempExt, base+runningModeRecordExt, data); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantMode(t, root, "plan", false)
}

// An older call that writes after a later one failed takes the failed one's
// file away, and the record still reads as unsettled until a later call.
func TestRunningMode_OlderWriteAfterAFailedOne(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "default", now.Add(-time.Minute))
	if err := os.WriteFile(filepath.Join(RunningModeDir(root), modeSID+".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	recordMode(t, root, "bypassPermissions", now.Add(-time.Second))
	wantMode(t, root, "bypassPermissions", true)
	recordMode(t, root, "bypassPermissions", time.Now())
	wantMode(t, root, "bypassPermissions", false)

	// A failed write from before the call that writes leaves nothing to say.
	tmp := filepath.Join(RunningModeDir(root), modeSID+".tmp")
	if err := os.WriteFile(tmp, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, now.Add(-time.Second), now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	wantMode(t, root, "bypassPermissions", true)
	recordMode(t, root, "plan", time.Now())
	wantMode(t, root, "plan", false)
}

// A record from the future says nothing about a change missed since.
func TestRunningMode_FutureRecordWithAMissedChange(t *testing.T) {
	root := t.TempDir()
	recordMode(t, root, "bypassPermissions", time.Now().Add(time.Hour))
	if err := markRunningModeMissed(filepath.Join(RunningModeDir(root), modeSID+runningModeMissedExt)); err != nil {
		t.Fatal(err)
	}
	wantMode(t, root, "bypassPermissions", true)
}

// The write leaves a launch store that others can reach as it is, since
// dispatch goes by that when it reads launch records.
func TestRunningMode_LooseStoreLeftAsItIs(t *testing.T) {
	root := t.TempDir()
	recordMode(t, root, "plan", time.Now())
	if err := os.Chmod(LaunchDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RecordRunningMode(root, modeSID, "default", time.Now()); err == nil {
		t.Error("the write went into a loose store")
	}
	if info, err := os.Stat(LaunchDir(root)); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the store is now %v, %v", info.Mode(), err)
	}
}

// A call older than the record doesn't replace it, unsettled or not.
func TestRunningMode_OlderCallAfterAMissedOne(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "plan", now.Add(-time.Second))
	if err := markRunningModeMissed(filepath.Join(RunningModeDir(root), modeSID+".missed")); err != nil {
		t.Fatal(err)
	}
	recordMode(t, root, "bypassPermissions", now.Add(-time.Minute))
	wantMode(t, root, "plan", true)
}

// A record that fails its checks is an error, not a mode and not a session
// without one, and the next change replaces it.
func TestRunningMode_DamagedRecord(t *testing.T) {
	path := func(root string) string { return filepath.Join(RunningModeDir(root), modeSID+".json") }
	for name, damage := range map[string]func(root string) error{
		"not json":           func(root string) error { return os.WriteFile(path(root), []byte("{"), 0o600) },
		"readable by others": func(root string) error { return os.Chmod(path(root), 0o644) },
		"another session's": func(root string) error {
			return os.WriteFile(path(root), []byte(`{"schema":"niwa.running-mode/v1","session_id":"`+modeOtherSID+`","mode":"plan"}`), 0o600)
		},
		"a symlink": func(root string) error {
			moved := filepath.Join(root, "moved.json")
			return errors.Join(os.Rename(path(root), moved), os.Symlink(moved, path(root)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			recordMode(t, root, "plan", time.Now().Add(-time.Second))
			if err := damage(root); err != nil {
				t.Fatal(err)
			}
			if rec, err := ReadRunningMode(root, modeSID); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("read %+v, %v", rec, err)
			}
			recordMode(t, root, "auto", time.Now())
			wantMode(t, root, "auto", false)
		})
	}
}

func TestRunningMode_RefusesABadSessionID(t *testing.T) {
	root := t.TempDir()
	if err := RecordRunningMode(root, "../x", "plan", time.Now()); err == nil {
		t.Error("a bad session id was recorded")
	}
	if _, err := os.Stat(LaunchDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something was made for it: %v", err)
	}
	if RemoveRunningMode(root, "../x") == nil {
		t.Error("a bad session id was removed")
	}
}

func TestRunningMode_Remove(t *testing.T) {
	root := t.TempDir()
	if err := RemoveRunningMode(root, modeSID); err != nil {
		t.Fatalf("with no store: %v", err)
	}
	recordMode(t, root, "plan", time.Now())
	for _, name := range []string{modeSID + ".missed", modeSID + ".tmp", modeOtherSID + ".json"} {
		if err := os.WriteFile(filepath.Join(RunningModeDir(root), name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveRunningMode(root, modeSID); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(RunningModeDir(root), "*-*"))
	if len(left) != 1 || filepath.Base(left[0]) != modeOtherSID+".json" {
		t.Errorf("left %v, want only the other session's record", left)
	}
}

// The sweep takes old files of sessions nothing owns, and only files that are
// exactly a record's.
func TestRunningMode_Sweep(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	recordMode(t, root, "plan", now)
	dir := RunningModeDir(root)
	old := now.Add(-RunningModeKeep - time.Hour)
	outside := filepath.Join(root, "outside.json")
	const gone, link, sub = "11111111-2222-4333-8444-777777777777", "11111111-2222-4333-8444-888888888888", "11111111-2222-4333-8444-999999999999"
	kept := []string{modeSID + ".json", gone + ".txt", "x" + gone + ".json", gone + ".json.bak", "notes.json", ".lock"}
	swept := []string{gone + ".json", gone + ".missed", gone + ".tmp"}
	for _, p := range append([]string{outside}, joinAll(dir, append(kept[1:], swept...))...) {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(outside, filepath.Join(dir, link+".json")), os.Mkdir(filepath.Join(dir, sub+".json"), 0o700)); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, link+".json", sub+".json")
	for _, p := range append([]string{outside}, joinAll(dir, append(kept, swept...))...) {
		if filepath.Base(p) != link+".json" {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	young := filepath.Join(dir, modeOtherSID+".json")
	if err := os.WriteFile(young, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SweepRunningModes(root, map[string]bool{modeSID: true}, now); err != nil {
		t.Fatal(err)
	}
	for _, p := range append(joinAll(dir, kept), outside, young) {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("the sweep took %s", filepath.Base(p))
		}
	}
	for _, p := range joinAll(dir, swept) {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("the sweep left %s", filepath.Base(p))
		}
	}
	// A link is left even when the link itself is old.
	if err := SweepRunningModes(root, nil, now.Add(2*RunningModeKeep)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, link+".json")); err != nil {
		t.Error("the sweep took a link")
	}
	if _, err := os.Lstat(outside); err != nil {
		t.Error("the sweep followed a link")
	}
}

func joinAll(dir string, names []string) []string {
	var out []string
	for _, n := range names {
		out = append(out, filepath.Join(dir, n))
	}
	return out
}

// The directory changes nothing for what reads the launch store.
func TestRunningMode_LaunchStoreReadsAsBefore(t *testing.T) {
	root := t.TempDir()
	recordMode(t, root, "plan", time.Now())
	if err := CheckLaunchStore(root); err != nil {
		t.Errorf("CheckLaunchStore: %v", err)
	}
	if entries, err := ListLaunchRecords(root); err != nil || len(entries) != 0 {
		t.Errorf("ListLaunchRecords = %v, %v", entries, err)
	}
}
