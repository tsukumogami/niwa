package callerplace

import (
	"strconv"
	"strings"
	"time"
)

// Layouts of a session record's procStart, the process start time Claude
// Code writes as ps -o lstart prints it, in UTC (Wed Dec 16 16:11:11 2026).
// ps pads a one-digit day with a space; the match reads either spacing.
const (
	procStartLayoutPadded = "Mon Jan _2 15:04:05 2006"
	procStartLayout       = "Mon Jan 2 15:04:05 2006"
)

// StartMatch is what CompareProcStart says of a record's procStart.
type StartMatch int

const (
	// StartUnknown: the two can't be compared. The text is missing or in a
	// form niwa doesn't compare on this system, or the machine's boot time
	// couldn't be read.
	StartUnknown StartMatch = iota
	// StartSame: the text names the process's start.
	StartSame
	// StartOther: the text names another start.
	StartOther
)

// CompareProcStart compares a session record's procStart text with start, the
// ProcInfo Start of the process that has the record's number now, by
// procStartMatches' rules.
func CompareProcStart(text string, start uint64) StartMatch {
	switch {
	case procStartMatches(text, start):
		return StartSame
	case !procStartKnown(text):
		return StartUnknown
	}
	if _, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64); err != nil {
		if _, ok := procStartWall(start); !ok {
			return StartUnknown
		}
	}
	return StartOther
}

// ProcStartWall is the wall time a process started at, in UTC, from its
// ProcInfo Start; false when it can't be worked out.
func ProcStartWall(start uint64) (time.Time, bool) { return procStartWall(start) }

// procStartMatches reports whether a session record's procStart text names
// the start of the process whose ProcInfo Start is start: the start's wall
// time, to the second, or, where the platform's start value is one Claude
// Code may write as it stands, that value in decimal. A pid the system has
// given to a later process keeps an earlier claude process's record until
// Claude Code replaces it, and this is what tells the two apart. Text in any
// other form doesn't match.
func procStartMatches(text string, start uint64) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	if n, err := strconv.ParseUint(text, 10, 64); err == nil {
		return procStartDecimal && n == start
	}
	at, err := time.ParseInLocation(procStartLayout, strings.Join(strings.Fields(text), " "), time.UTC)
	if err != nil {
		return false
	}
	wall, ok := procStartWall(start)
	if !ok {
		return false
	}
	d := at.Sub(wall.Truncate(time.Second))
	return d >= -time.Second && d <= time.Second
}

// procStartKnown reports whether text is in a form procStartMatches compares
// on this platform. When it is, not matching means another process's start,
// except where this machine's boot time couldn't be read (procStartWall).
func procStartKnown(text string) bool {
	text = strings.TrimSpace(text)
	if _, err := strconv.ParseUint(text, 10, 64); err == nil {
		return procStartDecimal
	}
	_, err := time.Parse(procStartLayout, strings.Join(strings.Fields(text), " "))
	return err == nil
}

// stubProcStart is the start StubSessionRecord gives its claude process.
const stubProcStart uint64 = 1_797_000_000_000_000

// StubRecordProcStart is the procStart a session record written for
// StubSessionRecord's claude process holds, in the text this platform
// accepts.
func StubRecordProcStart() string { return formatProcStart(stubProcStart) }
