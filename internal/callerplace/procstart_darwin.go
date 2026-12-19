//go:build darwin

package callerplace

import "time"

// procStartWall is the wall time a process started at, from its ProcInfo
// Start, which on this platform is microseconds since the Unix epoch.
func procStartWall(start uint64) (time.Time, bool) {
	return time.UnixMicro(int64(start)).UTC(), true
}

// procStartUnitsPerSecond is how many Start units make a second.
const procStartUnitsPerSecond = 1_000_000

// procStartDecimal reports whether a record's procStart may be the Start
// value itself written in decimal. Claude Code writes the start's wall time
// here.
const procStartDecimal = false

// formatProcStart is the procStart text Claude Code writes on this platform
// for a process that started at start: its wall time in UTC, as ps -o lstart
// prints it.
func formatProcStart(start uint64) string {
	t, _ := procStartWall(start)
	return t.Format(procStartLayoutPadded)
}
