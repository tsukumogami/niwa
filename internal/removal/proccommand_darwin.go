package removal

import "golang.org/x/sys/unix"

// readProcWordsOS reads the program and the first n words from the
// KERN_PROCARGS2 sysctl, which the kernel answers only for a process of the
// caller's own user (or for root).
func readProcWordsOS(pid, n int) (exe string, argv []string, err error) {
	if pid <= 0 {
		return "", nil, ErrNoProcess
	}
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, err
	}
	return parseProcArgs2Words(buf, n)
}
