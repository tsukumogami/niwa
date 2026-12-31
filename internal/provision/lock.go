package provision

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// LockWait bounds how long TakeLock waits for a held lock,
// and LockPoll is the pause between its tries. Variables so a test can
// shorten them.
var (
	LockWait = 20 * time.Second
	LockPoll = 50 * time.Millisecond
)

// TakeLock is instancelock.Take for a command that writes into the
// instance: while another niwa command holds the lock it repeats the try every
// LockPoll until the lock is free or LockWait has passed, then
// returns the last try's error (a held lock, wrapping workspace.ErrLockHeld,
// names its holder). Any error but a held lock returns at once. It is the
// command's to call, never a helper's, for the reason package instancelock gives.
func TakeLock(instancePath, command string) (func(), error) {
	return waitForLock(func() (func(), error) { return instancelock.Take(instancePath, command) })
}

// TakeRealLock is TakeLock for a command that promises something only a lock
// can keep: where the filesystem has no file locks it fails, and TakeLock goes on
// without one.
func TakeRealLock(instancePath, command string) (func(), error) {
	return waitForLock(func() (func(), error) {
		release, err := instancelock.TryFunc(instancePath, instancelock.Holder(command))
		if err == nil && release == nil {
			release = func() {}
		}
		return release, err
	})
}

func waitForLock(try func() (func(), error)) (func(), error) {
	deadline := time.Now().Add(LockWait)
	for {
		release, err := try()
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
		time.Sleep(min(LockPoll, remaining))
	}
}

// BusyError is the refusal of a command that waited for an instance's
// lock and didn't get it. It names the removal only when the marker already
// says removing, because the lock can't say who holds it.
func BusyError(instancePath string, lockErr error) error {
	name := removal.ScrubEvidence(filepath.Base(instancePath), 80)
	why := "is busy (removal or apply in progress)"
	if st, err := workspace.LoadState(instancePath); err == nil && st.EffectiveLifecycle() == workspace.LifecycleRemoving {
		why = "is being removed (a removal is in progress)"
	}
	return fmt.Errorf("instance %s %s: %s", name, why, removal.ScrubEvidence(instancelock.Reason(lockErr), 200))
}
