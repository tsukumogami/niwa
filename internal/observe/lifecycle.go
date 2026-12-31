package observe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The watcher's lifetime: who starts it, and when it ends.
//
// Dispatch starts a watcher, and so do most other niwa commands that find
// one missing (niwa sessions doesn't look): WatcherNeeded is the check, and
// StartWatcher what a command does when the check says so. A watcher ends by
// itself once no marker is left (Run). Three files carry the handshake between the two sides:
//
//   - the lifetime lock, held by the running watcher for as long as it lives;
//   - exiting, which a watcher with nothing left to watch writes just before
//     it exits, so a command that finds the lock still held knows the holder
//     is on its way out and starts a new watcher, which waits for the lock;
//   - spawned, which a command writes when it starts a watcher, so a watcher
//     that dies before taking the lock isn't started again by every command
//     that follows. It is ignored once SpawnedFresh has passed.
//
// A watcher removes exiting and spawned as soon as it holds the lock.

// SpawnedFresh is how long a command's start of a watcher keeps other
// commands from starting another while the lock is still free.
const SpawnedFresh = 60 * time.Second

// stampMax bounds a read of the spawned file. It holds one timestamp.
const stampMax = 256

// isMarkerName reports whether name, an entry of the watched directory, is a
// marker: a name ending in .json that doesn't start with a dot. WriteMarker
// writes beside the final name under a dot name, which never counts.
func isMarkerName(name string) bool {
	return !strings.HasPrefix(name, ".") && strings.HasSuffix(name, markerSuffix)
}

// HasMarkers reports whether watchedDir holds a marker or the alert route
// (hostdir.AlertRouteName), each a reason for a watcher to run. It counts
// names only, so a marker the watcher can't use, or a route file it won't
// trust, still counts: the watcher and the command-side check use this same
// test, and they never disagree about whether a watcher is needed. A missing
// directory, or a path that isn't a directory, holds none. It stops at the
// first name it counts, in the one directory read it always made.
func HasMarkers(watchedDir string) (bool, error) {
	f, err := os.OpenFile(watchedDir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("listing the watched sessions in %s: %w", watchedDir, err)
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(64)
		for _, n := range names {
			if isMarkerName(n) || n == hostdir.AlertRouteName {
				return true, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("listing the watched sessions in %s: %w", watchedDir, err)
		}
	}
}

// WatcherCheck is what the command-side check found. Need says to start a
// watcher (WatcherNeeded). Running says a watcher holds the lifetime lock
// and hasn't said it is exiting, while some session is watched; PID is its
// process id as its holder line names it, zero when that can't be read.
// SpawnedRecently says a command started a watcher less than SpawnedFresh
// ago, so a replacement may already be on its way.
type WatcherCheck struct {
	Need            bool
	Running         bool
	PID             int
	SpawnedRecently bool
}

// WatcherNeeded reports whether a command should start a watcher: some
// session is watched, and no watcher holds the lifetime lock, or the one that
// holds it has said it is exiting, and no command started one in the last
// SpawnedFresh.
func WatcherNeeded(home string, now time.Time) (bool, error) {
	c, err := CheckWatcher(home, now)
	return c.Need, err
}

// CheckWatcher is WatcherNeeded's check, with what it found about the
// running watcher.
//
// With no marker it reads one directory and nothing else: the lock isn't
// opened, so a command on a host with nothing watched pays one directory read.
// The lock is probed shared and without waiting, so checkers never block each
// other or the watcher, and the probe writes nothing to it.
func CheckWatcher(home string, now time.Time) (WatcherCheck, error) {
	if home == "" {
		return WatcherCheck{}, nil
	}
	has, err := HasMarkers(hostdir.ObserverWatchedDir(home))
	if err != nil || !has {
		return WatcherCheck{}, err
	}
	held, holder, err := filelock.ProbeFileLock(hostdir.ObserverLockPath(home))
	if err != nil {
		return WatcherCheck{}, err
	}
	recent := spawnedRecently(home, now)
	if held && !exitingSet(home) {
		return WatcherCheck{Running: true, PID: HolderPID(holder), SpawnedRecently: recent}, nil
	}
	return WatcherCheck{Need: !recent, SpawnedRecently: recent}, nil
}

// holderLine is the lifetime lock's holder line a watcher writes.
var holderLine = regexp.MustCompile(`^niwa observe run ([1-9][0-9]{0,9})$`)

// HolderPID is the process id in a watcher's holder line, "niwa observe run
// <pid>", which every watcher since the first has written; zero for any
// other line.
func HolderPID(holder string) int {
	m := holderLine.FindStringSubmatch(strings.TrimSpace(holder))
	if m == nil {
		return 0
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return pid
}

// StartWatcher records that a watcher is being started, then starts it with
// spawn. The record goes first, so a start that fails still keeps the commands
// that follow from trying again until SpawnedFresh has passed; after that the
// next command that finds a marker and no watcher tries again, and nothing
// waits on the old record.
func StartWatcher(home string, now time.Time, spawn func(home string) error) error {
	if err := writeStamp(hostdir.ObserverSpawnedPath(home), now); err != nil {
		return err
	}
	return spawn(home)
}

// ForgetStart drops the record of a start in the last SpawnedFresh when no
// watcher came of it, so the next check starts one rather than leaving the
// last start to come up. If that start is only slow, two watchers come up and
// their lock keeps one. With a watcher running the record stays: it is what
// keeps a replacement from being replaced.
func ForgetStart(home string, now time.Time) error {
	c, err := CheckWatcher(home, now)
	if err != nil || c.Running || !c.SpawnedRecently {
		return err
	}
	return removeIfPresent(hostdir.ObserverSpawnedPath(home))
}

// exitingSet reports whether the exiting flag is there.
func exitingSet(home string) bool {
	_, err := os.Lstat(hostdir.ObserverExitingPath(home))
	return err == nil
}

// spawnedRecently reports whether a command started a watcher less than
// SpawnedFresh before now. A spawned file that can't be read, doesn't hold a
// time, is older than that or is dated after now is ignored, so a stale or
// damaged file never keeps a watcher from being started.
func spawnedRecently(home string, now time.Time) bool {
	data, err := readPrivateFile(hostdir.ObserverSpawnedPath(home), stampMax)
	if err != nil {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return false
	}
	age := now.Sub(t)
	return age >= 0 && age < SpawnedFresh
}

// writeStamp writes t into path, replacing what was there. The file is
// created 0600, opened without following a symlink, and must be a regular
// file of the user's that no one else can reach.
func writeStamp(path string, t time.Time) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer f.Close()
	if _, err := checkPrivateFile(f); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if _, err := f.WriteString(t.UTC().Format(time.RFC3339Nano) + "\n"); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// removeIfPresent removes path; one already gone is no error.
func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", path, err)
	}
	return nil
}
