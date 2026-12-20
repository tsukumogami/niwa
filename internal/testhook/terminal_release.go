//go:build !niwa_functional

package testhook

// CallerTerminal returns false: in a release build only the terminal the
// process has counts.
func CallerTerminal() bool { return false }
