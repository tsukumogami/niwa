//go:build linux

package callerplace

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// clockTicks is the kernel's USER_HZ, the unit of a /proc/<pid>/stat start
// time. niwa is built without cgo, so it can't ask sysconf; 100 is the
// value every mainstream Linux build uses.
const clockTicks = 100

// procStartWall is the wall time a process started at, from its ProcInfo
// Start, which on this platform is clock ticks since boot: the boot time in
// /proc/stat plus the ticks. false when the boot time can't be read.
func procStartWall(start uint64) (time.Time, bool) {
	f, err := os.Open(filepath.Join(procRoot, "stat"))
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && fields[0] == "btime" {
			boot, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil || boot <= 0 {
				return time.Time{}, false
			}
			ns := int64(start%clockTicks) * int64(time.Second) / clockTicks
			return time.Unix(boot+int64(start/clockTicks), ns).UTC(), true
		}
	}
	return time.Time{}, false
}

// procStartUnitsPerSecond is how many Start units make a second.
const procStartUnitsPerSecond = clockTicks

// procStartDecimal reports whether a record's procStart may be the Start
// value itself written in decimal, the start time field of
// /proc/<pid>/stat.
const procStartDecimal = true

// formatProcStart is a procStart text this platform accepts for a process
// that started at start: the start time field of /proc/<pid>/stat.
func formatProcStart(start uint64) string {
	return strconv.FormatUint(start, 10)
}
