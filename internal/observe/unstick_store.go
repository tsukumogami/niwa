package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The unstick store keeps, per watched session, what the observer has to
// remember across its own restarts to decide about a dialog: which dialog the
// session stands on and since when, and its attempt count. One private file
// per session lives at ~/.niwa/observer/unstick/<session id>.json, beside the
// record. The pass is its only writer.

// UnstickSchema is the schema every unstick state file carries.
const UnstickSchema = "niwa.observe.unstick/v1"

// unstickDirName is the store's directory under the observer directory.
const unstickDirName = "unstick"

// unstickMax bounds a state file read. A real one is a few hundred bytes.
const unstickMax = 64 << 10

// UnstickState is one session's kept state. Class is the dialog the session
// stands on and FirstSeen the time of the first pass that classed it there;
// both are empty when it stands on none. Attempts is how many delivered wakes
// count against the session.
type UnstickState struct {
	Schema    string    `json:"schema"`
	Class     Class     `json:"class,omitempty"`
	FirstSeen time.Time `json:"first_seen,omitzero"`
	Attempts  int       `json:"attempts"`
	Updated   time.Time `json:"updated"`
}

// UnstickDir is the store's directory for home.
func UnstickDir(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), unstickDirName)
}

// unstickPath is the state file for sessionID, refused for an id that isn't a
// bare name so the path can't leave the store.
func unstickPath(home, sessionID string) (string, error) {
	if !runner.BareName(sessionID) {
		return "", fmt.Errorf("session id %q is not a bare name", sessionID)
	}
	return filepath.Join(UnstickDir(home), sessionID+".json"), nil
}

// ReadUnstickState reads sessionID's kept state. A session with no file, or a
// store not made yet, has no history: a zero state and no error. A file that
// isn't a private regular file of the user's, is too large, doesn't parse or
// carries another schema is an error, and the caller treats the state as
// unreadable.
func ReadUnstickState(home, sessionID string) (UnstickState, error) {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return UnstickState{}, err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return UnstickState{Schema: UnstickSchema}, nil
	}
	if err := hostdir.CheckPrivateDir(UnstickDir(home)); err != nil {
		return UnstickState{}, err
	}
	data, err := readPrivateFile(path, unstickMax)
	if err != nil {
		return UnstickState{}, fmt.Errorf("the unstick state %s: %w", path, err)
	}
	var st UnstickState
	if err := json.Unmarshal(data, &st); err != nil {
		return UnstickState{}, fmt.Errorf("the unstick state %s doesn't parse", path)
	}
	if st.Schema != UnstickSchema {
		return UnstickState{}, fmt.Errorf("the unstick state %s has schema %q, want %q", path, st.Schema, UnstickSchema)
	}
	if st.Attempts < 0 {
		return UnstickState{}, fmt.Errorf("the unstick state %s has a negative attempt count", path)
	}
	return st, nil
}

// WriteUnstickState writes sessionID's state, made private first: the store
// directory 0700 and the file 0600, written beside its final name and renamed
// into place so a reader never sees half a file.
func WriteUnstickState(home, sessionID string, st UnstickState) error {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return err
	}
	dir := UnstickDir(home)
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		return err
	}
	st.Schema = UnstickSchema
	st.FirstSeen = st.FirstSeen.UTC()
	st.Updated = st.Updated.UTC()
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+sessionID+".tmp-*")
	if err != nil {
		return fmt.Errorf("writing the unstick state of session %s: %w", sessionID, err)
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
		return fmt.Errorf("writing the unstick state of session %s: %w", sessionID, werr)
	}
	return nil
}

// RemoveUnstickState removes sessionID's state; one already gone is no error.
func RemoveUnstickState(home, sessionID string) error {
	path, err := unstickPath(home, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the unstick state of session %s: %w", sessionID, err)
	}
	return nil
}

// onDialog is the state after a pass classes the session as standing on
// class at now: the same dialog keeps its first-seen time, and a new one, or
// one the state has no time for, starts it at now.
func (st UnstickState) onDialog(class Class, now time.Time) UnstickState {
	if st.Class != class || st.FirstSeen.IsZero() {
		st.Class = class
		st.FirstSeen = now
	}
	st.Updated = now
	return st
}

// offDialog is the state after a pass classes the session as standing on no
// dialog: the dialog and its time are dropped, so the next one counts from
// its own first pass. changed is false when there was nothing to drop.
func (st UnstickState) offDialog(now time.Time) (UnstickState, bool) {
	if st.Class == "" && st.FirstSeen.IsZero() {
		return st, false
	}
	st.Class = ""
	st.FirstSeen = time.Time{}
	st.Updated = now
	return st, true
}
