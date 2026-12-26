//go:build unix

package config

import (
	"fmt"
	"os"
	"time"
)

// readConfigDirAgain waits up to limit for the snapshot lock of configDir and
// calls ReadConfigDirLocked while holding it. A refresh makes the lock's file
// before it moves configDir, so without that file there is nothing to wait
// for, and none is made here.
//
// A refresh also holds the lock while it fetches, with configDir in place. So
// when the lock isn't free in time, configDir is read once more without it, and
// a settled read counts.
func readConfigDirAgain(configDir string, limit time.Duration, read func(dir *os.Root) error) error {
	if _, err := os.Lstat(SnapshotLockPath(configDir)); err != nil {
		return ReadConfigDirLocked(configDir, read)
	}
	release, err := AcquireSnapshotLockWithin(configDir, limit)
	if err != nil {
		if settled, readErr := readConfigDirOnce(configDir, read); settled {
			return readErr
		}
		return fmt.Errorf("%w: %v", ErrConfigDirBusy, err)
	}
	defer release()
	return ReadConfigDirLocked(configDir, read)
}
