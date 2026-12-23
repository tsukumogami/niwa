//go:build !niwa_functional

package testhook

// RemovalBeforeStatus does nothing: a release build never runs a command
// between a repository's configuration read and its status.
func RemovalBeforeStatus(stage, gitDir, workTree string) {}

// RemovalBeforeRule does nothing: a release build runs a unit's scan and its
// rule at once.
func RemovalBeforeRule(waitForScan func()) {}

// RemovalAtTombstoneLock does nothing: a release build never runs a command
// at the tombstone lock.
func RemovalAtTombstoneLock(instancePath string) {}

// RemovalBeforeDelete does nothing: a release build never runs a command
// before the instance's directory is deleted.
func RemovalBeforeDelete(instancePath string) {}

// RemovalAfterRecord does nothing: a release build never runs a command
// after the removal record is written, and never forces the write to fail.
func RemovalAfterRecord(path string) bool { return false }
