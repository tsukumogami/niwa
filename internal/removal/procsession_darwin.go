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

// The two kernel reads, replaceable so a test can stand in for a process at a
// moment it can't hold a real one in.
var (
	// sysctlProc reads the process table's entries for a pid. The slice form
	// reports a process that no longer exists as an empty result.
	sysctlProc = func(pid int) ([]unix.KinfoProc, error) {
		return unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	}
	// sysctlProcArgs reads a process's arguments and environment.
	sysctlProcArgs = func(pid int) ([]byte, error) {
		return unix.SysctlRaw("kern.procargs2", pid)
	}
)

// Values from the kernel's sys/proc.h that golang.org/x/sys/unix doesn't
// define. TestProcHeaderValues compares them with the installed SDK's header.
const (
	// procZombie is SZOMB, the p_stat of a process that has exited and that
	// its parent hasn't reaped.
	procZombie = 5
	// procExitingFlag is P_WEXIT, the p_flag bit of a process working on its
	// exit.
	procExitingFlag = 0x2000
)

// readProcessEntry reads pid's entry in the process table, or ErrNoProcess
// when the table has none.
func readProcessEntry(pid int) (unix.KinfoProc, error) {
	kps, err := sysctlProc(pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return unix.KinfoProc{}, ErrNoProcess
		}
		return unix.KinfoProc{}, err
	}
	if len(kps) == 0 {
		return unix.KinfoProc{}, ErrNoProcess
	}
	if len(kps) != 1 || int(kps[0].Proc.P_pid) != pid {
		return unix.KinfoProc{}, fmt.Errorf("process %d: the kernel answered for another process", pid)
	}
	return kps[0], nil
}

// entryState is what a process table entry says of its process.
func entryState(kp unix.KinfoProc) processState {
	st := processState{ending: kp.Proc.P_stat == procZombie || kp.Proc.P_flag&procExitingFlag != 0}
	if sec, nsec := kp.Proc.P_starttime.Unix(); sec != 0 || nsec != 0 {
		st.start = time.Unix(sec, nsec)
	}
	return st
}

// readProcessState looks pid up in the process table for endedSince.
func readProcessState(pid int) (processState, error) {
	kp, err := readProcessEntry(pid)
	if err != nil {
		return processState{}, err
	}
	return entryState(kp), nil
}

// readProcessIdentity reads a process's user ids from the kernel process
// table (real, saved and effective) and its environment from the
// KERN_PROCARGS2 sysctl. The kernel answers that sysctl only for a process
// of the caller's own user (or for root); any other read fails and is
// returned as an error.
//
// That read can also fail for a process of the caller's own that is ending
// while it is still in the process table. So after a read that fails, or
// whose answer doesn't parse, the process table is read again, and a process
// that ended is returned as ErrNoProcess, since it is gone for every purpose
// the caller has (niwa#1773). A live process keeps the first error.
func readProcessIdentity(pid int) (processIdentity, error) {
	if pid <= 0 {
		return processIdentity{}, ErrNoProcess
	}
	kp, err := readProcessEntry(pid)
	if err != nil {
		return processIdentity{}, err
	}
	env, err := readProcessEnv(pid)
	if err != nil {
		if endedSince(pid, entryState(kp).start, readProcessState) {
			return processIdentity{}, ErrNoProcess
		}
		return processIdentity{}, err
	}
	e := kp.Eproc
	return processIdentity{uids: []uint32{e.Pcred.P_ruid, e.Pcred.P_svuid, e.Ucred.Uid}, env: env}, nil
}

// readProcessEnv reads the environment pid was started with.
func readProcessEnv(pid int) ([]string, error) {
	buf, err := sysctlProcArgs(pid)
	if err != nil {
		return nil, err
	}
	return parseProcArgs2(buf)
}
