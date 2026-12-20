//go:build !linux && !darwin

package cli

import "errors"

// watcherProcess can't read another process here, so no watcher is
// replaced.
func watcherProcess(pid int) (string, []string, error) {
	return "", nil, errors.New("reading another process isn't supported on this system")
}
