//go:build !unix

package config

import "time"

// AcquireSnapshotLockWithin is a no-op where flock isn't available. Refreshes on
// these platforms are unserialized, as they were before the lock existed.
func AcquireSnapshotLockWithin(string, time.Duration) (func(), error) {
	return func() {}, nil
}
