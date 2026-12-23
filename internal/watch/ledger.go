package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// The staging ledger counts new stagings for the daily staging limit
// ([global].watch_daily_stage_limit). It is per user, not per workspace: one
// file, ~/.niwa/watch-ledger.json, lists one entry per new staging from every
// workspace on the host, and one lock, ~/.niwa/locks/watch-ledger.lock,
// serializes the passes that read and write it. A pass with a limit set holds
// the lock across its staging switch, so two workspaces' passes can't both
// count the same free place.
//
// With no limit set nothing here runs: the ledger is neither read nor written.

// LedgerWindow is how long an entry counts: a staging made at t counts until
// t + LedgerWindow, and an entry exactly that old no longer counts.
const LedgerWindow = 24 * time.Hour

// LedgerFutureSkew is how far ahead of the clock an entry may be dated before
// it is treated as made now. A clock set back would otherwise leave entries
// dated in its future that never age out.
const LedgerFutureSkew = 5 * time.Minute

// LedgerLockWait is how long a pass waits for another pass to release the
// ledger lock before it gives up on staging anything new.
const LedgerLockWait = 60 * time.Second

const ledgerName = "watch-ledger.json"

// LedgerEntry is one new staging: when, from which workspace (its host
// directory key), and which request from which source.
type LedgerEntry struct {
	At        string `json:"at"`
	Workspace string `json:"workspace"`
	Source    string `json:"source"`
	Identity  string `json:"identity"`
}

type ledgerFile struct {
	Entries []LedgerEntry `json:"entries"`
}

// LedgerPath is the staging ledger, ~/.niwa/watch-ledger.json.
func LedgerPath(home string) string {
	return filepath.Join(home, ".niwa", ledgerName)
}

// LedgerLockPath is the staging ledger's lock, ~/.niwa/locks/watch-ledger.lock.
func LedgerLockPath(home string) string {
	return filepath.Join(home, ".niwa", "locks", "watch-ledger.lock")
}

// LedgerBusyError is a ledger lock another pass still held when the wait ran
// out. Holder is that pass's holder line, cleaned for printing.
type LedgerBusyError struct {
	Holder string
}

func (e *LedgerBusyError) Error() string {
	return fmt.Sprintf("ledger busy (%s)", e.Holder)
}

// LedgerReadError is a ledger file that exists but can't be read or parsed.
// The pass fails on it, naming the path, rather than reading it as empty;
// deleting the file resets the count.
type LedgerReadError struct {
	Path string
	Err  error
}

func (e *LedgerReadError) Error() string {
	return fmt.Sprintf("the staging ledger %s can't be read (%v); delete it to reset the daily count", e.Path, e.Err)
}

func (e *LedgerReadError) Unwrap() error { return e.Err }

// LedgerWriteError is a ledger that couldn't be written. A pass that gets it
// stages nothing new rather than staging uncounted.
type LedgerWriteError struct {
	Path string
	Err  error
}

func (e *LedgerWriteError) Error() string {
	return fmt.Sprintf("the staging ledger %s can't be written (%v)", e.Path, e.Err)
}

func (e *LedgerWriteError) Unwrap() error { return e.Err }

// Ledger is the open staging ledger, held under its lock until Close.
type Ledger struct {
	path    string
	entries []LedgerEntry
	times   []time.Time
	release func()
}

// OpenLedger takes the ledger lock, waiting up to wait for another pass to
// release it, and reads the ledger. holder is the line written into the lock
// file for a waiting pass to show. Entries dated more than LedgerFutureSkew
// after now are treated as made now, and the file is rewritten so they age
// from now; entries LedgerWindow old or older are dropped.
//
// Errors: a lock still held when the wait runs out is a *LedgerBusyError; a
// platform without file locking wraps filelock.ErrLockUnsupported; a file
// that can't be read or parsed is a *LedgerReadError; a rewrite that fails is
// a *LedgerWriteError. On any error the lock is not held.
func OpenLedger(ctx context.Context, home string, now time.Time, holder string, wait time.Duration) (*Ledger, error) {
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", filepath.Join(home, ".niwa"), err)
	}
	release, err := filelock.WaitFileLock(ctx, LedgerLockPath(home), holder, wait)
	if err != nil {
		if errors.Is(err, filelock.ErrLockHeld) {
			return nil, &LedgerBusyError{Holder: ledgerHolder(err)}
		}
		return nil, err
	}
	l := &Ledger{path: LedgerPath(home), release: release}
	rewrite, err := l.load(now)
	if err != nil {
		release()
		return nil, err
	}
	if rewrite {
		if err := l.save(); err != nil {
			release()
			return nil, err
		}
	}
	return l, nil
}

