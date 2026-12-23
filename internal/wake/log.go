package wake

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// LogSchema is the schema each wake log line carries.
const LogSchema = "niwa.wake.log/v1"

// The events a wake log line names. unknown is a session the pass didn't
// wake while a checks item of its wait couldn't be read; its reason is one
// of the words in internal/clidoc's WakeUnknownReasons. Later steps add
// skipped and pass-gap.
const (
	EventUnknown         = "unknown"
	EventHeld            = "held"
	EventDelivered       = "delivered"
	EventSentUnconfirmed = "sent-unconfirmed"
	EventRefused         = "refused"
	EventOutcomeLost     = "outcome-lost"
	EventCantTell        = "cant-tell"
	// EventDeferred is a due wake the pass didn't send because it had sent
	// as many as one pass sends; the next pass sends it first.
	EventDeferred = "deferred"
	// EventAlerted is one try of an alert to a person: its reason is the
	// alert's kind (outcome-lost, wake-limit or running-overdue), and its
	// outcome is sent, or the fault the try ended with. It never names the
	// route's URL or token.
	EventAlerted = "alerted"
)

// logLockWait bounds the wait for the log's lock. A line whose lock isn't
// taken in time is lost, never a wake.
const logLockWait = 2 * time.Second

// maxLogLine bounds one line a reader takes.
const maxLogLine = 64 << 10

// Entry is one wake log line.
type Entry struct {
	Schema    string    `json:"schema"`
	At        time.Time `json:"at"`
	Event     string    `json:"event"`
	WaitID    string    `json:"wait_id,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Met       []string  `json:"met,omitempty"`
	Outcome   string    `json:"outcome,omitempty"`
	// StoppedLive and CutShort are the record's: the wake stopped the
	// session live, and the stop cut a turn short.
	StoppedLive bool `json:"stopped_live,omitempty"`
	CutShort    bool `json:"cut_short,omitempty"`
}

// LogPath is the wake log, ~/.niwa/wake/log.jsonl.
func LogPath(home string) string { return filepath.Join(hostdir.WakeDir(home), "log.jsonl") }

// logLockPath is the log's leaf lock, beside it.
func logLockPath(home string) string { return filepath.Join(hostdir.WakeDir(home), "log.lock") }

// AppendLog appends e to home's wake log as one line, under the log's own
// lock, held only for the append. The file is 0600, opened for append
// without following a symlink.
func AppendLog(home string, e Entry) error {
	_, err := appendLog(home, e, false)
	return err
}

// AppendLogChanged appends e as AppendLog does, unless the last line logged
// for e's session has the same wait id and reason, so a refusal or hold met
// again on every pass is written once. The last line is read under the log's
// lock, with the append. It reports whether the line was written.
func AppendLogChanged(home string, e Entry) (bool, error) {
	return appendLog(home, e, true)
}

// logMu keeps this process's appends one at a time where the file lock
// can't: a host whose files can't be locked, where the pass's concurrent
// deliveries would otherwise read the last line and append around each other.
var logMu sync.Mutex

func appendLog(home string, e Entry, onlyChanged bool) (bool, error) {
	logMu.Lock()
	defer logMu.Unlock()
	e.Schema = LogSchema
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC()
	data, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	if err := ensureTree(home); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), logLockWait)
	defer cancel()
	release, err := filelock.WaitFileLock(ctx, logLockPath(home), "niwa wake", logLockWait)
	if err != nil && !errors.Is(err, filelock.ErrLockUnsupported) {
		return false, fmt.Errorf("taking the wake log's lock: %w", err)
	}
	if release != nil {
		defer release()
	}
	if onlyChanged {
		last, found, err := lastForSession(home, e.SessionID)
		if err != nil {
			return false, err
		}
		if found && last.WaitID == e.WaitID && last.Reason == e.Reason {
			return false, nil
		}
	}
	f, err := os.OpenFile(LogPath(home), os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return false, fmt.Errorf("opening the wake log: %w", err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("the wake log isn't a regular file")
	}
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, fmt.Errorf("appending to the wake log: %w", err)
	}
	return true, nil
}

// lastForSession is the last line the log holds for sessionID, and whether
// it holds one.
func lastForSession(home, sessionID string) (Entry, bool, error) {
	entries, err := ReadLog(home)
	if err != nil {
		return Entry{}, false, err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].SessionID == sessionID {
			return entries[i], true, nil
		}
	}
	return Entry{}, false, nil
}

// ReadLog reads home's wake log, taking no lock. A line that doesn't parse or
// carries another schema is skipped, so a torn last line is read past. A
// missing log reads as no lines.
func ReadLog(home string) ([]Entry, error) {
	path := LogPath(home)
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening the wake log: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the wake log isn't a regular file")
	}
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), maxLogLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(line, &e) != nil || e.Schema != LogSchema {
			continue
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("reading the wake log: %w", err)
	}
	return out, nil
}
