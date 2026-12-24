package wake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// RecordSchema is the schema a wake record carries.
const RecordSchema = "niwa.wake.record/v1"

// maxRecord bounds a record read. A real one is well under a kilobyte.
const maxRecord = 16 << 10

// The states a wake record holds. A wake that is due while the switch is off
// is held. A wake is claimed just before its turn is sent and settles as
// delivered or sent-unconfirmed after it. A claim found by a later run, which
// holds the instance lock the claimer held, was left by a claimer that died
// before it settled: it becomes spent, and no wake is sent for its wait.
const (
	StateHeld            = "held"
	StateClaimed         = "claimed"
	StateDelivered       = "delivered"
	StateSentUnconfirmed = "sent-unconfirmed"
	StateSpent           = "spent"
)

// Settled reports whether state ends its wait's one wake: delivered,
// sent-unconfirmed or spent.
func Settled(state string) bool {
	return state == StateDelivered || state == StateSentUnconfirmed || state == StateSpent
}

// Woken reports whether state says a wake for its wait was claimed or
// settled, so no second one may be sent: claimed, or Settled.
func Woken(state string) bool {
	return state == StateClaimed || Settled(state)
}

// Record is one session's wake record: the wake state of its current wait.
// It is keyed by the session's launch id, so a resume under a new running id
// keeps the same file.
type Record struct {
	Schema           string     `json:"schema"`
	SessionID        string     `json:"session_id"`
	WaitID           string     `json:"wait_id"`
	RunningSessionID string     `json:"running_session_id"`
	Instance         string     `json:"instance"`
	State            string     `json:"state"`
	Reason           string     `json:"reason,omitempty"`
	Met              []string   `json:"met,omitempty"`
	HeldSince        *time.Time `json:"held_since,omitempty"`
	ClaimedAt        *time.Time `json:"claimed_at,omitempty"`
	SettledAt        *time.Time `json:"settled_at,omitempty"`
	// Wakes is how many wakes the session has had since a person last typed
	// in it, and WakesSince when that count began: the first wake it counts,
	// or the person's turn it started again at. Every record written for the
	// session carries both forward, across wait ids; a delivered, a
	// sent-unconfirmed and a spent wake each add one.
	Wakes      int        `json:"wakes,omitempty"`
	WakesSince *time.Time `json:"wakes_since,omitempty"`
	// QuietUntil is when a wake held for a person's recent turn, or an entry
	// that may be one (quiet-period), may next be sent. Only such a hold sets
	// it.
	QuietUntil *time.Time `json:"quiet_until,omitempty"`
	// Task is the label of the task item that keeps a live session from
	// being stopped (own-task), as the waits document printed it. Only such
	// a hold sets it; it is display text from the workspace's command.
	Task string `json:"task,omitempty"`
	// AttachRead is what niwa read when it couldn't tell whether a terminal
	// is attached to a live session it would have stopped (attach-unknown
	// and attach-unknown-overdue), in niwa's own fixed words. Only such a
	// hold sets it.
	AttachRead string `json:"attach_read,omitempty"`
	// StoppedLive says the wake stopped the session while it was live and
	// idle, so a turn that wasn't confirmed left a session niwa stopped.
	// CutShort says a message reached the session between the last read and
	// the stop, so the stop cut that message's turn short.
	StoppedLive bool `json:"stopped_live,omitempty"`
	CutShort    bool `json:"cut_short,omitempty"`
	// TurnSaved says Claude Code refused to start the session again after
	// the stop and saved its turn for the session's next start, so the turn
	// must never be sent again. BlockFailed says the stops block couldn't be
	// written after a stop whose turn wasn't confirmed, so a later pass may
	// stop running sessions again; the alert says so.
	TurnSaved   bool `json:"turn_saved,omitempty"`
	BlockFailed bool `json:"block_failed,omitempty"`
}

// AddWake is the count after one more wake at now: Wakes plus one, and
// WakesSince set to now when no count had begun.
func (r *Record) AddWake(now time.Time) {
	r.Wakes++
	if r.WakesSince == nil {
		at := now.UTC()
		r.WakesSince = &at
	}
}

// Since is when the record's state began: when it settled, else when it was
// claimed, else when it was first held. It is nil when none is set.
func (r Record) Since() *time.Time {
	switch {
	case r.SettledAt != nil:
		return r.SettledAt
	case r.ClaimedAt != nil:
		return r.ClaimedAt
	}
	return r.HeldSince
}

// sessionIDPattern is niwa's session-id grammar, checked before an id names a
// file.
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)

// SessionsDir is the directory of wake records, ~/.niwa/wake/sessions.
func SessionsDir(home string) string {
	return filepath.Join(hostdir.WakeDir(home), "sessions")
}

