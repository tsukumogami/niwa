//go:build unix

package config

// acquireGlobalConfigLock takes the exclusive flock on the config's lock file
// through the same poller the snapshot lock uses, bounded by
// globalConfigLockTimeout.
func acquireGlobalConfigLock(path string) (func(), error) {
	return acquireFileLock(GlobalConfigLockPath(path), snapshotLockNow().Add(globalConfigLockTimeout),
		func() error {
			globalConfigLockWaitHook(path)
			return nil
		},
		func() error { return globalConfigLockTimeoutError(path) })
}
