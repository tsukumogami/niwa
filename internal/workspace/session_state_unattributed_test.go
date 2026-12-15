package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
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

// An outside-resume entry less than OutsideResumeSpacing after the newest
// entry, when that one is an outside-resume entry, is skipped; one after a
// niwa entry is never skipped, however close, and one at the spacing is kept.
func TestAppendOutsideResumeSpacing(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t0 := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	add := func(at time.Time) {
		t.Helper()
		if err := AppendOutsideResume(ctx, root, stateSID, "t", at); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func() []string {
		t.Helper()
		st, err := ReadSessionState(root, stateSID)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range st.Ledger {
			out = append(out, e.At.Sub(t0).String()+" "+e.Kind)
		}
		return out
	}
	add(t0)
	add(t0.Add(2 * time.Second))
	add(t0.Add(4 * time.Second))
	if got := kinds(); len(got) != 1 {
		t.Fatalf("ledger = %v, want the first entry alone", got)
	}
	if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindResume, t0.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	add(t0.Add(6 * time.Second))
	add(t0.Add(11 * time.Second))
	want := []string{"0s outside-resume", "5s resume", "6s outside-resume", "11s outside-resume"}
	if got := kinds(); !slices.Equal(got, want) {
		t.Errorf("ledger = %v, want %v", got, want)
	}
}

// However many hook entries are appended, the ledger keeps at most
// MaxOutsideResumeEntries of them, the newest, and every niwa entry stays.
func TestAppendOutsideResumeKeepsNiwaEntries(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		if err := AppendSessionLedger(ctx, root, stateSID, "t", LedgerKindRetask, t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	start := t0.Add(time.Hour)
	for i := 0; i < 3*MaxLedgerEntries; i++ {
		if err := AppendOutsideResume(ctx, root, stateSID, "t", start.Add(time.Duration(i)*OutsideResumeSpacing)); err != nil {
			t.Fatal(err)
		}
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	var niwa, hook int
	var newest time.Time
	for _, e := range st.Ledger {
		if e.Kind == LedgerKindOutsideResume {
			hook++
			newest = e.At
		} else {
			niwa++
		}
	}
	last := start.Add(time.Duration(3*MaxLedgerEntries-1) * OutsideResumeSpacing)
	if niwa != 4 || hook != MaxOutsideResumeEntries || !newest.Equal(last) {
		t.Errorf("ledger holds %d niwa and %d hook entries, newest hook %v; want 4, %d, %v", niwa, hook, newest, MaxOutsideResumeEntries, last)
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
