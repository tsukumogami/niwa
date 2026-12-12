package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/watch"
)

// LockWait is how long remove (and a re-install) waits for a running pass to
// release the pass lock.
const LockWait = 60 * time.Second

// lockPoll is how often the wait tries the lock again.
const lockPoll = time.Second

// LockTimeoutError is a pass that still held the lock when the wait ran
// out. The schedule is disarmed; running remove again finishes the job.
type LockTimeoutError struct {
	// Holder is the running pass's holder line, sanitized.
	Holder string
}

func (e *LockTimeoutError) Error() string {
	return fmt.Sprintf("a pass is still running after %s (%s)", LockWait, e.Holder)
}

// Locker takes the pass lock for a key without waiting.
type Locker func() (release func(), err error)

// KeyLocker is the pass lock of the workspace whose key is key.
func KeyLocker(home, key string, now func() time.Time) Locker {
	return func() (func(), error) {
		return watch.TakePassLockForKey(home, key, os.Getpid(), now())
	}
}

// WaitForLock takes the lock, trying again every second for up to wait while
// a pass holds it. It returns a *LockTimeoutError naming the holder when the
// wait runs out. A platform without file locking has no pass lock to wait
// for, and gets a no-op release.
func WaitForLock(lock Locker, clock Clock, wait time.Duration) (func(), error) {
	start := clock.Now()
	for {
		release, err := lock()
		switch {
		case err == nil:
			return release, nil
		case errors.Is(err, filelock.ErrLockUnsupported):
			return func() {}, nil
		case !errors.Is(err, filelock.ErrLockHeld):
			return nil, fmt.Errorf("taking the pass lock: %w", err)
		}
		if clock.Now().Sub(start) >= wait {
			return nil, &LockTimeoutError{Holder: watch.SanitizeErrorLine(watch.HolderFromLockError(err))}
		}
		clock.Sleep(lockPoll)
	}
}

// Remover runs remove's sequence for one driver: Disarm, so no new pass
// starts and a running one isn't stopped; take the pass lock, waiting up to
// LockWait; with it held, Unload and delete the record files. Every path is
// computed from spec's id, key and home.
type Remover struct {
	Driver Driver
	Clock  Clock
	// Lock takes the pass lock; nil when the schedule has no key (an
	// orphan unit), where there is no lock to take.
	Lock Locker
	// Wait overrides LockWait when positive.
	Wait time.Duration
}

// Remove runs the sequence. A *LockTimeoutError means the schedule is
// disarmed and nothing else was removed. *NotRegularError values joined into
// the error are paths left alone; everything else was removed.
func (rm Remover) Remove(ctx context.Context, spec Spec) error {
	clock := rm.Clock
	if clock == nil {
		clock = RealClock{}
	}
	if err := rm.Driver.Disarm(ctx, spec); err != nil {
		return fmt.Errorf("disarming the %s schedule: %w", rm.Driver.Name(), err)
	}
	if rm.Lock != nil {
		wait := rm.Wait
		if wait <= 0 {
			wait = LockWait
		}
		release, err := WaitForLock(rm.Lock, clock, wait)
		if err != nil {
			return err
		}
		defer release()
	}
	var errs []error
	if err := rm.Driver.Unload(ctx, spec); err != nil {
		errs = append(errs, err)
	}
	if err := RemoveRecordFiles(spec.Home, spec.Key); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
