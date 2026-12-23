package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The host's acts live beside the sessions' state files, in
// ~/.niwa/observer/unstick/host.json: the times of the acts the host began in
// the last HostWindow, across every session, which the host limit reads. The
// pass is its only writer.

// UnstickHostSchema is the schema the host file carries.
const UnstickHostSchema = "niwa.observe.unstick-host/v1"

// unstickHostName is the host file's name in the store, without its
// extension; no session's state file may take it.
const unstickHostName = "host"

// UnstickHost is the host's kept act history.
type UnstickHost struct {
	Schema  string      `json:"schema"`
	Acts    []time.Time `json:"acts"`
	Updated time.Time   `json:"updated"`
}

// unstickHostPath is the host file for home.
func unstickHostPath(home string) string {
	return filepath.Join(UnstickDir(home), unstickHostName+".json")
}

// ReadUnstickHost reads the host's act history. No file, or a store not made
// yet, is no history: no acts and no error. A file that isn't a private
// regular file of the user's, is too large, doesn't parse or carries another
// schema is an error, and the caller treats the history as unreadable.
func ReadUnstickHost(home string) (UnstickHost, error) {
	path := unstickHostPath(home)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return UnstickHost{Schema: UnstickHostSchema}, nil
	}
	if err := hostdir.CheckPrivateDir(UnstickDir(home)); err != nil {
		return UnstickHost{}, err
	}
	data, err := readPrivateFile(path, unstickMax)
	if err != nil {
		return UnstickHost{}, fmt.Errorf("the host's unstick history %s: %w", path, err)
	}
	var h UnstickHost
	if err := json.Unmarshal(data, &h); err != nil {
		return UnstickHost{}, fmt.Errorf("the host's unstick history %s doesn't parse", path)
	}
	if h.Schema != UnstickHostSchema {
		return UnstickHost{}, fmt.Errorf("the host's unstick history %s has schema %q, want %q", path, h.Schema, UnstickHostSchema)
	}
	return h, nil
}

// WriteUnstickHost writes the host's act history as of now, private and by
// rename like a session's state, dropping acts HostWindow or more before now.
func WriteUnstickHost(home string, h UnstickHost, now time.Time) error {
	h.Schema = UnstickHostSchema
	h.Updated = now.UTC()
	h.Acts = keepWithin(h.Acts, h.Updated, HostWindow)
	if h.Acts == nil {
		h.Acts = []time.Time{}
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := writeUnstickFile(home, unstickHostPath(home), data); err != nil {
		return fmt.Errorf("writing the host's unstick history: %w", err)
	}
	return nil
}
