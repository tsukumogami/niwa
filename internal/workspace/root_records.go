package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// RootRecords is what the config folder of a workspace root records about the
// workspace, all of it read from one and the same folder. Each error belongs to
// the one thing beside it and matches fs.ErrNotExist when that isn't there.
type RootRecords struct {
	// Dir is the folder's path.
	Dir string
	// State is the root's own state, nil with a StateErr.
	State    *InstanceState
	StateErr error
	// Fetched says where the config was fetched from.
	Fetched    Provenance
	FetchedErr error
	// GitErr is nil when the folder has a .git.
	GitErr error
	// configErr is why the workspace config beside them couldn't be looked at.
	configErr error
}

// ReadRootRecords reads the records of the workspace at root. While a refresh
// replaces the folder it waits briefly and reads them again. An error is a folder
// that couldn't be read as a whole: config.ConfigDirUnread reports true for it
// when the folder is missing or still being replaced. A record that couldn't be
// looked for is never taken for one that isn't there.
func ReadRootRecords(root string) (*RootRecords, error) {
	configDir := filepath.Join(root, config.ConfigDir)
	var r *RootRecords
	// The second call runs with the folder's snapshot lock held, so nothing in
	// here may take a lock or read the folder through config.ReadConfigDir,
	// config.Discover or config.Load.
	err := config.ReadConfigDir(configDir, func(dir *os.Root) error {
		r = &RootRecords{Dir: configDir}

		data, err := dir.ReadFile(StateFile)
		r.State, r.StateErr = parseState(data, config.AtPath(err, statePath(root)))

		path := filepath.Join(configDir, ProvenanceFile)
		data, err = readTOMLIn(dir, ProvenanceFile, path)
		r.Fetched, r.FetchedErr = parseProvenance(path, data, config.AtPath(err, path))

		_, err = dir.Lstat(".git")
		r.GitErr = config.AtPath(err, filepath.Join(configDir, ".git"))

		// By its path, since the workspace config may be a link os.Root doesn't
		// follow. Reading another folder's here can only find it missing.
		_, r.configErr = os.Stat(filepath.Join(configDir, config.ConfigFile))
		return nil
	})
	if err != nil {
		return nil, InLayer(LayerWorkspace, fmt.Errorf("%s could not be read: %w", LayerWorkspace, config.PathLast(err)))
	}
	return r, nil
}

func readTOMLIn(dir *os.Root, name, path string) ([]byte, error) {
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return tomlread.ReadFrom(path, f)
}

// StateOrNone is the recorded state, empty for a workspace that has none.
func (r *RootRecords) StateOrNone() (*InstanceState, error) {
	switch {
	case r.StateErr == nil:
		return r.State, nil
	case errors.Is(r.StateErr, fs.ErrNotExist):
		return &InstanceState{}, nil
	}
	return nil, fmt.Errorf("the workspace's state could not be read: %w", config.PathLast(r.StateErr))
}

// Choices is what RecordedChoices returns. The caller has loaded the workspace's
// config, so a state that isn't there beside a config that is gone too isn't a
// workspace without choices: its folder was taken away meanwhile, and that is an
// error.
func (r *RootRecords) Choices() (*InstanceState, error) {
	if errors.Is(r.StateErr, fs.ErrNotExist) && r.configErr != nil {
		return nil, InLayer(LayerWorkspace, fmt.Errorf("the workspace's configuration was there and is not any more: %w", config.PathLast(r.configErr)))
	}
	if r.StateErr != nil && !errors.Is(r.StateErr, fs.ErrNotExist) {
		return nil, InLayer(LayerWorkspace, fmt.Errorf("reading the workspace's state: %w", config.PathLast(r.StateErr)))
	}
	return r.StateOrNone()
}
