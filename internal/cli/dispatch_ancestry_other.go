//go:build !linux && !darwin

package cli

import "errors"

// readProcInfo has no process table to read on this platform, so the walk
// reads as unknown and dispatch counts the caller as an agent session.
func readProcInfo(int) (procInfo, error) {
	return procInfo{}, errors.New("this platform's process information isn't read")
}
