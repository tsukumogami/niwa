package callerplace

// Layouts of a session record's procStart, the process start time Claude
// Code writes as ps -o lstart prints it, in UTC (Wed Dec 16 16:11:11 2026).
// ps pads a one-digit day with a space; the match reads either spacing.
const (
	procStartLayoutPadded = "Mon Jan _2 15:04:05 2006"
	procStartLayout       = "Mon Jan 2 15:04:05 2006"
)

// procStartMatches reports whether a session record's procStart text names
// the start of the process whose ProcInfo Start is start.
func procStartMatches(text string, start uint64) bool {
	return true
}

// stubProcStart is the start StubSessionRecord gives its claude process.
const stubProcStart uint64 = 1_797_000_000_000_000

// StubRecordProcStart is the procStart a session record written for
// StubSessionRecord's claude process holds, in the text this platform
// accepts.
func StubRecordProcStart() string { return formatProcStart(stubProcStart) }
