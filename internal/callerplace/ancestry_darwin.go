//go:build darwin

package callerplace

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// ttyPath is the controlling terminal's device. Tests point it elsewhere.
var ttyPath = "/dev/tty"

// nodev is NODEV, the e_tdev of a process with no controlling terminal.
const nodev = -1

// ReadProc reads one process through sysctl: kern.proc.pid for the parent
// pid, start time, command name and owner, kern.procargs2 for the executable
// path, argv[0] and the environment it started with. Only the environment's
// variable names are kept: a value is never kept, logged or returned.
//
// kern.procargs2 fails for another user's process, whose names are then
// absent. For this user's own process a failure marks it EnvUnreadable. An
// answer that ends before its arguments do counts as not read too. (The OS
// returns a signed system binary's arguments without its environment, with no
// error; that process reads as one that started with nothing set.)
//
// The error matches ErrNoProcess when no process has the id.
func ReadProc(pid int) (ProcInfo, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return ProcInfo{}, noProcess(pid, err)
	}
	if kp.Proc.P_pid != int32(pid) {
		return ProcInfo{}, noProcess(pid, fmt.Errorf("no such process"))
	}
	st := kp.Proc.P_starttime
	info := ProcInfo{PPid: int(kp.Eproc.Ppid), Start: uint64(st.Sec)*1_000_000 + uint64(st.Usec)}
	comm := kp.Proc.P_comm[:]
	if i := bytes.IndexByte(comm, 0); i >= 0 {
		comm = comm[:i]
	}
	info.Comm = string(comm)
	info.Exe = info.Comm
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		if withheldFromSameUser(kp, os.Geteuid()) {
			info.Withheld = true
		} else {
			info.EnvUnreadable = true
		}
		return info, nil
	}
	exe, argv0, names, whole := parseProcArgs2(raw)
	info.EnvUnreadable = !whole
	if exe != "" {
		info.Exe = exe
	}
	info.Argv0, info.EnvNames = argv0, names
	return info, nil
}

// withheldFromSameUser reports whether the OS withholds kp's arguments and
// environment from the processes of user euid: another user's process. The walk
// skips it, after its command name is checked. Root reads every user's.
func withheldFromSameUser(kp *unix.KinfoProc, euid int) bool {
	return euid != 0 && kp.Eproc.Ucred.Uid != uint32(euid)
}

// parseProcArgs2 reads a kern.procargs2 buffer: argc, the executable path,
// NUL padding, argc arguments, then the environment. It returns the
// executable path, argv[0] and the environment's names only. whole is false
// when the buffer ends before its arguments do. A buffer that ends with them
// is whole, and holds no environment.
func parseProcArgs2(raw []byte) (exe, argv0 string, envNames []string, whole bool) {
	if len(raw) < 4 {
		return "", "", nil, false
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	rest := raw[4:]
	// The executable path, then the padding.
	i := bytes.IndexByte(rest, 0)
	if i <= 0 {
		return "", "", nil, false
	}
	exe = string(rest[:i])
	rest = rest[i:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	for n := 0; n < argc; n++ {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return exe, argv0, nil, false
		}
		if n == 0 {
			argv0 = string(rest[:j])
		}
		rest = rest[j+1:]
	}
	if j := bytes.Index(rest, []byte{0, 0}); j >= 0 {
		rest = rest[:j]
	}
	return exe, argv0, envNamesOf(rest), true
}

// readTerminal reports whether this process has a controlling terminal: its
// e_tdev names a device and the terminal device opens.
func readTerminal() bool {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	if err != nil {
		return false
	}
	if tdev := kp.Eproc.Tdev; tdev == 0 || tdev == nodev {
		return false
	}
	f, err := os.OpenFile(ttyPath, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}
