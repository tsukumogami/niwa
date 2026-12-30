package launchreg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A mark is an empty file one of niwa's start hooks writes when it runs in a
// start of a session a program holds. Its name is the session's id, the start's
// id and the place Claude Code took the hook from. The session runs as the same
// person and could write one itself.

// StartsDirName is the directory of the launch store the marks are in.
const StartsDirName = "starts"

// Place is where Claude Code took a start hook from. Nothing observes that: it is
// inferred from the command that ran, so each command has to be in that one
// settings file only.
type Place string

const (
	// PlaceFolder is the settings of the folder the session starts in, which run
	// niwa instance context.
	PlaceFolder Place = "folder"
	// PlaceLaunch is the settings file of the launch, which runs niwa instance
	// resumed-hook.
	PlaceLaunch Place = "launch"
)

// markLife is how long a mark is kept at least. A program confirms a start
// within a minute of it, so one this old is an earlier start's.
const markLife = time.Hour

var startIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidStartID reports whether id has the shape NewStartID gives. A hook makes a
// file name of what its environment holds, so nothing else may pass.
func ValidStartID(id string) bool { return startIDPattern.MatchString(id) }

func startsDir(root string) string { return filepath.Join(workspace.LaunchDir(root), StartsDirName) }

func markPath(root, sessionID, startID string, place Place) string {
	return filepath.Join(startsDir(root), sessionID+"."+startID+"."+string(place))
}

// checkStarts refuses a folder of marks, or a launch store above it, that is a
// link, isn't a folder, or belongs to another user or can be written by one. One
// that isn't there passes. Where niwa makes the loose mode of its other stores
// private again, it refuses this one: a mark already in it could be anyone's.
//
// The rule about the mode belongs with the others for these folders, in
// internal/workspace. It waits here until a second store needs it: move it there
// then, and don't copy it.
func checkStarts(root string) error {
	const why = "niwa can't trust the reports of its start hooks: "
	if err := workspace.CheckStoreDirs(root, StartsDirName); err != nil {
		return fmt.Errorf(why+"%w. Then start the session again", err)
	}
	for _, dir := range []string{workspace.LaunchDir(root), startsDir(root)} {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf(why+"%w", err)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf(why+"%s can be written by other users. Make it private with mode 700, then start the session again", dir)
		}
	}
	return nil
}

// MarkStart writes the mark of the hook from place in the start startID of a
// session. It writes nothing for an id of another shape, for a session no program
// holds, and for one held in another instance. A session started inside the held
// one inherits the start's id, and its own id has no holder record.
func MarkStart(root, instance, sessionID, startID string, place Place) error {
	if !ValidStartID(startID) {
		return errors.New("not a start's id")
	}
	h, err := ReadHolder(root, sessionID)
	if err != nil {
		return err
	}
	if !h.holdsIn(instance) {
		return errors.New("no program holds the session in this instance")
	}
	return writeMark(root, sessionID, startID, place)
}

func writeMark(root, sessionID, startID string, place Place) error {
	if err := checkStarts(root); err != nil {
		return err
	}
	if err := workspace.PrepareStoreDirs(root, StartsDirName); err != nil {
		return err
	}
	return workspace.WriteStoreFile(markPath(root, sessionID, startID, place), nil)
}

// TryMark writes a mark of no hook as a hook writes its own, and removes it. Its
// error is why the hooks' marks can't be written: a hook tells nobody. One left
// behind by a killed call counts for nothing, and goes with the old marks.
func TryMark(root, sessionID, startID string) error {
	const try Place = "try"
	err := writeMark(root, sessionID, startID, try)
	if err == nil {
		_ = os.Remove(markPath(root, sessionID, startID, try))
		return nil
	}
	// The system's own words are enough beside the folder. The rest of the error
	// names the folder again, a temporary file, or the store the folder is in.
	var cause syscall.Errno
	if errors.As(err, &cause) {
		err = cause
	}
	return fmt.Errorf("niwa can't write the reports of its start hooks in %s: %w. Fix that, then start the session again", startsDir(root), err)
}

// MissingMarks is the places whose hook left no mark in the start startID of the
// session dispatchID launched in instance. It refuses a session whose hold there
// has ended, and marks that can't be trusted.
func MissingMarks(root, instance, sessionID, dispatchID, startID string) ([]Place, error) {
	held, err := heldFor(root, instance, sessionID, dispatchID)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, enginebase.Refuse(clidoc.ReasonHoldEnded, "session %s can't be confirmed: its hold has ended. End its process, then register the session again", sessionID)
	}
	if err := checkStarts(root); err != nil {
		return nil, err
	}
	var missing []Place
	for _, p := range []Place{PlaceFolder, PlaceLaunch} {
		_, err := workspace.ReadStoreFile(markPath(root, sessionID, startID, p), 0)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, p)
		} else if err != nil {
			return nil, fmt.Errorf("niwa can't read the report of a start hook: %w. Remove it, then start the session again", err)
		}
	}
	return missing, nil
}

// removeOldMarks removes the marks of every session that are more than an hour
// old, with what a killed hook left of one. What can't be removed stays for the
// next call: an old mark confirms no later start.
func removeOldMarks(root string, now time.Time) {
	if checkStarts(root) != nil {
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
