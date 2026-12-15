//go:build !linux && !darwin

package callerplace

import "errors"

// ReadProc has no process table to read on this platform, so the walk reads
// as unknown: dispatch counts the caller as an agent session, and placement
// never places it as a person.
func ReadProc(int) (ProcInfo, error) {
	return ProcInfo{}, errors.New("this platform's process information isn't read")
}

// readTerminal can't tell on this platform, so it says no terminal.
func readTerminal() bool { return false }
