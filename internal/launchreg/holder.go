package launchreg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// HolderDirName is the directory of the launch store that keeps a record of
// each session a program that hosts Claude Code registered: which program
// holds it, and in which instance. The held directory beside it is about
// waking sessions and isn't related.
const HolderDirName = "holders"

// HolderSchema is the schema every holder record carries.
const HolderSchema = "niwa.holder/v1"

const maxHolderBytes = 64 << 10

// HolderRecord says which program holds a session. The session runs as the
// same person and could write one, so it says who to ask and proves nothing.
type HolderRecord struct {
	Schema     string `json:"schema"`
	Program    string `json:"program"`
	CopyID     string `json:"copy_id"`
	SessionID  string `json:"session_id"`
	DispatchID string `json:"dispatch_id"`
	// Instance is the instance's absolute path.
	Instance string `json:"instance"`
	// PluginDirs are the program's own plugin folders. No other record has them.
	PluginDirs []string `json:"plugin_dirs,omitempty"`
	// PreparedAt is when the wait of an unregistered instance began.
	PreparedAt time.Time `json:"prepared_at"`
	// RegisteredAt is absent until registering finished.
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	// ReleasedAt is when the program ended its hold, absent until it does.
	ReleasedAt *time.Time `json:"released_at,omitempty"`
}

// Finished reports whether the registration the record is of went all the way.
func (h HolderRecord) Finished() bool { return h.RegisteredAt != nil }

// Released reports whether the program ended its hold. The library then never
// starts the session again. Nothing removes the record of a finished
// registration, so it outlives the instance, and its id can't be registered
// again.
func (h HolderRecord) Released() bool { return h.ReleasedAt != nil }

// HolderPath is the path of the holder record of a session.
func HolderPath(root, sessionID string) string {
	return filepath.Join(workspace.LaunchDir(root), HolderDirName, sessionID+".json")
}

// ReadHolder reads the holder record of a session. One that isn't there is an
// error that wraps fs.ErrNotExist. Fields this niwa doesn't know are ignored.
func ReadHolder(root, sessionID string) (HolderRecord, error) {
	if !workspace.ValidSessionID(sessionID) {
		return HolderRecord{}, errors.New("not a session id")
	}
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return HolderRecord{}, err
	}
	data, err := workspace.ReadStoreFile(HolderPath(root, sessionID), maxHolderBytes)
	if err != nil {
		return HolderRecord{}, err
	}
	var h HolderRecord
	if err := json.Unmarshal(data, &h); err != nil {
		return HolderRecord{}, fmt.Errorf("reading %s: %w", HolderPath(root, sessionID), err)
	}
	if h.Schema != HolderSchema || h.SessionID != sessionID || !filepath.IsAbs(h.Instance) {
		return HolderRecord{}, fmt.Errorf("%s isn't a holder record of its session", HolderPath(root, sessionID))
	}
	return h, nil
}

// ListHolders reads every holder record of a workspace. unread are the errors
// of those that couldn't be read, and err is the directory's own.
func ListHolders(root string) (holders []HolderRecord, unread []error, err error) {
	if err := workspace.CheckStoreDirs(root, HolderDirName); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(filepath.Join(workspace.LaunchDir(root), HolderDirName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue // a write's temporary file
		}
		h, err := ReadHolder(root, id)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			unread = append(unread, err)
			continue
		}
		holders = append(holders, h)
	}
	return holders, unread, nil
}

// createHolder writes the unfinished record of a new registration. It fails
// with fs.ErrExist when the session has one, so of two registrations of one
// session only one goes on. The record appears whole or not at all.
func createHolder(root string, h HolderRecord) error {
	data, err := encodeHolder(h)
	if err != nil {
		return err
	}
	path := HolderPath(root, h.SessionID)
	draft := path + "." + h.DispatchID + ".tmp"
	if err := workspace.WriteStoreFile(draft, data); err != nil {
		return err
	}
	defer os.Remove(draft)
	return os.Link(draft, path)
}

func replaceHolder(root string, h HolderRecord) error {
	data, err := encodeHolder(h)
	if err != nil {
		return err
	}
	return workspace.WriteStoreFile(HolderPath(root, h.SessionID), data)
}

func encodeHolder(h HolderRecord) ([]byte, error) {
	h.Schema = HolderSchema
	data, err := json.MarshalIndent(h, "", "  ")
	return append(data, '\n'), err
}

func removeHolder(root, sessionID string) error {
	return removeFile(HolderPath(root, sessionID))
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
