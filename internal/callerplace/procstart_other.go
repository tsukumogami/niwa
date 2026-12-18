//go:build !linux && !darwin

package callerplace

import "time"

// procStartWall has no process start time to read on this platform.
func procStartWall(uint64) (time.Time, bool) { return time.Time{}, false }

// procStartUnitsPerSecond: no start value is read on this platform.
const procStartUnitsPerSecond = 1

// procStartDecimal: no start value is read on this platform.
const procStartDecimal = false

// formatProcStart has no procStart text to give on this platform.
func formatProcStart(uint64) string { return "" }
