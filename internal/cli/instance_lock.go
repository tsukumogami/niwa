package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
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
// takeInstanceLock is a single non-blocking try. Most commands never wait: one
// that finds the lock held refuses (resume, destroy) or spares the instance for
// this pass (reap, watch's discard), naming the holder.
//
// The commands that write into an instance as their job (apply, create, the
// provisioning paths and workspace retry) take takeInstanceLockWait instead (so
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

// tryInstanceLockFunc takes the lock on instancePath for holder, returning the
// release. A seam so a test can report the lock held or unsupported, or run a
// hook when it is granted or released.
var tryInstanceLockFunc = tryInstanceLock

// tryInstanceLock is the production lock: workspace.TryFileLock on the
// instance's lock file under niwa's lock directory in the home directory.
func tryInstanceLock(instancePath, holder string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("the home directory can't be resolved, so the instance's lock can't be taken")
	}
	return workspace.TryFileLock(workspace.InstanceLockPath(home, instancePath), holder)
}

// instanceLockWait bounds how long takeInstanceLockWait waits for a held lock,
// and instanceLockPoll is the pause between its tries. Variables so a test can
// shorten them.
var (
	instanceLockWait = 20 * time.Second
	instanceLockPoll = 50 * time.Millisecond
)

// takeInstanceLockWait is takeInstanceLock for a command that writes into the
// instance: while another niwa command holds the lock it repeats the try every
// instanceLockPoll until the lock is free or instanceLockWait has passed, then
// returns the last try's error (a held lock, wrapping workspace.ErrLockHeld,
// names its holder). Any error but a held lock returns at once. It is the
// command's to call, never a helper's, for the reason the file's header gives.
func takeInstanceLockWait(instancePath, command string) (func(), error) {
	deadline := time.Now().Add(instanceLockWait)
	for {
		release, err := takeInstanceLock(instancePath, command)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, workspace.ErrLockHeld) {
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, err
		}
		time.Sleep(min(instanceLockPoll, remaining))
	}
}

// busyInstanceError is the refusal of a command that waited for an instance's
// lock and didn't get it. It names the removal only when the marker already
// says removing, because the lock can't say who holds it.
func busyInstanceError(instancePath string, lockErr error) error {
	name := removal.ScrubEvidence(filepath.Base(instancePath), 80)
	why := "is busy (removal or apply in progress)"
	if st, err := workspace.LoadState(instancePath); err == nil && st.EffectiveLifecycle() == workspace.LifecycleRemoving {
		why = "is being removed (a removal is in progress)"
	}
	return fmt.Errorf("instance %s %s: %s", name, why, removal.ScrubEvidence(instanceLockReason(lockErr), 200))
}

// notReadyInstanceError is the refusal of a command that reads an instance's
// marker, under the lock, and finds it isn't ready. The way out is `niwa
// destroy`, which judges the directory by the keep rules like any other and
// finishes it; there is no flag to skip them.
//
// The command takes the directory's own name, as destroyWay writes it; the
// name the message shows is scrubbed, and a command made from that could
// name another instance.
func notReadyInstanceError(instancePath string, state *workspace.InstanceState) error {
	base := filepath.Base(instancePath)
	name := removal.ScrubEvidence(base, 80)
	switch state.EffectiveLifecycle() {
	case workspace.LifecycleProvisioning:
		return fmt.Errorf("instance %s is half-made: the create that began it stopped before it finished, so nothing is applied to it; finish it by removing it with: %s", name, destroyWay(base))
	case workspace.LifecycleRemoving:
		return fmt.Errorf("instance %s is half-removed: a removal began and stopped, so nothing is applied to it; finish it with: %s", name, destroyWay(base))
	}
	return fmt.Errorf("instance %s is in a state this niwa doesn't know (%s), so nothing is applied to it; remove it with: %s", name, removal.ScrubEvidence(state.Lifecycle, 40), destroyWay(base))
}

// instanceLockHolder is the line a holder records in the lock file, which a
// refused taker reports: the command and this process's id.
func instanceLockHolder(command string) string {
	return fmt.Sprintf("niwa %s (pid %d)", command, os.Getpid())
}

// takeInstanceLock takes instancePath's lock for command and returns the
// release, which is safe to call once.
//
// On a platform without flock (workspace.ErrLockUnsupported) it returns a
// release that does nothing and no error: the command goes on unlocked, as it
// did before the lock existed. Any other error, a held lock included, is
// returned for the caller to refuse or spare on; instanceLockReason words it.
func takeInstanceLock(instancePath, command string) (func(), error) {
	release, err := tryInstanceLockFunc(instancePath, instanceLockHolder(command))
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

// reportInstanceLockKept prints the line a pass that spares an instance on its
// lock prints, in the shape the removal gate's spare lines have. The instance's
// name and the reason, which carries the holder line read from the lock file,
// both pass removal.ScrubEvidence first.
func reportInstanceLockKept(w io.Writer, instancePath string, err error) {
	fmt.Fprintf(w, "niwa: kept %s: %s: %s\n",
		removal.ScrubEvidence(filepath.Base(instancePath), 80), removal.ScrubEvidence(keptWord(clidoc.AnswerCouldNotCheck), 20),
		removal.ScrubEvidence(instanceLockReason(err), 200))
}

// instanceLockReason says why the lock wasn't taken, in words that fit after
// "cannot resume ...:" or "kept <name>:". A held lock names its holder, which
// workspace.TryFileLock puts in its error ("another niwa command" when the
// holder hasn't written its line yet).
func instanceLockReason(err error) string {
	if errors.Is(err, workspace.ErrLockHeld) {
		return fmt.Sprintf("another niwa command is acting on it (instance %v)", err)
	}
	return fmt.Sprintf("could not take its instance lock: %v", err)
}
