package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// A watcher runs the niwa binary that started it for as long as it lives,
// which on a host that keeps dispatching can be days, across several niwa
// upgrades. A command from a newer niwa replaces an older watcher (package
// cli does the replacing; this file holds what it reads to decide).
//
// The version file says which niwa the running watcher is: each watcher
// writes it once it holds the lifetime lock, with its pid, and removes it
// before it lets the lock go. A watcher from before the file existed writes
// none; a command that learns such a watcher's version another way writes
// the file for it, so it asks only once. Either way the file counts only
// while its pid is the lock's holder.

// WatcherVersionSchema is the schema the version file carries.
const WatcherVersionSchema = "niwa.observe.watcher-version/v1"

// watcherVersionMax bounds a read of the version file.
const watcherVersionMax = 4 << 10

// The first niwa versions whose watcher can act on a session (an armed host)
// and send alerts (an alert route). A watcher from before one of them
// doesn't do that thing whatever files the host has, so replacing it with a
// newer one would turn it on.
const (
	ActsSinceVersion   = "0.49.0"
	AlertsSinceVersion = "0.53.1"
)

// WatcherVersion is what the version file holds: the watcher's pid and its
// niwa version. Self says the watcher wrote it itself, which only a watcher
// that waits for an act in flight before it stops (finishActs) does; a file
// a command wrote for an older watcher has it false. An empty Version is a
// watcher whose version couldn't be learned, kept so no command asks again,
// and Error says why.
type WatcherVersion struct {
	Schema  string `json:"schema"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
	Self    bool   `json:"self,omitempty"`
	Error   string `json:"error,omitempty"`
}

// WriteWatcherVersion writes the version file v describes.
func WriteWatcherVersion(home string, v WatcherVersion) error {
	v.Schema = WatcherVersionSchema
	v.Version, v.Error = oneLine(v.Version, 64), oneLine(v.Error, 256)
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.ObserverDir(home), hostdir.ObserverVersionPath(home), data); err != nil {
		return fmt.Errorf("writing the watcher's version: %w", err)
	}
	return nil
}

// ReadWatcherVersion reads the version file. ok is false when there is none.
// A file that isn't a private regular file of the user's, is too large,
// doesn't parse or carries another schema is an error.
func ReadWatcherVersion(home string) (WatcherVersion, bool, error) {
	path := hostdir.ObserverVersionPath(home)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return WatcherVersion{}, false, nil
	}
	data, err := readPrivateFile(path, watcherVersionMax)
	if err != nil {
		return WatcherVersion{}, false, fmt.Errorf("the watcher's version file %s: %w", path, err)
	}
	var v WatcherVersion
	if err := json.Unmarshal(data, &v); err != nil || v.Schema != WatcherVersionSchema {
		return WatcherVersion{}, false, fmt.Errorf("the watcher's version file %s doesn't parse", path)
	}
	v.Version, v.Error = oneLine(v.Version, 64), oneLine(v.Error, 256)
	return v, true, nil
}

// removeWatcherVersion removes the version file when pid wrote it, so a
// watcher on its way out never removes its successor's.
func removeWatcherVersion(home string, pid int) {
	if v, ok, err := ReadWatcherVersion(home); err == nil && ok && v.PID == pid {
		_ = removeIfPresent(hostdir.ObserverVersionPath(home))
	}
}

// ActInFlight reports whether the watcher is in the middle of acting on a
// session: some session's unstick state has an act begun whose outcome isn't
// drained yet (in_flight). Every watcher that can act (0.49.0 on) writes that
// before it starts an act. A state file that can't be read counts as an act
// in flight, since it can't be told apart from one; the error names it.
//
// A state whose session has no marker is passed over: an act starts only on a
// watched session, whose marker this version's watcher keeps until the act is
// settled, so such a state is what an ended watcher left, and no watcher will
// ever drain it. An older watcher may remove the marker of a session that ended
// under an act, but it removes the state right after, so there is no in_flight
// to read then either way. A marker that can't be read, or looked for, counts
// as there.
func ActInFlight(home string) (bool, error) {
	ids, err := unstickSessions(home)
	if err != nil {
		return true, err
	}
	for _, id := range ids {
		if unmarked(home, id) {
			continue
		}
		st, err := ReadUnstickState(home, id)
		if err != nil {
			return true, err
		}
		if !st.InFlight.IsZero() {
			return true, nil
		}
	}
	return false, nil
}

// ArmedFileThere reports whether the host's armed marker is there, whatever it holds:
// the file alone is what a newer watcher would act on.
func ArmedFileThere(home string) bool {
	_, err := os.Lstat(ArmedPath(home))
	return err == nil
}

// AlertRouteThere reports whether the alert route file is there, whatever it
// holds.
func AlertRouteThere(home string) bool {
	_, err := os.Lstat(hostdir.ObserverAlertRoutePath(home))
	return err == nil
}
