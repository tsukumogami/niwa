//go:build !unix

package config

// acquireGlobalConfigLock is a no-op where flock isn't available. Writes to
// the user config on these platforms are unserialized, as they were before
// the lock existed.
func acquireGlobalConfigLock(string) (func(), error) {
	return func() {}, nil
}
