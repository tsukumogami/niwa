package wake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The wake's alert marks: what the pass sent a person about each session,
// so an alert goes out once per session, kind and key and is never sent
// again. They live in one small file per session under ~/.niwa/wake/alerts/,
// apart from the session watcher's alert store, and only the pass writes
// them, while it holds the pass lock.

// AlertMarksSchema is the schema an alert marks file carries.
const AlertMarksSchema = "niwa.wake.alerts/v1"

// maxAlertMarks bounds an alert marks read. A real file holds at most one
// mark per kind and is well under a kilobyte.
const maxAlertMarks = 16 << 10

// maxAlertKey bounds a mark's key: a wait id or an RFC 3339 time.
const maxAlertKey = 128

// The states an alert mark holds. sent is an alert the route accepted;
// failed one that won't be tried again, with the fault that ended it; retry
// one a later pass tries again, with the fault of its last try.
const (
	AlertSent   = "sent"
	AlertFailed = "failed"
	AlertRetry  = "retry"
)

// AlertTries is how many tries in all an alert gets when its sends end
// unreachable or timed out.
const AlertTries = 3

// alertKindPattern is the grammar of a mark's kind: one of the wake hold
// reason words an alert follows.
var alertKindPattern = regexp.MustCompile(`^[a-z][a-z-]{0,31}$`)

// AlertMark is one alert's mark: the key it was sent for (a wait id, or for
// the wake limit the time the count began), its state, how many tries were
// made, the fault of the last try that failed, and when the last try was.
type AlertMark struct {
	Key   string    `json:"key"`
	State string    `json:"state"`
	Tries int       `json:"tries"`
	Fault string    `json:"fault,omitempty"`
	At    time.Time `json:"at"`
}

// AlertMarks is one session's alert marks, by kind. A kind holds one mark: a
// mark for a new key replaces the one for the old.
type AlertMarks struct {
	Schema    string               `json:"schema"`
	SessionID string               `json:"session_id"`
	Marks     map[string]AlertMark `json:"marks"`
}

// AlertsDir is the directory of alert marks, ~/.niwa/wake/alerts.
func AlertsDir(home string) string { return filepath.Join(hostdir.WakeDir(home), "alerts") }

// AlertMarksPath is sessionID's alert marks file. It refuses an id that
// isn't one niwa's grammar allows.
func AlertMarksPath(home, sessionID string) (string, error) {
	if !sessionIDPattern.MatchString(sessionID) {
		return "", fmt.Errorf("session id %q isn't one niwa names an alert mark by", sessionID)
	}
	return filepath.Join(AlertsDir(home), sessionID+".json"), nil
}

// PassLock is proof that the caller holds the host's pass lock. Only the
// wake pass, once it has taken the lock, builds one (a test in internal/cli
// checks no other code does), and every alert mark write takes it.
type PassLock struct {
	home string
}

// HeldPassLock is the proof for home's pass lock. Call it only from code
// that runs while the lock is held.
func HeldPassLock(home string) PassLock { return PassLock{home: home} }

// WriteAlertMarks writes m as its session's alert marks, under lock, which
// must be home's pass lock. The file is 0600 in a 0700 directory, written
// beside its final name and renamed into place.
func WriteAlertMarks(home string, lock PassLock, m AlertMarks) error {
	if lock.home == "" || lock.home != home {
		return errors.New("alert marks are written only under the pass lock")
	}
	path, err := AlertMarksPath(home, m.SessionID)
	if err != nil {
		return err
	}
	m.Schema = AlertMarksSchema
	if m.Marks == nil {
		m.Marks = map[string]AlertMark{}
	}
	if err := checkAlertMarks(m); err != nil {
		return fmt.Errorf("not writing the alert marks: %w", err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > maxAlertMarks {
		return fmt.Errorf("not writing the alert marks: they are larger than %d bytes", maxAlertMarks)
	}
	if err := ensureTree(home); err != nil {
		return err
	}
	return writePrivateFile(AlertsDir(home), path, data)
}

// ReadAlertMarks reads sessionID's alert marks strictly. A session with none
// returns an error that satisfies errors.Is(err, os.ErrNotExist). A file
// that isn't a private regular file of the user's, is over the size cap,
// doesn't parse, carries another schema, names another session, or holds a
// mark with an unknown state, a bad kind or a bad key is an error.
func ReadAlertMarks(home, sessionID string) (AlertMarks, error) {
	path, err := AlertMarksPath(home, sessionID)
	if err != nil {
		return AlertMarks{}, err
	}
	if _, err := os.Lstat(path); err != nil {
		return AlertMarks{}, err
	}
	if err := hostdir.CheckPrivateDir(AlertsDir(home)); err != nil {
		return AlertMarks{}, err
	}
	data, err := readPrivateFile(path, maxAlertMarks)
	if err != nil {
		return AlertMarks{}, fmt.Errorf("the alert marks %s: %w", path, err)
	}
	var m AlertMarks
	if err := json.Unmarshal(data, &m); err != nil {
		return AlertMarks{}, fmt.Errorf("the alert marks %s don't parse", path)
	}
	switch {
	case m.Schema != AlertMarksSchema:
		return AlertMarks{}, fmt.Errorf("the alert marks %s have schema %q, want %q", path, m.Schema, AlertMarksSchema)
	case m.SessionID != sessionID:
		return AlertMarks{}, fmt.Errorf("the alert marks %s name another session", path)
	}
	if err := checkAlertMarks(m); err != nil {
		return AlertMarks{}, fmt.Errorf("the alert marks %s: %w", path, err)
	}
	if m.Marks == nil {
		m.Marks = map[string]AlertMark{}
	}
	return m, nil
}

// checkAlertMarks refuses a mark with a kind outside the grammar, an empty or
// overlong key, an unknown state, a try count out of range, or no time.
func checkAlertMarks(m AlertMarks) error {
	for kind, mk := range m.Marks {
		switch {
		case !alertKindPattern.MatchString(kind):
			return fmt.Errorf("a mark has kind %q, which isn't an alert kind", kind)
		case mk.Key == "" || len(mk.Key) > maxAlertKey:
			return fmt.Errorf("the %s mark has no usable key", kind)
		case mk.State != AlertSent && mk.State != AlertFailed && mk.State != AlertRetry:
			return fmt.Errorf("the %s mark has state %q, want sent, failed or retry", kind, mk.State)
		case mk.Tries < 0 || mk.Tries > AlertTries:
			return fmt.Errorf("the %s mark has %d tries, want 0 to %d", kind, mk.Tries, AlertTries)
		case mk.At.IsZero():
			return fmt.Errorf("the %s mark has no time", kind)
		}
	}
	return nil
}
