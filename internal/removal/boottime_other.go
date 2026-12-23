//go:build !linux && !darwin

package removal

import (
	"errors"
	"time"
)

// BootTime has no reader to call here.
func BootTime() (time.Time, error) {
	return time.Time{}, errors.New("no boot time on this platform")
}
