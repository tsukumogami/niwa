package removal

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// BootTime is when the machine last started.
func BootTime() (time.Time, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, fmt.Errorf("reading kern.boottime: %w", err)
	}
	sec, nsec := tv.Unix()
	if sec <= 0 {
		return time.Time{}, errors.New("the kernel gave no boot time")
	}
	return time.Unix(sec, nsec), nil
}
