package removal

import "golang.org/x/sys/unix"

// readProcCommandOS reads the program and the first two words from the
// KERN_PROCARGS2 sysctl, which the kernel answers only for a process of the
// caller's own user (or for root).
func readProcCommandOS(pid int) (exe string, argv []string, err error) {
	if pid <= 0 {
		return "", nil, ErrNoProcess
	}
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, err
	}
	return parseProcArgs2Command(buf)
}
