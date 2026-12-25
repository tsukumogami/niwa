package launchreg

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchSettingsName is the settings file of a launch composed for a program,
// in the instance's .niwa. The removal rules know it as one of niwa's own.
const launchSettingsName = "launch-settings.json"

// RegisteredLaunch reads the launch record of a session whose registration
// finished, and refuses when the instance is gone or half removed, or the
// records don't agree.
func RegisteredLaunch(root, instance, sessionID, dispatchID string) (workspace.LaunchRecord, error) {
	if err := whole(instance); err != nil {
		return workspace.LaunchRecord{}, err
	}
	h, err := ReadHolder(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return workspace.LaunchRecord{}, notRegistered(sessionID)
	case err != nil:
		return workspace.LaunchRecord{}, err
	case !h.Finished() || h.Instance != instance || h.DispatchID != dispatchID:
		return workspace.LaunchRecord{}, notRegistered(sessionID)
	}
	rec, err := workspace.ReadLaunchRecordStrict(root, dispatchID)
	if err != nil {
		return workspace.LaunchRecord{}, fmt.Errorf("reading the session's launch record: %w", err)
	}
	if rec.SessionID != sessionID || rec.InstanceName != filepath.Base(instance) {
		return workspace.LaunchRecord{}, errors.New("the session's launch record is another session's")
	}
	return rec, nil
}

func notRegistered(sessionID string) error {
	return enginebase.Refuse(clidoc.ReasonSessionNotRegistered, "session %s has no finished registration for this instance", sessionID)
}

// WriteLaunchSettings writes a launch's settings document as a new file only
// its owner can read, and returns its path.
func WriteLaunchSettings(instance, doc string) (string, error) {
	path := filepath.Join(instance, workspace.StateDir, launchSettingsName)
	if err := realOwnDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	if err := workspace.WriteStoreFile(path, []byte(doc)); err != nil {
		return "", fmt.Errorf("writing the launch's settings file: %w", err)
	}
	return path, nil
}
