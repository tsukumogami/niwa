package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

var ledgerNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func writeLedger(t *testing.T, home string, entries ...LedgerEntry) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(ledgerFile{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LedgerPath(home), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readLedger(t *testing.T, home string) []LedgerEntry {
	t.Helper()
	data, err := os.ReadFile(LedgerPath(home))
	if err != nil {
		t.Fatal(err)
	}
	var f ledgerFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Entries
}

func entryAt(t time.Time, id string) LedgerEntry {
	return LedgerEntry{At: t.UTC().Format(time.RFC3339), Workspace: "w-test", Source: SourceGitHub, Identity: id}
}

func openTestLedger(t *testing.T, home string, now time.Time) *Ledger {
	t.Helper()
	l, err := OpenLedger(context.Background(), home, now, "test", time.Second)
	if err != nil {
		t.Fatalf("OpenLedger: %v", err)
	}
	t.Cleanup(l.Close)
	return l
}

func TestOpenLedger_MissingFileIsEmptyAndNotCreated(t *testing.T) {
	home := t.TempDir()
	l := openTestLedger(t, home, ledgerNow)
	if l.Count() != 0 {
		t.Fatalf("Count = %d, want 0", l.Count())
	}
	if _, ok := l.Oldest(); ok {
		t.Fatal("Oldest reported an entry in an empty ledger")
	}
	if _, err := os.Stat(LedgerPath(home)); !os.IsNotExist(err) {
		t.Fatalf("opening an empty ledger wrote the file: %v", err)
	}
}

func TestOpenLedger_EntryExactlyAWindowOldNoLongerCounts(t *testing.T) {
	home := t.TempDir()
	writeLedger(t, home,
		entryAt(ledgerNow.Add(-LedgerWindow), "a/b#1"),
		entryAt(ledgerNow.Add(-LedgerWindow+time.Second), "a/b#2"),
		entryAt(ledgerNow.Add(-time.Hour), "a/b#3"),
	)
	l := openTestLedger(t, home, ledgerNow)
	if l.Count() != 2 {
		t.Fatalf("Count = %d, want 2 (the entry exactly 24 hours old no longer counts)", l.Count())
	}
	oldest, ok := l.Oldest()
	if !ok || !oldest.Equal(ledgerNow.Add(-LedgerWindow+time.Second)) {
		t.Fatalf("Oldest = %v, %v", oldest, ok)
	}
}

func TestOpenLedger_FutureEntryIsTreatedAsMadeNowAndRewritten(t *testing.T) {
	home := t.TempDir()
	writeLedger(t, home,
		entryAt(ledgerNow.Add(LedgerFutureSkew), "a/b#1"),             // within the skew: kept as dated
		entryAt(ledgerNow.Add(LedgerFutureSkew+time.Second), "a/b#2"), // past it: now
		entryAt(ledgerNow.Add(365*24*time.Hour), "a/b#3"),             // far ahead: now
	)
	l := openTestLedger(t, home, ledgerNow)
	if l.Count() != 3 {
		t.Fatalf("Count = %d, want 3", l.Count())
	}
	l.Close()
	got := readLedger(t, home)
	want := []string{
		ledgerNow.Add(LedgerFutureSkew).Format(time.RFC3339),
		ledgerNow.Format(time.RFC3339),
		ledgerNow.Format(time.RFC3339),
	}
	for i, e := range got {
		if e.At != want[i] {
			t.Errorf("entry %d at %s, want %s", i, e.At, want[i])
		}
	}
	// A day later the rewritten entries age out instead of staying pinned.
	l2 := openTestLedger(t, home, ledgerNow.Add(LedgerWindow+LedgerFutureSkew))
	if l2.Count() != 0 {
		t.Fatalf("a day later Count = %d, want 0", l2.Count())
	}
}

func TestOpenLedger_UnparsableFileNamesItsPath(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LedgerPath(home), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := OpenLedger(context.Background(), home, ledgerNow, "test", time.Second)
	var re *LedgerReadError
	if !errors.As(err, &re) {
		t.Fatalf("err = %v, want a *LedgerReadError", err)
	}
	if !strings.Contains(err.Error(), LedgerPath(home)) {
		t.Fatalf("error %q doesn't name the path", err)
	}
	// The lock was released: a second open isn't held off by the failed one.
	if release, err := filelock.TryFileLock(LedgerLockPath(home), "check"); err != nil {
		t.Fatalf("the lock is still held after a failed open: %v", err)
	} else {
		release()
	}
}

func TestOpenLedger_BadEntryTimeIsAReadError(t *testing.T) {
	home := t.TempDir()
	writeLedger(t, home, LedgerEntry{At: "yesterday", Workspace: "w", Source: "github", Identity: "a/b#1"})
	_, err := OpenLedger(context.Background(), home, ledgerNow, "test", time.Second)
	var re *LedgerReadError
	if !errors.As(err, &re) {
		t.Fatalf("err = %v, want a *LedgerReadError", err)
	}
}

func TestLedger_ReserveAndReleaseWriteTheFile(t *testing.T) {
	home := t.TempDir()
	l := openTestLedger(t, home, ledgerNow)
	a, b := entryAt(ledgerNow, "a/b#1"), entryAt(ledgerNow, "a/b#2")
	if err := l.Reserve(a); err != nil {
		t.Fatal(err)
	}
	if err := l.Reserve(b); err != nil {
		t.Fatal(err)
	}
	if got := readLedger(t, home); len(got) != 2 {
		t.Fatalf("file holds %d entries after two reservations, want 2", len(got))
	}
	info, err := os.Stat(LedgerPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("ledger mode %v, want 0600", info.Mode().Perm())
	}
	if err := l.Release(a); err != nil {
		t.Fatal(err)
	}
	got := readLedger(t, home)
	if len(got) != 1 || got[0] != b {
		t.Fatalf("after releasing the first, file holds %+v", got)
	}
	if l.Count() != 1 {
		t.Fatalf("Count = %d, want 1", l.Count())
	}
}

func TestLedger_ReserveThatCantBeWrittenLeavesTheCountAlone(t *testing.T) {
	home := t.TempDir()
	l := openTestLedger(t, home, ledgerNow)
	// A directory where the ledger file goes makes the rename fail.
	if err := os.Mkdir(LedgerPath(home), 0o700); err != nil {
		t.Fatal(err)
	}
	err := l.Reserve(entryAt(ledgerNow, "a/b#1"))
	var we *LedgerWriteError
	if !errors.As(err, &we) {
		t.Fatalf("err = %v, want a *LedgerWriteError", err)
	}
	if l.Count() != 0 {
		t.Fatalf("Count = %d after a failed reservation, want 0", l.Count())
	}
}

func TestOpenLedger_BusyLockNamesItsHolder(t *testing.T) {
	home := t.TempDir()
	first := openTestLedger(t, home, ledgerNow)
	defer first.Close()
	_, err := OpenLedger(context.Background(), home, ledgerNow, "second", 50*time.Millisecond)
	var be *LedgerBusyError
	if !errors.As(err, &be) {
		t.Fatalf("err = %v, want a *LedgerBusyError", err)
	}
	if be.Holder != "test" {
		t.Fatalf("holder = %q, want the first opener's line", be.Holder)
	}
	if be.Error() != "ledger busy (test)" {
		t.Fatalf("Error() = %q", be.Error())
	}
}

// Passes from several workspaces sharing one ledger each take the room the
// limit leaves and reserve that many: between them they never stage more than
// the limit.
func TestLedger_WorkspacesSharingOneLedgerNeverExceedTheLimit(t *testing.T) {
	home := t.TempDir()
	const limit, workers, perPass = 5, 8, 3
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			l, err := OpenLedger(context.Background(), home, ledgerNow, fmt.Sprintf("worker %d", w), 10*time.Second)
			if err != nil {
				errs <- err
				return
			}
			defer l.Close()
			room := min(limit-l.Count(), perPass)
			for i := 0; i < room; i++ {
				e := LedgerEntry{At: ledgerNow.Format(time.RFC3339), Workspace: fmt.Sprintf("w-%d", w), Source: SourceGitHub, Identity: fmt.Sprintf("a/b#%d", i)}
				if err := l.Reserve(e); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := len(readLedger(t, home)); got != limit {
		t.Fatalf("ledger holds %d entries, want exactly the limit %d", got, limit)
	}
}
