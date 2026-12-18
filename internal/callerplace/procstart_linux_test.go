//go:build linux

package callerplace

import (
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
