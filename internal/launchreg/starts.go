package launchreg

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A mark is an empty file one of niwa's start hooks writes when it runs in a
// start of a session a program holds. Its name is the session's id, the start's
// id and the place Claude Code loaded the hook from, so a mark says that the
// hooks of that place ran in that start. The session runs as the same person
// and could write one itself.

// StartsDirName is the directory of the launch store the marks are in.
const StartsDirName = "starts"

// StartIDEnv is the variable that gives a start's id to the hooks. A composed
// launch sets it, and it's in no file.
const StartIDEnv = "NIWA_START_ID"

// Place is where Claude Code loaded a start hook from.
type Place string

const (
	// PlaceFolder is the settings of the folder the session starts in.
	PlaceFolder Place = "folder"
	// PlaceLaunch is the launch's own settings file.
	PlaceLaunch Place = "launch"
)

var places = []Place{PlaceFolder, PlaceLaunch}

// markLife is how long a mark is kept at least. A start is confirmed within
// seconds, so one this old is an earlier start's.
const markLife = time.Hour

var startIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// NewStartID makes the id of one start.
func NewStartID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("making the start's id: %w", err)
	}
	return hex.EncodeToString(id[:]), nil
}

// ValidStartID reports whether id has exactly the shape NewStartID gives. A hook
// makes a file name of what its environment holds, so nothing else may pass.
func ValidStartID(id string) bool { return startIDPattern.MatchString(id) }

func startsDir(root string) string {
	return filepath.Join(workspace.LaunchDir(root), StartsDirName)
}

func markName(sessionID, startID string, place Place) string {
	return sessionID + "." + startID + "." + string(place)
}

// CheckStarts refuses a marks directory that is a link, isn't a directory, or
// belongs to or can be written by another user, and the store above it by the
// same rule. One that isn't there passes. Where niwa's other stores make a loose
// mode private again, this one is refused: a mark that is already in it could
// be anyone's.
func CheckStarts(root string) error {
	if err := workspace.CheckStoreDirs(root, StartsDirName); err != nil {
		return err
	}
	for _, dir := range []string{workspace.LaunchDir(root), startsDir(root)} {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking %s: %w", dir, err)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be written by other users, so niwa won't trust the marks of its start hooks; give it the mode 700", dir)
		}
	}
	return nil
}

// MarkStart writes the mark of the hook loaded from place in the start startID
// of a session. It writes nothing for an id of another shape, and nothing for a
// session no program registered: a second session started inside the first
// inherits the variable, and its own id has no holder record.
func MarkStart(root, sessionID, startID string, place Place) error {
	if !ValidStartID(startID) {
		return errors.New("not a start's id")
	}
	if err := checkHeld(root, sessionID); err != nil {
		return err
	}
	if err := CheckStarts(root); err != nil {
		return err
	}
	if err := workspace.PrepareStoreDirs(root, StartsDirName); err != nil {
		return err
	}
	return workspace.WriteStoreFile(filepath.Join(startsDir(root), markName(sessionID, startID, place)), nil)
}

// checkHeld is an error unless a program holds the session: its registration is
// finished and its hold hasn't ended.
func checkHeld(root, sessionID string) error {
	holder, err := ReadHolder(root, sessionID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the session's registration: %w", err)
	case !holder.Finished():
		return errors.New("the session's registration isn't finished")
	case holder.Released():
		return errors.New("the program ended its hold on the session")
	}
	return nil
}

// MissingMarks is the places whose hook left no mark in the start startID of a
// session. An error means that no program holds the session, by now or at all,
// or that the marks that are there can't be trusted.
func MissingMarks(root, sessionID, startID string) ([]Place, error) {
	if !workspace.ValidSessionID(sessionID) || !ValidStartID(startID) {
		return nil, errors.New("not a session's id and a start's id")
	}
	if err := checkHeld(root, sessionID); err != nil {
		return nil, err
	}
	if err := CheckStarts(root); err != nil {
		return nil, err
	}
	var missing []Place
	for _, p := range places {
		_, err := workspace.ReadStoreFile(filepath.Join(startsDir(root), markName(sessionID, startID, p)), 0)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, p)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading the mark of a start hook: %w", err)
		}
	}
	return missing, nil
}

// RemoveOldMarks removes the marks of every session that are more than an hour
// old, with what a killed hook left of one. What can't be removed stays for the
// next call: an old mark confirms no later start.
func RemoveOldMarks(root string, now time.Time) {
	if CheckStarts(root) != nil {
		return
	}
	entries, err := os.ReadDir(startsDir(root))
	if err != nil {
		return
	}
	for _, e := range entries {
		session, rest, _ := strings.Cut(e.Name(), ".")
		start, _, _ := strings.Cut(rest, ".")
		if !workspace.ValidSessionID(session) || !ValidStartID(start) {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && now.Sub(info.ModTime()) > markLife {
			_ = os.Remove(filepath.Join(startsDir(root), e.Name()))
		}
	}
}
