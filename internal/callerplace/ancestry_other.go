//go:build !linux && !darwin

package callerplace

// ReadProc has no process table to read on this platform, so the walk reads
// as unknown: placement never places the caller as a person, and WhoseAct
// takes it as the person's unless its own environment shows an agent.
func ReadProc(int) (ProcInfo, error) {
	return ProcInfo{}, ErrUnsupported
}

// readTerminal can't tell on this platform, so it says no terminal.
func readTerminal() bool { return false }
