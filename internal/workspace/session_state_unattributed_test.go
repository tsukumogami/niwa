package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"
)

// AppendOutsideResume appends an outside-resume entry, which makes the file
// v2, and creates the file when there is none.
func TestAppendOutsideResume(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	if err := AppendOutsideResume(context.Background(), root, stateSID, "t", at); err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Schema != SessionStateSchemaV2 || len(st.Ledger) != 1 || st.Ledger[0].Kind != LedgerKindOutsideResume || !st.Ledger[0].At.Equal(at) {
		t.Errorf("state = %+v, want a v2 file with one outside-resume entry", st)
	}
}

// AppendOutsideResume leaves a file that fails its strict read where and as
// it is, with an error, rather than setting it aside as other writers do: a
// hook mustn't throw away state a command could still repair.
func TestAppendOutsideResumeLeavesAnUnreadableFile(t *testing.T) {
	root := t.TempDir()
	bad := []byte("not json")
	path := writeStateBytes(t, root, stateSID, bad, 0o600)
	if err := AppendOutsideResume(context.Background(), root, stateSID, "t", time.Now()); err == nil {
		t.Error("appended to an unreadable file")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, bad) {
		t.Errorf("state file = %q, %v; want it left alone", got, err)
	}
	if _, err := os.Lstat(path + ".unreadable"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file was set aside: %v", err)
	}
}

// The checkpoint's last_unattributed_at is a v2 fact: a checkpoint holding
// it writes a v2 file, a v1 file holding it fails its read, and a checkpoint
// that changes only that time is still saved.
func TestCheckpointLastUnattributedAt(t *testing.T) {
	root := t.TempDir()
	u := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("x", 3600))
	save := func(cp Checkpoint) {
		t.Helper()
		if err := RefreshCheckpoint(context.Background(), root, stateSID, "t", func(SessionState) (Checkpoint, bool) { return cp, true }); err != nil {
			t.Fatal(err)
		}
	}
	save(Checkpoint{ScannedSize: 100, At: time.Now()})
	if st, _ := ReadSessionState(root, stateSID); st.Schema != SessionStateSchema {
		t.Fatalf("schema = %q, want v1 with no unattributed time", st.Schema)
	}
	save(Checkpoint{ScannedSize: 100, At: time.Now(), LastUnattributedAt: &u})
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Schema != SessionStateSchemaV2 || st.Checkpoint == nil || st.Checkpoint.LastUnattributedAt == nil ||
		!st.Checkpoint.LastUnattributedAt.Equal(u) || st.Checkpoint.LastUnattributedAt.Location() != time.UTC {
		t.Errorf("state = %+v, want a v2 file with the time in UTC", st)
	}

	writeStateBytes(t, root, stateSID, []byte(`{"schema":"niwa.session-state/v1","session_id":"`+stateSID+`",
	  "checkpoint":{"scanned_size":1,"at":"2026-12-01T10:00:00Z","last_unattributed_at":"2026-12-01T09:00:00Z"}}`), 0o600)
	if _, err := ReadSessionState(root, stateSID); err == nil {
		t.Error("read a v1 file whose checkpoint holds last_unattributed_at")
	}
}
