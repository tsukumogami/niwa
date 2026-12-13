package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The alert store keeps each open wait's AlertState in
// ~/.niwa/observer/alert/<session id>.json, one private file per session,
// so a watcher that restarts mid-wait neither repeats a first alert nor
// drops a cleared message it owes. It holds the wait's identity, times and
// counts only: nothing the session wrote, no label, no command and no route.

// AlertStateSchema names the alert store's file format.
const AlertStateSchema = "niwa.observe.alert-state/v1"

// alertStateMax bounds one store file; a real one is a few hundred bytes.
const alertStateMax = 4 << 10

const alertStateSuffix = ".json"

// alertStatePath is the store file for sessionID, which must be a bare name.
func alertStatePath(home, sessionID string) (string, error) {
	if !runner.BareName(sessionID) {
		return "", fmt.Errorf("session id %q is not a bare name", sessionID)
	}
	return filepath.Join(hostdir.ObserverAlertDir(home), sessionID+alertStateSuffix), nil
}

// ReadAlertStates reads every state in the store. A store not made yet holds
// none. A file that isn't a private regular file of the user's, is too
// large, doesn't parse, carries another schema or class, or is named for no
// bare session id, is skipped and returned as an error; the rest are read.
func ReadAlertStates(home string) (map[string]AlertState, []error) {
	dir := hostdir.ObserverAlertDir(home)
	states := map[string]AlertState{}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return states, nil
	}
	if err := hostdir.CheckPrivateDir(dir); err != nil {
		return states, []error{err}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return states, []error{fmt.Errorf("listing the alert store: %w", err)}
	}
	var bad []error
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, alertStateSuffix) {
			continue
		}
		id := strings.TrimSuffix(name, alertStateSuffix)
		st, err := readAlertState(home, id)
		if err != nil {
			bad = append(bad, fmt.Errorf("skipping %q: %w", name, err))
			continue
		}
		states[id] = st
	}
	return states, bad
}

// readAlertState reads one session's state, strictly.
func readAlertState(home, sessionID string) (AlertState, error) {
	path, err := alertStatePath(home, sessionID)
	if err != nil {
		return AlertState{}, err
	}
	data, err := readPrivateFile(path, alertStateMax)
	if err != nil {
		return AlertState{}, err
	}
	var st AlertState
	if err := json.Unmarshal(data, &st); err != nil {
		return AlertState{}, errors.New("it doesn't parse")
	}
	switch {
	case st.Schema != AlertStateSchema:
		return AlertState{}, fmt.Errorf("it has schema %q, want %q", st.Schema, AlertStateSchema)
	case !waitClass(st.Class):
		return AlertState{}, errors.New("it names no wait class")
	case st.CallID != "" && (!runner.BareName(st.CallID) || len(st.CallID) > maxCallIDLen):
		return AlertState{}, errors.New("its call id is not a bare name")
	case st.Repeats < 0 || st.Repeats > AlertRepeats:
		return AlertState{}, errors.New("its repeat count is out of range")
	}
	return st, nil
}

// WriteAlertState writes sessionID's state: the store directory 0700 and the
// file 0600, written beside its final name and renamed into place.
func WriteAlertState(home, sessionID string, st AlertState) error {
	path, err := alertStatePath(home, sessionID)
	if err != nil {
		return err
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return err
	}
	st.Schema = AlertStateSchema
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writePrivateFile(hostdir.ObserverAlertDir(home), path, append(data, '\n'))
}

// RemoveAlertState removes sessionID's state; one that is already gone is
// no error.
func RemoveAlertState(home, sessionID string) error {
	path, err := alertStatePath(home, sessionID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
