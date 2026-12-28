package config

import "time"

// SetConfigReadWaitForTest shortens how long ReadConfigDir waits for a refresh,
// has waits called with the directory each time a read starts to wait, and
// returns the function that restores both.
//
// It exists for tests in other packages that hold a refresh for longer than the
// wait and count the reads that waited. Production code never calls it. waits
// may be called from several goroutines at once.
func SetConfigReadWaitForTest(wait time.Duration, waits func(configDir string)) (restore func()) {
	prevWait, prevWaits := configReadWait, configReadWaits
	configReadWait, configReadWaits = wait, waits
	return func() { configReadWait, configReadWaits = prevWait, prevWaits }
}