// ledgerHolder reads the holder line out of a WaitFileLock timeout, worded
// "<ErrLockHeld> by <holder> after waiting <d>".
func ledgerHolder(err error) string {
	_, rest, ok := strings.Cut(err.Error(), filelock.ErrLockHeld.Error()+" by ")
	if !ok {
		return "another niwa command"
	}
	if i := strings.LastIndex(rest, " after waiting "); i >= 0 {
		rest = rest[:i]
	}
	if h := SanitizeErrorLine(rest); h != "" {
		return h
	}
	return "another niwa command"
}

// load reads the file and keeps the entries that still count. It reports
// whether a future-dated entry was moved to now, which the caller writes back.
func (l *Ledger) load(now time.Time) (bool, error) {
	data, err := os.ReadFile(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, &LedgerReadError{Path: l.path, Err: err}
	}
	var f ledgerFile
	if err := json.Unmarshal(data, &f); err != nil {
		return false, &LedgerReadError{Path: l.path, Err: err}
	}
	now = now.UTC()
	moved := false
	for _, e := range f.Entries {
		at, err := time.Parse(time.RFC3339, e.At)
		if err != nil {
			return false, &LedgerReadError{Path: l.path, Err: fmt.Errorf("entry time %q is not an RFC 3339 time", SanitizeErrorLine(e.At))}
		}
		if at.After(now.Add(LedgerFutureSkew)) {
			at = now
			e.At = now.Format(time.RFC3339)
			moved = true
		}
		if now.Sub(at) >= LedgerWindow {
			continue
		}
		l.entries = append(l.entries, e)
		l.times = append(l.times, at)
	}
	return moved, nil
}

// Count is how many stagings the ledger counts in the last LedgerWindow.
func (l *Ledger) Count() int { return len(l.entries) }

// Oldest is the time of the oldest counted entry; false when there is none.
// The next place frees at Oldest() + LedgerWindow.
func (l *Ledger) Oldest() (time.Time, bool) {
	if len(l.times) == 0 {
		return time.Time{}, false
	}
	oldest := l.times[0]
	for _, t := range l.times[1:] {
		if t.Before(oldest) {
			oldest = t
		}
	}
	return oldest, true
}

// Reserve adds e and writes the ledger before the staging it counts starts,
// so a crash between the two over-counts rather than leaving a session
// uncounted. A write that fails leaves the ledger as it was and returns a
// *LedgerWriteError.
func (l *Ledger) Reserve(e LedgerEntry) error {
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil {
		return fmt.Errorf("reserving a ledger entry: time %q is not an RFC 3339 time", e.At)
	}
	l.entries = append(l.entries, e)
	l.times = append(l.times, at)
	if err := l.save(); err != nil {
		l.entries = l.entries[:len(l.entries)-1]
		l.times = l.times[:len(l.times)-1]
		return err
	}
	return nil
}

// Release removes the last entry equal to e, for a staging whose launch
// failed, and writes the ledger. An entry that isn't there is no error.
func (l *Ledger) Release(e LedgerEntry) error {
	for i := len(l.entries) - 1; i >= 0; i-- {
		if l.entries[i] != e {
			continue
		}
		entries := append(append([]LedgerEntry{}, l.entries[:i]...), l.entries[i+1:]...)
		times := append(append([]time.Time{}, l.times[:i]...), l.times[i+1:]...)
		prevEntries, prevTimes := l.entries, l.times
		l.entries, l.times = entries, times
		if err := l.save(); err != nil {
			l.entries, l.times = prevEntries, prevTimes
			return err
		}
		return nil
	}
	return nil
}

// Close releases the ledger lock. It is safe to call more than once.
func (l *Ledger) Close() {
	if l.release != nil {
		l.release()
		l.release = nil
	}
}

// save writes the counted entries atomically: a 0600 temp file beside the
// ledger, synced and renamed over it.
func (l *Ledger) save() error {
	entries := l.entries
	if entries == nil {
		entries = []LedgerEntry{}
	}
	data, err := json.MarshalIndent(ledgerFile{Entries: entries}, "", "  ")
	if err != nil {
		return &LedgerWriteError{Path: l.path, Err: err}
	}
	data = append(data, '\n')
	if err := writeFileAtomic(l.path, data); err != nil {
		return &LedgerWriteError{Path: l.path, Err: err}
	}
	return nil
}

// writeFileAtomic writes data to path through a 0600 temp file in path's
// directory, synced and renamed over path.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+strings.TrimSuffix(filepath.Base(path), ".json")+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	committed = true
	return nil
}
