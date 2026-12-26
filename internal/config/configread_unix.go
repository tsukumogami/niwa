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
func readConfigDirAgain(configDir string, limit time.Duration, read func(dir *os.Root) error) error {
	if _, err := os.Lstat(SnapshotLockPath(configDir)); err != nil {
		return ReadConfigDirLocked(configDir, read)
	}
	release, err := AcquireSnapshotLockWithin(configDir, limit)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfigDirBusy, err)
	}
	defer release()
	return ReadConfigDirLocked(configDir, read)
}
