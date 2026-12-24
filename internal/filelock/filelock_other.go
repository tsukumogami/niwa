//go:build !unix

package filelock

import (
	"context"
	"time"
)

// TryFileLock has no lock to take here; see Unsupported.
func TryFileLock(path, holder string) (func(), error) {
	return Unsupported(path, holder)
}

// TryFileLockShared has no shared lock to take here either; see TryFileLock.
func TryFileLockShared(string) (func(), error) {
	return nil, ErrLockUnsupported
}

// WaitFileLock has no lock to wait for here either; see TryFileLock.
func WaitFileLock(context.Context, string, string, time.Duration) (func(), error) {
	return nil, ErrLockUnsupported
}

// ProbeFileLock has no lock to read here; see TryFileLock.
func ProbeFileLock(string) (bool, string, error) {
	return false, "", ErrLockUnsupported
}
