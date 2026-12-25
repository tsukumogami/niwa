package hostdir

import (
	"fmt"
	"os"
	"path/filepath"
)

// The session watcher keeps its whole tree under ~/.niwa/observer: the
// watched-session markers dispatch writes, the record it appends, and its own
// log. It is host-level state, like the workspace key directories, so it never
// lives inside a workspace root or an instance, where it would keep a unit from
// removal.
const (
	observerDirName = "observer"
	watchedDirName  = "watched"
	recordDirName   = "record"
	locksDirName    = "locks"
	exitingName     = "exiting"
	spawnedName     = "spawned"
	unreadableName  = "listing-unreadable"
	versionName     = "watcher-version"
	foldersName     = "watcher-folders"
	foldersToldName = "watcher-folders-told-"
	alertDirName    = "alert"

	// AlertRouteName is the alert route's file in the watched directory. It
	// has no .json suffix, so it is never read as a marker, and its presence
	// alone is what tells the restart check a watcher is needed.
	AlertRouteName = "alert-route"

	// ObserverLockName is the watcher's lifetime lock. It sits beside the
	// instance locks (i-<hash>.lock) and the tombstone locks (t-<hash>.lock),
	// and its "o-" prefix keeps it from ever sharing a name with either.
	ObserverLockName = "o-observer.lock"
)

// ObserverDir is the watcher's directory, ~/.niwa/observer. The watcher runs
// with it as its working directory.
func ObserverDir(home string) string {
	return filepath.Join(home, ".niwa", observerDirName)
}

// ObserverWatchedDir holds one marker per dispatched session the watcher
// observes, ~/.niwa/observer/watched.
func ObserverWatchedDir(home string) string {
	return filepath.Join(ObserverDir(home), watchedDirName)
}

// ObserverAlertRoutePath is the alert route,
// ~/.niwa/observer/watched/alert-route: the topic, its optional token and the
// sender's settings, kept 0600 beside the markers.
func ObserverAlertRoutePath(home string) string {
	return filepath.Join(ObserverWatchedDir(home), AlertRouteName)
}

// ObserverAlertDir holds one alert state file per session waiting on a
// person, ~/.niwa/observer/alert.
func ObserverAlertDir(home string) string {
	return filepath.Join(ObserverDir(home), alertDirName)
}

// ObserverRecordDir holds the watcher's day files, ~/.niwa/observer/record.
func ObserverRecordDir(home string) string {
	return filepath.Join(ObserverDir(home), recordDirName)
}

// ObserverExitingPath is the flag a watcher with nothing left to watch writes
// just before it exits, ~/.niwa/observer/exiting. A command that finds the
// lifetime lock held while this flag is set starts a new watcher anyway, since
// the holder is on its way out.
func ObserverExitingPath(home string) string {
	return filepath.Join(ObserverDir(home), exitingName)
}

// ObserverSpawnedPath is where a command that starts a watcher writes the
// time it did, ~/.niwa/observer/spawned, so a watcher that dies before taking
// its lock isn't started again by every command that follows.
func ObserverSpawnedPath(home string) string {
	return filepath.Join(ObserverDir(home), spawnedName)
}

// ObserverListingUnreadablePath is the file a running watcher keeps while
// its session listing has failed several passes in a row,
// ~/.niwa/observer/listing-unreadable, so a command can say so.
func ObserverListingUnreadablePath(home string) string {
	return filepath.Join(ObserverDir(home), unreadableName)
}

// ObserverVersionPath is where the running watcher's niwa version is kept,
// ~/.niwa/observer/watcher-version, with the pid it belongs to, so a command
// from another niwa can tell whether the watcher is older than itself.
func ObserverVersionPath(home string) string {
	return filepath.Join(ObserverDir(home), versionName)
}

// ObserverFoldersPath is the record of the folders this account's watcher
// works in, ~/.niwa/observer/watcher-folders. Only a person's command writes
// it.
func ObserverFoldersPath(home string) string {
	return filepath.Join(ObserverDir(home), foldersName)
}

// ObserverFoldersToldPath is there once some command has printed notice, one
// of the lines about the watcher's folders, for this account,
// ~/.niwa/observer/watcher-folders-told-<notice>, so a command that has
// nothing to do with the watcher prints it only once.
func ObserverFoldersToldPath(home, notice string) string {
	return filepath.Join(ObserverDir(home), foldersToldName+notice)
}

// ObserverLockPath is the watcher's lifetime lock, ~/.niwa/locks/o-observer.lock.
func ObserverLockPath(home string) string {
	return filepath.Join(home, ".niwa", locksDirName, ObserverLockName)
}

// EnsureObserverTree makes the watcher's directory and its watched/ and
// record/ subdirectories real directories the user owns with mode 0700. A
// missing ~/.niwa is created 0700 first; an existing one is left as it is,
// since other stores live there too. Anything at one of the three paths that
// isn't the user's own directory (a symlink, a file, another user's
// directory) is refused, never followed or replaced.
func EnsureObserverTree(home string) error {
	if home == "" {
		return fmt.Errorf("no home directory to keep the session watcher's files in")
	}
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Join(home, ".niwa"), err)
	}
	for _, dir := range []string{ObserverDir(home), ObserverWatchedDir(home), ObserverRecordDir(home)} {
		if err := EnsurePrivateDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// CheckPrivateDir refuses dir unless it is a real directory the user owns
// that no one else can read, write or enter: the check a reader runs before
// it trusts or prints what a private store holds. Unlike EnsurePrivateDir it
// changes nothing, so a store someone widened is reported rather than quietly
// narrowed under a reader.
func CheckPrivateDir(dir string) error {
	info, err := checkOwnedDir(dir)
	if err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("%s has mode %04o, which others can reach; want 0700", dir, perm)
	}
	return nil
}
