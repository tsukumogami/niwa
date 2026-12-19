//go:build darwin

package filelock

import (
	"bytes"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// caseOnDisk returns p, an existing path with its symlinks resolved, in the
// letter case the file system stores it under: macOS opens /Users/me/Dev for
// /users/me/dev, and resolving symlinks keeps the case it was given. p comes
// back unchanged when the kernel doesn't name it, or names it as anything but
// p in another case.
func caseOnDisk(p string) string {
	fd, err := unix.Open(p, unix.O_EVTONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return p
	}
	defer unix.Close(fd)
	var buf [unix.PathMax]byte
	if _, _, errno := unix.Syscall(unix.SYS_FCNTL, uintptr(fd), unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return p
	}
	n := bytes.IndexByte(buf[:], 0)
	if n <= 0 {
		return p
	}
	if named := string(buf[:n]); strings.EqualFold(named, p) {
		return named
	}
	return p
}
