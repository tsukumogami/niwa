//go:build niwa_functional

package testhook

import (
	"os"
	"sync/atomic"
)

// enabled is false until niwa's own command asks for the hooks.
var enabled atomic.Bool

// Enable turns the hooks on for the life of the process. Until it's called,
// every hook answers as its release twin does, whatever the environment holds:
// a build tag applies to a whole build, so a program that uses niwa as a
// library and is built with niwa_functional has this package's working half
// too, and a variable must not reach it there. The one caller outside a test
// is internal/cli, which the library never imports.
func Enable() { enabled.Store(true) }

// getenv reads a hook's variable, which is empty until Enable is called.
func getenv(name string) string {
	if !enabled.Load() {
		return ""
	}
	return os.Getenv(name)
}

// lookupenv is getenv for a hook that tells an empty variable from none.
func lookupenv(name string) (string, bool) {
	if !enabled.Load() {
		return "", false
	}
	return os.LookupEnv(name)
}
