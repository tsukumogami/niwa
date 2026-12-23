package removal

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// processStart reads a process's start time the way the listing reads it, so
// the two compare equal for the same process.
func processStart(pid int) (time.Time, error) {
	if pid <= 0 {
		return time.Time{}, ErrNoProcess
	}
	start, err := processStartTime(pid)
	if errors.Is(err, errProcessGone) {
		return time.Time{}, ErrNoProcess
	}
	return start, err
}

// readProcessIdentity reads a process's user ids from the kernel process
// table (real, saved and effective) and its environment from the
// KERN_PROCARGS2 sysctl. The kernel answers that sysctl only for a process
// of the caller's own user (or for root); any other read fails and is
// returned as an error.
func readProcessIdentity(pid int) (processIdentity, error) {
	if pid <= 0 {
		return processIdentity{}, ErrNoProcess
	}
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return processIdentity{}, ErrNoProcess
		}
		return processIdentity{}, err
	}
	if len(kps) == 0 {
		return processIdentity{}, ErrNoProcess
	}
	if len(kps) != 1 || int(kps[0].Proc.P_pid) != pid {
		return processIdentity{}, fmt.Errorf("process %d: the kernel answered for another process", pid)
	}
	e := kps[0].Eproc
	uids := []uint32{e.Pcred.P_ruid, e.Pcred.P_svuid, e.Ucred.Uid}
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return processIdentity{}, err
	}
	env, err := parseProcArgs2(buf)
	if err != nil {
		return processIdentity{}, err
	}
	return processIdentity{uids: uids, env: env}, nil
}
