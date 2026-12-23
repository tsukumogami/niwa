package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

const movedSID = "c4444444-4444-4444-8444-444444444444"

func seedState(t *testing.T, root string) SessionState {
	t.Helper()
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindResume, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	st, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestMoveSessionStateCarriesEverything(t *testing.T) {
	root := t.TempDir()
	before := seedState(t, root)
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); err != nil {
		t.Fatal(err)
	}
	after, err := ReadSessionState(root, movedSID)
	if err != nil {
		t.Fatalf("the moved state doesn't read: %v", err)
	}
	if after.SessionID != movedSID {
		t.Errorf("session_id %q, want %q", after.SessionID, movedSID)
	}
	if *after.Mode != *before.Mode {
		t.Errorf("mode %+v, want %+v", *after.Mode, *before.Mode)
	}
	if len(after.Ledger) != 1 || after.Ledger[0] != before.Ledger[0] {
		t.Errorf("ledger %+v, want %+v", after.Ledger, before.Ledger)
	}
	for _, name := range []string{stateSID + ".json", stateSID + ".lock"} {
		if _, err := os.Lstat(filepath.Join(SessionStateDir(root), name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there after the move: %v", name, err)
		}
	}
}

// A move whose old file can't be removed takes back the copy it wrote, so
// the state stays under the old id alone; one whose copy can't be removed
// either says both ids have one.
func TestMoveSessionStateUndoesAFailedRemoval(t *testing.T) {
	from := func(root string) string { return filepath.Join(SessionStateDir(root), stateSID+".json") }
	to := func(root string) string { return filepath.Join(SessionStateDir(root), movedSID+".json") }
	failing := func(t *testing.T, fail func(path string) bool) {
		t.Helper()
		prev := removeStateFile
		removeStateFile = func(path string) error {
			if fail(path) {
				return errors.New("planted failure")
			}
			return os.Remove(path)
		}
		t.Cleanup(func() { removeStateFile = prev })
	}

	t.Run("copy removed", func(t *testing.T) {
		root := t.TempDir()
		before := seedState(t, root)
		failing(t, func(p string) bool { return p == from(root) })
		err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t")
		if err == nil {
			t.Fatal("a move whose old file stayed succeeded")
		}
		if _, err := os.Lstat(to(root)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the copy under the new id is still there: %v", err)
		}
		if st, err := ReadSessionState(root, stateSID); err != nil || len(st.Ledger) != len(before.Ledger) {
			t.Errorf("the old state = %+v, %v; want it as it was", st, err)
		}
	})
	t.Run("copy stays", func(t *testing.T) {
		root := t.TempDir()
		seedState(t, root)
		failing(t, func(string) bool { return true })
		err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t")
		if err == nil || !strings.Contains(err.Error(), "both ids have one") {
			t.Fatalf("move = %v, want the error naming both copies", err)
		}
	})
}

func TestMoveSessionStateNothingToMove(t *testing.T) {
	root := t.TempDir()
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); err != nil {
		t.Fatalf("a session with no state file: %v", err)
	}
	if _, err := os.Lstat(SessionStateDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a move with nothing to move made the store: %v", err)
	}
}

func TestMoveSessionStateNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	seedState(t, root)
	if _, err := UpdateSessionState(context.Background(), root, movedSID, "t", setMode("interactive", ModeSetByAgent, "")); err != nil {
		t.Fatal(err)
	}
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); err == nil {
		t.Fatal("a move onto an existing state file went through")
	}
	old, err := ReadSessionState(root, stateSID)
	if err != nil || old.Mode.Value != "auto" {
		t.Errorf("the old state changed: %+v, %v", old, err)
	}
	other, err := ReadSessionState(root, movedSID)
	if err != nil || other.Mode.Value != "interactive" {
		t.Errorf("the existing state changed: %+v, %v", other, err)
	}
}

func TestMoveSessionStateLeavesAnUnreadableFile(t *testing.T) {
	root := t.TempDir()
	path := writeStateBytes(t, root, stateSID, []byte("not json"), 0o600)
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); err == nil {
		t.Fatal("an unreadable state file was moved")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the unreadable file is gone: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(SessionStateDir(root), movedSID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file was written under the new id: %v", err)
	}
}

func TestMoveSessionStateBusyLock(t *testing.T) {
	saved := sessionStateLockTimeout
	sessionStateLockTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sessionStateLockTimeout = saved })

	root := t.TempDir()
	seedState(t, root)
	lockPath, _ := sessionStateLockPath(root, movedSID)
	release, err := filelock.TryFileLock(lockPath, "someone")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); !errors.Is(err, ErrSessionStateBusy) {
		t.Errorf("error = %v, want busy", err)
	}
	if _, err := ReadSessionState(root, stateSID); err != nil {
		t.Errorf("the old state didn't stay: %v", err)
	}
}

func TestRemoveSessionState(t *testing.T) {
	root := t.TempDir()
	seedState(t, root)
	lockPath, _ := sessionStateLockPath(root, stateSID)
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf("the lock file isn't there to remove: %v", err)
	}
	if err := RemoveSessionState(root, stateSID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(SessionStateDir(root), stateSID+".json"), lockPath} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	if err := RemoveSessionState(root, stateSID); err != nil {
		t.Errorf("removing what is already gone: %v", err)
	}
	if err := RemoveSessionState(root, "../x"); err == nil {
		t.Error("an invalid session id was accepted")
	}
}

func TestMoveHold(t *testing.T) {
	root := t.TempDir()
	if moved, err := MoveHold(root, stateSID, movedSID); moved || err != nil {
		t.Fatalf("no hold: moved %v, err %v", moved, err)
	}
	set, err := WriteHold(root, stateSID, "waiting on the release owner")
	if err != nil {
		t.Fatal(err)
	}
	set.SetAt = set.SetAt.Add(-time.Hour)
	path, _ := holdPath(root, stateSID)
	if err := writeHoldFile(root, path, set); err != nil {
		t.Fatal(err)
	}
	moved, err := MoveHold(root, stateSID, movedSID)
	if !moved || err != nil {
		t.Fatalf("moved %v, err %v", moved, err)
	}
	got, err := ReadHold(root, movedSID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != set.Reason || !got.SetAt.Equal(set.SetAt) {
		t.Errorf("moved hold %+v, want reason %q set at %v", got, set.Reason, set.SetAt)
	}
	if _, err := ReadHold(root, stateSID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the old hold is still there: %v", err)
	}
}

func TestMoveHoldNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	if _, err := WriteHold(root, stateSID, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteHold(root, movedSID, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveHold(root, stateSID, movedSID); err == nil {
		t.Fatal("a hold was moved onto an existing one")
	}
	if h, err := ReadHold(root, stateSID); err != nil || h.Reason != "first" {
		t.Errorf("the old hold changed: %+v, %v", h, err)
	}
	if h, err := ReadHold(root, movedSID); err != nil || h.Reason != "second" {
		t.Errorf("the existing hold changed: %+v, %v", h, err)
	}
}
