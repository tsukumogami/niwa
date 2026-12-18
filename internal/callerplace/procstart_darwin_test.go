//go:build darwin

package callerplace

import (
	"testing"
	"time"
)

// TestProcStartMatchesDarwin: Claude Code writes a process's start as ps -o
// lstart prints it in UTC, to the second. A record names the walked claude
// process only when that text is the process's own start; the same time read
// in another zone, a time a few seconds off and a decimal start value don't.
func TestProcStartMatchesDarwin(t *testing.T) {
	start := uint64(time.Date(2026, 12, 16, 16, 11, 11, 400_000_000, time.UTC).UnixMicro())
	single := uint64(time.Date(2026, 12, 6, 9, 1, 2, 0, time.UTC).UnixMicro())
	for _, tc := range []struct {
		text  string
		start uint64
		want  bool
	}{
		{"Wed Dec 16 16:11:11 2026", start, true},
		{formatProcStart(start), start, true},
		{"Sun Dec  6 09:01:02 2026", single, true},
		{"Sun Dec 6 09:01:02 2026", single, true},
		{"Wed Dec 16 11:11:11 2026", start, false},
		{"Wed Dec 16 16:11:15 2026", start, false},
		{"Wed Dec 16 16:11:11 2025", start, false},
		{"1797000000000000", 1_797_000_000_000_000, false},
		{"", start, false},
		{"yesterday", start, false},
	} {
		if got := procStartMatches(tc.text, tc.start); got != tc.want {
			t.Errorf("procStartMatches(%q, %d) = %v, want %v", tc.text, tc.start, got, tc.want)
		}
	}
}
