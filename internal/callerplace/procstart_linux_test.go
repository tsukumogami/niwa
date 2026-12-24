//go:build linux

package callerplace

import (
	"errors"
	"os"
	"strconv"
	"testing"
)

// TestProcStartMatchesLinux: a record's procStart names the walked claude
// process when it is that process's start time field from
// /proc/<pid>/stat, or its wall time as ps -o lstart prints it in UTC; any
// other value doesn't.
func TestProcStartMatchesLinux(t *testing.T) {
	const start = 123456
	wall, ok := procStartWall(start)
	if !ok {
		t.Skip("no boot time in /proc/stat")
	}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{strconv.Itoa(start), true},
		{wall.Format(procStartLayoutPadded), true},
		{strconv.Itoa(start + 1), false},
		{wall.Add(-60e9).Format(procStartLayoutPadded), false},
		{"", false},
		{"yesterday", false},
	} {
		if got := procStartMatches(tc.text, start); got != tc.want {
			t.Errorf("procStartMatches(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// With no process table to read, a start is neither the same nor another, and
// a live process isn't gone.
func TestNoProcessTable(t *testing.T) {
	was := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = was })
	if got := CompareProcStart("Wed Dec 16 16:11:11 2026", 123456); got != StartUnknown {
		t.Errorf("CompareProcStart with no boot time = %v, want StartUnknown", got)
	}
	if _, err := ReadProc(os.Getpid()); err == nil || errors.Is(err, ErrNoProcess) {
		t.Errorf("ReadProc with no process table = %v", err)
	}
}
