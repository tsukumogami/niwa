package launchreg

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchSettingsName is the settings file of a launch composed for a program,
// in the instance's .niwa. The removal rules know it as one of niwa's own.
const launchSettingsName = "launch-settings.json"

// RegisteredLaunch reads the launch record of a session whose registration
// finished, and refuses when the instance is gone or half removed, or the
// records don't agree.
func RegisteredLaunch(root, instance, sessionID, dispatchID string) (workspace.LaunchRecord, error) {
	if _, err := whole(instance); err != nil {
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
	case h.Released():
		return workspace.LaunchRecord{}, released(sessionID)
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

func released(sessionID string) error {
	return enginebase.Refuse(clidoc.ReasonSessionNotRegistered, "the hold on session %s was ended, so it can't be started again", sessionID)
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

// ResumableLaunch reads what a later process needs to start a registered
// session again: the launch record and the instance's state. It refuses when
// the instance is gone or half removed, when no registration of the session for
// it finished, and when the holder record, the launch record and the session
// record don't agree.
func ResumableLaunch(root, instance, sessionID string) (workspace.LaunchRecord, *workspace.InstanceState, error) {
	none := func(err error) (workspace.LaunchRecord, *workspace.InstanceState, error) {
		return workspace.LaunchRecord{}, nil, err
	}
	state, err := whole(instance)
	if err != nil {
		return none(err)
	}
	h, err := ReadHolder(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return none(notRegistered(sessionID))
	case err != nil:
		return none(invalidRecord("the holder record of session %s can't be read: %v", sessionID, err))
	case !h.Finished() || h.Instance != instance:
		return none(notRegistered(sessionID))
	case h.Released():
		return none(released(sessionID))
	}
	rec, err := workspace.ReadLaunchRecordStrict(root, h.DispatchID)
	if err != nil {
		return none(invalidRecord("the launch record of session %s can't be read: %v", sessionID, err))
	}
	if rec.SessionID != sessionID || rec.InstanceName != filepath.Base(instance) {
		return none(invalidRecord("the launch record the holder record of session %s names is another session's", sessionID))
	}
	m, err := workspace.ReadSessionMapping(root, sessionID)
	if err != nil {
		return none(invalidRecord("the session record of %s can't be read: %v", sessionID, err))
	}
	if m.DispatchID != h.DispatchID || m.InstancePath != instance {
		return none(invalidRecord("the session record and the holder record of %s don't agree", sessionID))
	}
	return rec, state, nil
}

func invalidRecord(format string, args ...any) error {
	return enginebase.Refuse("invalid-record", format, args...)
}

// Lock takes the instance's lock for the named call and returns what releases
// it. Another holder of it, this process included, is a refusal.
func Lock(instance, call string) (release func(), err error) {
	release, err = instancelock.Take(instance, call)
	if err != nil {
		if realOwnDir(instance) != nil {
			return nil, gone(instance)
		}
		return nil, enginebase.Refuse(clidoc.ReasonInstanceLocked, "another niwa command holds %s: %s", instance, instancelock.Reason(err))
	}
	return release, nil
}

// CheckSessionID refuses an id that isn't a lowercase UUID.
func CheckSessionID(id string) error {
	if !workspace.ValidSessionID(id) || id != strings.ToLower(id) {
		return enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id isn't a lowercase UUID")
	}
	return nil
}
