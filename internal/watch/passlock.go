package watch

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The pass lock serializes `niwa watch --once` passes in one workspace. Every
// pass takes it, hand-run or started by a timer, and a pass that finds it held
// skips rather than waiting: a pass is level-triggered, so a second pass that
// waited would only repeat what the holder just did, and waiting passes would
// pile up behind a hung one.
//
// The lock lives under ~/.niwa/locks, outside the workspace's .niwa/, for the
// reason the instance lock does: a config refresh replaces .niwa/ and would
// give a held lock a new inode.

// HungFloor is the shortest a holder must have run before a skipped pass warns
// that the holder may be hung.
const HungFloor = time.Hour

// PassLockPath is the workspace's pass lock, ~/.niwa/locks/w-<key>.lock, keyed
// as the workspace's host directory is (hostdir.WorkspaceKey), so install and
// remove can take the same lock.
func PassLockPath(home, workspaceRoot string) string {
	return PassLockPathForKey(home, hostdir.WorkspaceKey(workspaceRoot))
}

// PassLockPathForKey is the pass lock of the workspace whose key is key. A
// schedule's removal has only the key once the workspace is gone, so it
// locks by key; the path is the one PassLockPath gives for the root.
func PassLockPathForKey(home, key string) string {
	return filepath.Join(home, ".niwa", "locks", key+".lock")
}

// PassLockHolder is the holder line a pass writes into the lock file:
// "niwa watch --once (pid <pid>, started <RFC3339>)". A skipped pass shows it,
// and HolderStarted reads the start time back out of it.
func PassLockHolder(pid int, started time.Time) string {
	return fmt.Sprintf("niwa watch --once (pid %d, started %s)", pid, started.UTC().Format(time.RFC3339))
}

// TakePassLock takes the workspace's pass lock without waiting. It returns the
// release on success. When another pass holds it the error wraps
// filelock.ErrLockHeld (HolderFromLockError names the holder); on a platform
// without flock it wraps filelock.ErrLockUnsupported.
func TakePassLock(home, workspaceRoot string, pid int, started time.Time) (func(), error) {
	return TakePassLockForKey(home, hostdir.WorkspaceKey(workspaceRoot), pid, started)
}

// TakePassLockForKey is TakePassLock for the workspace whose key is key.
func TakePassLockForKey(home, key string, pid int, started time.Time) (func(), error) {
	return filelock.TryFileLock(PassLockPathForKey(home, key), PassLockHolder(pid, started))
}

// DecideLockHolder is the holder line niwa watch decide writes into the pass
// lock: "niwa watch decide <handle> (pid <pid>, started <RFC3339>)". It ends
// the way a pass's line does, so a skipped pass's hung check reads its start
// time too.
func DecideLockHolder(handle string, pid int, started time.Time) string {
	return fmt.Sprintf("niwa watch decide %s (pid %d, started %s)", handle, pid, started.UTC().Format(time.RFC3339))
}

// TakePassLockAs takes the workspace's pass lock without waiting, writing
// holder as the holder line. Its errors are TakePassLock's.
func TakePassLockAs(home, workspaceRoot, holder string) (func(), error) {
	return filelock.TryFileLock(PassLockPath(home, workspaceRoot), holder)
}

// HolderFromLockError returns the holder line carried by a TakePassLock error
// that wraps filelock.ErrLockHeld, or "" for any other error. filelock words
// that error "<ErrLockHeld> by <holder>", with the holder's control characters
// already removed, so the holder is what follows that prefix.
func HolderFromLockError(err error) string {
	if err == nil || !errors.Is(err, filelock.ErrLockHeld) {
		return ""
	}
	_, holder, ok := strings.Cut(err.Error(), filelock.ErrLockHeld.Error()+" by ")
	if !ok {
		return ""
	}
	return holder
}

// holderStartedRE matches the start time at the end of a pass holder line.
var holderStartedRE = regexp.MustCompile(`started ([^()\s]+)\)$`)

// HolderStarted reads the start time out of a pass holder line. It reports
// false when the line isn't one a pass wrote (another command's holder, or the
// "another niwa command" placeholder filelock gives before a holder line is
// written), so the caller treats the holder as not hung.
func HolderStarted(holder string) (time.Time, bool) {
	m := holderStartedRE.FindStringSubmatch(holder)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, m[1])
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// HungThreshold is how long a holder may run before a skipped pass warns about
// it: two intervals or HungFloor, whichever is longer. An interval of zero (no
// schedule installed) gives HungFloor. It takes the interval as an input so a
// scheduled pass can pass its schedule's interval without changing the skip
// path.
func HungThreshold(interval time.Duration) time.Duration {
	if 2*interval > HungFloor {
		return 2 * interval
	}
	return HungFloor
}

// FormatHeld renders how long a holder has held the lock, to the minute, as
// "3h12m" (or "45m" under an hour).
func FormatHeld(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int(d / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}

// SkipLine is the line a pass that found the lock held prints, and whether it
// is the hung-holder warning (which goes to standard error) rather than the
// plain skip (standard output). threshold is HungThreshold's answer; a holder
// whose start time can't be read is never called hung.
func SkipLine(holder string, now time.Time, threshold time.Duration) (line string, warning bool) {
	if started, ok := HolderStarted(holder); ok {
		if held := now.Sub(started); held > threshold {
			return fmt.Sprintf("niwa watch: warning: a pass has held this workspace for %s (%s); skipped", FormatHeld(held), holder), true
		}
	}
	return fmt.Sprintf("niwa watch: another pass is running in this workspace (%s); skipped", holder), false
}
