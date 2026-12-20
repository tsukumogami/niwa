package hostdir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The wake pass keeps its host files under ~/.niwa/wake: the switch marker a
// person writes, the stamp that says a wake daemon should run, and, later, the
// per-session wake records and the wake log. Like the session watcher's tree it
// is host-level state, never inside a workspace or an instance.
const (
	wakeDirName    = "wake"
	wakeOnName     = "on"
	wakeNeededName = "needed"
	wakeStopsName  = "stops-blocked"
)

// WakeStopsBlockedPath is the block, ~/.niwa/wake/stops-blocked, the pass
// writes once it stopped a live session and couldn't confirm the session
// took its turn. While it names the switch's on_at, the pass stops no more
// live sessions on the host.
func WakeStopsBlockedPath(home string) string {
	return filepath.Join(WakeDir(home), wakeStopsName)
}

// WakeDir is the wake pass's directory, ~/.niwa/wake.
func WakeDir(home string) string {
	return filepath.Join(home, ".niwa", wakeDirName)
}

// WakeOnPath is the wake switch marker, ~/.niwa/wake/on. A launch names it to
// koto as KOTO_WAKE_WATCHER_ON whether or not it exists: its presence is what
// says the wake pass is on for this host.
func WakeOnPath(home string) string {
	return filepath.Join(WakeDir(home), wakeOnName)
}

// IsWakeOnPathShape reports whether p ends the way WakeOnPath does, under
// some home: .niwa/wake/on. It checks the tail only; the caller checks that p
// is absolute and clean.
func IsWakeOnPathShape(p string) bool {
	wake := filepath.Dir(p)
	return filepath.Base(p) == wakeOnName && filepath.Base(wake) == wakeDirName && filepath.Base(filepath.Dir(wake)) == ".niwa"
}

// WakeNeededPath is the stamp, ~/.niwa/wake/needed, that every launch writing
// a session mapping touches. It only means "a wake daemon should run"; it is
// never how a session is found.
func WakeNeededPath(home string) string {
	return filepath.Join(WakeDir(home), wakeNeededName)
}

// TouchWakeNeeded creates the needed stamp, or updates its time when it is
// there. A missing ~/.niwa is created 0700, and the wake directory is made
// the user's own 0700 directory; anything else at either path is refused, as
// is anything but a regular file at the stamp's path, which is never followed.
func TouchWakeNeeded(home string, now time.Time) error {
	if home == "" {
		return errors.New("no home directory to keep the wake pass's files in")
	}
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Join(home, ".niwa"), err)
	}
	if err := EnsurePrivateDir(WakeDir(home)); err != nil {
		return err
	}
	path := WakeNeededPath(home)
	// O_NONBLOCK keeps a FIFO planted at the path from holding the launch.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return fmt.Errorf("touching %s: %w", path, err)
	}
	info, statErr := f.Stat()
	closeErr := f.Close()
	if statErr != nil {
		return fmt.Errorf("touching %s: %w", path, statErr)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("touching %s: it isn't a regular file", path)
	}
	if closeErr != nil {
		return fmt.Errorf("touching %s: %w", path, closeErr)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		return fmt.Errorf("touching %s: %w", path, err)
	}
	return nil
}
