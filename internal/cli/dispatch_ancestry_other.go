//go:build !linux && !darwin

package cli

import "errors"

// unreadableEnvHint: this platform's reader never gets as far as an
// environment, so the walk never names one.
const unreadableEnvHint = ""

// readProcInfo has no process table to read on this platform, so the walk
// reads as unknown and dispatch counts the caller as an agent session.
func readProcInfo(int) (procInfo, error) {
	return procInfo{}, errors.New("this platform's process information isn't read")
}
