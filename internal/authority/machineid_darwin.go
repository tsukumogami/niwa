//go:build darwin

package authority

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// MachineID is this host's identity: on macOS the host UUID gethostuuid
// returns, in its usual upper-case form. It is the value an
// [[instance_roles]] entry's host and the root binding's host are compared
// with.
func MachineID() (string, error) {
	var id [16]byte
	wait := unix.Timespec{Sec: 1}
	_, _, errno := unix.Syscall(unix.SYS_GETHOSTUUID, uintptr(unsafe.Pointer(&id[0])), uintptr(unsafe.Pointer(&wait)), 0)
	if errno != 0 {
		return "", fmt.Errorf("gethostuuid: %w", errno)
	}
	if id == [16]byte{} {
		return "", errors.New("gethostuuid gave an empty host UUID")
	}
	return fmt.Sprintf("%X-%X-%X-%X-%X", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16]), nil
}
