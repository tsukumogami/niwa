package removal

import (
	"errors"
	"time"
)

// ProcessInfo is one process as the operating system describes it at the
// moment of the read: what niwa helper checks a process against and takes a
// pid record's fields from. Start is read the way the pass's listing reads
// it, so a record made from it matches the process's entry in a listing.
type ProcessInfo struct {
	PID, PPID int
	Start     time.Time
	// Cwd is the working directory as the OS reports it.
	Cwd string
	// Command is the program the process runs: the first word of its
	// command line, or the kernel's short name when it has none. Never its
	// arguments.
	Command string
}

// ErrNoProcess means no process has the pid asked about.
var ErrNoProcess = errors.New("no such process")

// startFromTicks is a process's start time from the boot time and its start
// in clock ticks since boot, as /proc gives them. The listing and
// ReadProcess both go through it, so the two agree to the nanosecond.
func startFromTicks(bootTime time.Time, ticks uint64, ticksPerSec int64) time.Time {
	tps := uint64(ticksPerSec)
	return bootTime.Add(time.Duration(ticks/tps)*time.Second + time.Duration(ticks%tps)*time.Second/time.Duration(tps))
}
