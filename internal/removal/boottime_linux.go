package removal

import (
	"fmt"
	"os"
	"time"
)

// BootTime is when the machine last started.
func BootTime() (time.Time, error) {
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, fmt.Errorf("reading the system statistics: %w", err)
	}
	return parseBootTime(stat)
}
