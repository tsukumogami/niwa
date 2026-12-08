package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRefreshCheckpointSavesAndKeepsTheRest(t *testing.T) {
	root := t.TempDir()
	before := seedState(t, root)
	person := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("x", 3600))
	saved := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(st SessionState) (Checkpoint, bool) {
		if len(st.Ledger) != 1 {
			t.Errorf("fn saw ledger %+v, want the seeded entry", st.Ledger)
		}
		return Checkpoint{LastPersonAt: &person, ScannedSize: 4096, At: saved}, true
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	cp := st.Checkpoint
	if cp == nil || cp.ScannedSize != 4096 || !cp.At.Equal(saved) || cp.LastPersonAt == nil || !cp.LastPersonAt.Equal(person) {
		t.Fatalf("checkpoint %+v", cp)
	}
	if cp.LastPersonAt.Location() != time.UTC {
		t.Errorf("last_person_at saved in %v, want UTC", cp.LastPersonAt.Location())
	}
	if *st.Mode != *before.Mode || len(st.Ledger) != 1 {
		t.Errorf("the refresh changed the mode or ledger: %+v", st)
	}

	// A checkpoint of none, then false from fn: the saved one stays.
	if err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{ScannedSize: 8192, At: saved}, true
	}); err != nil {
		t.Fatal(err)
	}
	if err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{}, false
	}); err != nil {
		t.Fatal(err)
	}
	st, _ = ReadSessionState(root, stateSID)
	if st.Checkpoint == nil || st.Checkpoint.LastPersonAt != nil || st.Checkpoint.ScannedSize != 8192 {
		t.Errorf("checkpoint %+v, want none at 8192", st.Checkpoint)
	}

	// The move carries the checkpoint.
	if err := MoveSessionState(context.Background(), root, stateSID, movedSID, "t"); err != nil {
		t.Fatal(err)
	}
	moved, err := ReadSessionState(root, movedSID)
	if err != nil || moved.Checkpoint == nil || moved.Checkpoint.ScannedSize != 8192 {
		t.Errorf("moved checkpoint %+v, err %v", moved.Checkpoint, err)
	}
}

func TestRefreshCheckpointLeavesAnUnreadableFile(t *testing.T) {
	root := t.TempDir()
	seedState(t, root)
	path, _ := SessionStatePath(root, stateSID)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		called = true
		return Checkpoint{ScannedSize: 1, At: time.Now()}, true
	})
	if err == nil {
		t.Fatal("a refresh over an unreadable file went through")
	}
	if called {
		t.Error("fn ran on an empty state standing in for an unreadable file")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{not json" {
		t.Errorf("the unreadable file was changed: %q", data)
	}
	if _, err := os.Lstat(path + ".unreadable"); err == nil {
		t.Error("the unreadable file was set aside")
	}
}

func TestRefreshCheckpointNoFileStartsOne(t *testing.T) {
	root := t.TempDir()
	if err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{}, false
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(SessionStateDir(root), stateSID+".json")); err == nil {
		t.Error("a refresh with nothing to save wrote a file")
	}
	if err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) {
		return Checkpoint{ScannedSize: 10, At: time.Now()}, true
	}); err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil || st.Checkpoint == nil || st.Mode != nil || len(st.Ledger) != 0 {
		t.Errorf("state %+v, err %v", st, err)
	}
}

func TestCheckpointStrictRead(t *testing.T) {
	zero := time.Time{}
	now := time.Now()
	for name, cp := range map[string]Checkpoint{
		"negative size":        {ScannedSize: -1, At: now},
		"no at":                {ScannedSize: 1},
		"empty last_person_at": {LastPersonAt: &zero, ScannedSize: 1, At: now},
	} {
		st := SessionState{Schema: SessionStateSchema, SessionID: stateSID, Checkpoint: &cp}
		if err := checkSessionState(st, stateSID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
