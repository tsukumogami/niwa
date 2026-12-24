package instancelock

import (
	"errors"
	"fmt"
	"os"

	"github.com/tsukumogami/niwa/internal/workspace"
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
// provisioning paths and workspace retry) take provision.TakeLock instead (so
// does the SessionStart hook for a session's own lock, see takeSessionStartLock),
// which repeats that single try for a short, bounded time before it gives up.
// A removal usually ends in seconds, and an apply started a moment before one
// should not fail for that. Waiting is the callers' choice alone: the removal
// routes still make one try, so they never wait on an apply, and the reap
// pass's trim, which holds an instance lock, still only tries the workspace's
// apply lock (see trimStoppedUnit). That is the other half of the lock order a
// root apply sets: apply lock first, then each instance's lock. The trim takes
// them the other way round, which is safe only while the trim's take of the
// apply lock never blocks and the apply's wait here is bounded; neither may
// become an unbounded wait.

// TryFunc takes the lock on instancePath for holder, returning the
// release. A seam so a test can report the lock held or unsupported, or run a
// hook when it is granted or released.
var TryFunc = Try

// Try is the production lock: workspace.TryFileLock on the
// instance's lock file under niwa's lock directory in the home directory.
func Try(instancePath, holder string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("the home directory can't be resolved, so the instance's lock can't be taken")
	}
	return workspace.TryFileLock(workspace.InstanceLockPath(home, instancePath), holder)
}

// Holder is the line a holder records in the lock file, which a
// refused taker reports: the command and this process's id.
func Holder(command string) string {
	return fmt.Sprintf("niwa %s (pid %d)", command, os.Getpid())
}

// Take takes instancePath's lock for command and returns the
// release, which is safe to call once.
//
// On a platform without flock (workspace.ErrLockUnsupported) it returns a
// release that does nothing and no error: the command goes on unlocked, as it
// did before the lock existed. Any other error, a held lock included, is
// returned for the caller to refuse or spare on; Reason words it.
func Take(instancePath, command string) (func(), error) {
	release, err := TryFunc(instancePath, Holder(command))
	if errors.Is(err, workspace.ErrLockUnsupported) {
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
// "cannot resume ...:" or "kept <name>:". A held lock names its holder, which
// workspace.TryFileLock puts in its error ("another niwa command" when the
// holder hasn't written its line yet).
func Reason(err error) string {
	if errors.Is(err, workspace.ErrLockHeld) {
		return fmt.Sprintf("another niwa command is acting on it (instance %v)", err)
	}
	return fmt.Sprintf("could not take its instance lock: %v", err)
}
