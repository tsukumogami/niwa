package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

func TestAppendSessionLedger(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindResume, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	want := []LedgerEntry{{At: at, Kind: LedgerKindRetask}, {At: at.Add(time.Minute), Kind: LedgerKindResume}}
	if len(st.Ledger) != 2 || st.Ledger[0] != want[0] || st.Ledger[1] != want[1] {
		t.Errorf("ledger = %+v, want %+v", st.Ledger, want)
	}
	if st.Mode != nil {
		t.Errorf("an append set a mode: %+v", st.Mode)
	}
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindObserve+"x", at); err == nil {
		t.Error("an unknown kind was appended")
	}
}

// A mode switch keeps the ledger, and an append keeps the mode.
func TestSessionLedgerAndModeKeepEachOther(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside)); err != nil {
		t.Fatal(err)
	}
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindWatchContinue, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode == nil || st.Mode.Value != "auto" {
		t.Errorf("mode = %+v, want auto", st.Mode)
	}
	if len(st.Ledger) != 2 || st.Ledger[0].Kind != LedgerKindRetask || st.Ledger[1].Kind != LedgerKindWatchContinue {
		t.Errorf("ledger = %+v, want retask then watch-continue", st.Ledger)
	}
}

// niwa keeps the newest MaxLedgerEntries entries.
func TestSessionLedgerKeepsTheNewest(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for i := 0; i < MaxLedgerEntries+5; i++ {
		if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ledger) != MaxLedgerEntries {
		t.Fatalf("ledger holds %d entries, want %d", len(st.Ledger), MaxLedgerEntries)
	}
	if first := at.Add(5 * time.Minute); !st.Ledger[0].At.Equal(first) {
		t.Errorf("oldest kept entry = %v, want %v", st.Ledger[0].At, first)
	}
}

// A file written before the ledger existed reads, and one holding an observe
// entry, which the session observer writes, reads too. An entry of no known kind, or
// with no time, makes the file unreadable.
func TestReadSessionStateLedger(t *testing.T) {
	root := t.TempDir()
	prefix := fmt.Sprintf(`{"schema":%q,"session_id":%q`, SessionStateSchema, stateSID)
	writeStateBytes(t, root, stateSID, []byte(prefix+`,"mode":{"value":"auto","set_by":"person","via":"outside","set_at":"2026-12-07T10:00:00Z"}}`), 0o600)
	st, err := ReadSessionState(root, stateSID)
	if err != nil || st.Ledger != nil {
		t.Fatalf("a state file without a ledger = %+v, %v", st, err)
	}

	writeStateBytes(t, root, stateSID, []byte(prefix+`,"ledger":[{"at":"2026-12-07T10:00:00Z","kind":"observe"}]}`), 0o600)
	st, err = ReadSessionState(root, stateSID)
	if err != nil || len(st.Ledger) != 1 || st.Ledger[0].Kind != LedgerKindObserve {
		t.Fatalf("a state file with an observe entry = %+v, %v", st, err)
	}

	for _, bad := range []string{
		`,"ledger":[{"at":"2026-12-07T10:00:00Z","kind":"person"}]}`,
		`,"ledger":[{"kind":"retask"}]}`,
	} {
		writeStateBytes(t, root, stateSID, []byte(prefix+bad), 0o600)
		if _, err := ReadSessionState(root, stateSID); err == nil {
			t.Errorf("%s read", bad)
		}
	}
}

// A busy lock refuses the append and leaves the ledger as it was.
func TestAppendSessionLedgerBusy(t *testing.T) {
	saved := sessionStateLockTimeout
	sessionStateLockTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sessionStateLockTimeout = saved })

	root := t.TempDir()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if err := AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
	path, _ := SessionStatePath(root, stateSID)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lockPath, _ := sessionStateLockPath(root, stateSID)
	release, err := filelock.TryFileLock(lockPath, "someone")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	err = AppendSessionLedger(context.Background(), root, stateSID, "t", LedgerKindResume, at.Add(time.Minute))
	if !errors.Is(err, ErrSessionStateBusy) {
		t.Errorf("error = %v, want busy", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("a busy append changed the file:\n%s", after)
	}
	if strings.Contains(string(after), LedgerKindResume) {
		t.Errorf("the refused entry was written")
	}
}
