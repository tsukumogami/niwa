// Package instancelock is the lock niwa's commands take on one instance before
// they act on it, and the one a wake and a registration take on a session's id.
//
// It imports internal/filelock and nothing else of niwa's, so any package can
// use it.
package instancelock

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// The per-instance lock.
//
// Several commands decide something about an instance and then act on it:
// resume checks the session isn't running and launches into the instance,
// destroy checks nothing needs the instance and removes its session and its
// directory, the reaper reads a session as gone and destroys its instance, and
// watch's discard reads a review as dead or stale and destroys it. Each one
// takes the instance's lock before the check that justifies its action and
// holds it until the action is done, so no other niwa command can act on the
// same instance in between. Trying the lock and releasing it before acting
// would not do: the lock is free again the moment it's released.
//
// The lock is taken at command level only, never inside destroyInstanceFunc,
// removeOwningSessionsListed, workspace.DestroyInstance or any stop helper.
// A command that destroys what it just restored (resume's rollback) runs that
// destroy under its own hold; taking the lock in the seam would make it block
// on itself.
//
// Take is a single non-blocking try. Most commands never wait: one
// that finds the lock held refuses (resume, destroy) or spares the instance for
// this pass (reap, watch's discard), naming the holder.
//
// The commands that write into an instance as their job (apply, create, the
// provisioning paths and workspace retry) take internal/provision's
// TakeLock instead (so does the SessionStart hook for a session's own lock, see
// takeSessionStartLock in internal/cli), which repeats that single try for a
// short, bounded time before it gives up.
// A removal usually ends in seconds, and an apply started a moment before one
// should not fail for that. Waiting is the callers' choice alone: the removal
// routes still make one try, so they never wait on an apply, and the reap
// pass's trim, which holds an instance lock, still only tries the workspace's
// apply lock (see trimStoppedUnit). That is the other half of the lock order a
// root apply sets: apply lock first, then each instance's lock. The trim takes
// them the other way round, which is safe only while the trim's take of the
// apply lock never blocks and the apply's wait here is bounded; neither may
// become an unbounded wait.

// Path returns the per-instance lock file for instancePath, in
// niwa's own lock directory under home (~/.niwa/locks).
//
// The lock never lives inside the instance or the workspace's .niwa/: destroy
// removes the instance directory and a config refresh replaces .niwa/ whole,
// and either would give the lock file a new inode under a holder, so a second
// taker would lock a different file. The file name is a hash of the instance
// path after filelock.CanonicalPath, so the same instance named through a symlinked
// root, another letter case, a trailing slash or a ".." step maps to one
// lock. The name is "i-" and the hash alone, so it carries no component of
// the path.
func Path(home, instancePath string) string {
	sum := sha256.Sum256([]byte(filelock.CanonicalPath(instancePath)))
	return filepath.Join(home, ".niwa", "locks", "i-"+hex.EncodeToString(sum[:])[:32]+".lock")
}

// TryFunc takes the lock on instancePath for holder, returning the
// release. A seam so a test can report the lock held or unsupported, or run a
// hook when it is granted or released.
var TryFunc = Try

// Try is the production lock: filelock.TryFileLock on the
// instance's lock file under niwa's lock directory in the home directory.
func Try(instancePath, holder string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("the home directory can't be resolved, so the instance's lock can't be taken")
	}
	return filelock.TryFileLock(Path(home, instancePath), holder)
}

// Holder is the line a holder records in the lock file, which a
// refused taker reports: the command and this process's id.
func Holder(command string) string {
	return HolderLine("niwa " + command)
}

// HolderLine is the line of a holder that isn't a niwa command: its name and
// this process's id.
func HolderLine(name string) string {
	return fmt.Sprintf("%s (pid %d)", name, os.Getpid())
}

// Take takes instancePath's lock for command and returns the
// release, which is safe to call once.
//
// On a platform without flock (filelock.ErrLockUnsupported) it returns a
// release that does nothing and no error: the command goes on unlocked, as it
// did before the lock existed. Any other error, a held lock included, is
// returned for the caller to refuse or spare on; Reason words it.
func Take(instancePath, command string) (func(), error) {
	return orUnlocked(TryFunc(instancePath, Holder(command)))
}

// orUnlocked is a try's result with a platform that has no lock read as free.
func orUnlocked(release func(), err error) (func(), error) {
	if errors.Is(err, filelock.ErrLockUnsupported) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	if release == nil {
		release = func() {}
	}
	return release, nil
}

// Reason says why the lock wasn't taken, in words that fit after
// "cannot resume ...:" or "kept <name>:". The holder is a niwa command or a
// program that uses the niwa library. A held lock names it when the error does.
// A holder that hasn't written its line yet goes unnamed, since filelock then
// calls it "another niwa command", which it may not be.
func Reason(err error) string { return reason(err, "it", "instance") }

// SessionReason is Reason for the lock on session id's id.
func SessionReason(id string, err error) string { return reason(err, "session "+id, "session") }

func reason(err error, what, lock string) string {
	var held *filelock.HeldError
	if errors.As(err, &held) && held.Line == "" {
		err = filelock.ErrLockHeld
	}
	if errors.Is(err, filelock.ErrLockHeld) {
		return fmt.Sprintf("another command or program is acting on %s (%s %v)", what, lock, err)
	}
	if lock == "session" {
		return fmt.Sprintf("could not take the lock on %s: %v", what, err)
	}
	return fmt.Sprintf("could not take its instance lock: %v", err)
}

// The lock on a session's id.
//
// An instance's lock doesn't keep a session from being started twice: a program
// can register it (launchreg.Register) in an instance of its own while a wake
// (niwa retask and everything else that goes through its core, and niwa resume)
// acts on it in another. So both take the lock on the id too: the registration
// before it looks whether the id is free, until its record is written, and the
// wake before it asks whether a program holds the session, until the session
// runs again or the wake has failed. A wake takes it for every id the session
// goes by. It comes after the instance's lock, and like that one it is a single
// try, so two takers can refuse each other's caller but never wait for one
// another.

// SessionPath is the lock file for the session with this id, a valid session
// id, beside the instances' under home. Like theirs, the file stays when the
// lock is released and nothing removes it: a taker might otherwise lock a file
// that is no longer the one the next taker opens. The lock itself ends with the
// process that holds it.
func SessionPath(home, sessionID string) string {
	return filepath.Join(home, ".niwa", "locks", "s-"+sessionID+".lock")
}

// TrySessionFunc takes the lock on a session's id for holder, returning the
// release. A seam, like TryFunc.
var TrySessionFunc = TrySession

// TrySession is the production lock on a session's id.
func TrySession(sessionID, holder string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("the home directory can't be resolved, so the session's lock can't be taken")
	}
	return filelock.TryFileLock(SessionPath(home, sessionID), holder)
}

// TakeSession is Take for the lock on a session's id, with holder the whole line
// (Holder, HolderLine).
func TakeSession(sessionID, holder string) (func(), error) {
	return orUnlocked(TrySessionFunc(sessionID, holder))
}