// RecordPath is sessionID's wake record. It refuses an id that isn't one
// niwa's grammar allows, so no id names a path outside the directory.
func RecordPath(home, sessionID string) (string, error) {
	if !sessionIDPattern.MatchString(sessionID) {
		return "", fmt.Errorf("session id %q isn't one niwa names a wake record by", sessionID)
	}
	return filepath.Join(SessionsDir(home), sessionID+".json"), nil
}

// InstanceLock is proof that the caller holds a session's instance lock. Only
// the wake's retask hooks, which run under the lock retask takes, build one
// (a test in internal/cli checks no other code does), and every record write
// takes it: the pass itself never writes a record.
type InstanceLock struct {
	instance string
}

// HeldInstanceLock is the proof for instance's lock. Call it only from code
// that runs while the lock is held.
func HeldInstanceLock(instance string) InstanceLock { return InstanceLock{instance: instance} }

// WriteRecord writes r as its session's record, under lock, which must be the
// lock of the record's instance. The file is 0600 in a 0700 directory,
// written beside its final name and renamed into place.
func WriteRecord(home string, lock InstanceLock, r Record) error {
	if lock.instance == "" || lock.instance != r.Instance {
		return errors.New("a wake record is written only under its instance's lock")
	}
	path, err := RecordPath(home, r.SessionID)
	if err != nil {
		return err
	}
	r.Schema = RecordSchema
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := ensureTree(home); err != nil {
		return err
	}
	return writePrivateFile(SessionsDir(home), path, data)
}

// RemoveRecord removes sessionID's record, under lock. One already gone is no
// error.
func RemoveRecord(home string, lock InstanceLock, sessionID string) error {
	if lock.instance == "" {
		return errors.New("a wake record is removed only under its instance's lock")
	}
	path, err := RecordPath(home, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the wake record of session %s: %w", sessionID, err)
	}
	return nil
}

// ReadRecord reads sessionID's record strictly. A session with none returns
// an error that satisfies errors.Is(err, os.ErrNotExist). A record that isn't
// a private regular file of the user's, is over the size cap, doesn't parse,
// carries another schema or names another session is an error.
func ReadRecord(home, sessionID string) (Record, error) {
	path, err := RecordPath(home, sessionID)
	if err != nil {
		return Record{}, err
	}
	if _, err := os.Lstat(path); err != nil {
		return Record{}, err
	}
	if err := hostdir.CheckPrivateDir(SessionsDir(home)); err != nil {
		return Record{}, err
	}
	data, err := readPrivateFile(path, maxRecord)
	if err != nil {
		return Record{}, fmt.Errorf("the wake record %s: %w", path, err)
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, fmt.Errorf("the wake record %s doesn't parse", path)
	}
	switch {
	case r.Schema != RecordSchema:
		return Record{}, fmt.Errorf("the wake record %s has schema %q, want %q", path, r.Schema, RecordSchema)
	case r.SessionID != sessionID:
		return Record{}, fmt.Errorf("the wake record %s names another session", path)
	case !ValidWaitID(r.WaitID):
		return Record{}, fmt.Errorf("the wake record %s has no usable wait id", path)
	}
	return r, nil
}

// ensureTree makes ~/.niwa and the wake tree private directories: the wake
// directory, its records and its alert marks.
func ensureTree(home string) error {
	if home == "" {
		return errors.New("no home directory to keep the wake pass's files in")
	}
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Join(home, ".niwa"), err)
	}
	if err := hostdir.EnsurePrivateDir(hostdir.WakeDir(home)); err != nil {
		return err
	}
	if err := hostdir.EnsurePrivateDir(SessionsDir(home)); err != nil {
		return err
	}
	return hostdir.EnsurePrivateDir(AlertsDir(home))
}

// writePrivateFile writes data to path, a file in dir: 0600, written beside
// its final name and renamed into place so a reader never sees half a file.
func writePrivateFile(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	werr := tmp.Chmod(0o600)
	if werr == nil {
		_, werr = tmp.Write(append(data, '\n'))
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmpPath, path)
	}
	if werr != nil {
		_ = os.Remove(tmpPath)
		return werr
	}
	return nil
}

// readPrivateFile reads path, which must be a regular file the user owns that
// no one else can reach, no larger than max, opened without following a
// symlink and without blocking.
func readPrivateFile(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening it (only a regular file is read, never through a symlink): %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspecting it: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("it is not a regular file (mode %s)", info.Mode().Type())
	}
	if !hostdir.OwnedByUser(info) {
		return nil, errors.New("it is not owned by the current user")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("it has mode %04o, which others can reach; want 0600", perm)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, fmt.Errorf("reading it: %w", err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("it is larger than %d bytes", max)
	}
	return data, nil
}
