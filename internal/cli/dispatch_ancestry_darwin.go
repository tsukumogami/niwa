//go:build darwin

package cli

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// unreadableEnvHint ends the walk's reason for an unreadable environment
// with the cause on this platform and the way out.
const unreadableEnvHint = "; macOS returns no environment for a binary shipped with the OS, such as /bin/zsh, /bin/bash, Terminal or a per-session sshd, which can't be told from one started with none, so a dispatch with one above it counts as an agent session; to keep an operator's standing, every same-user process above niwa has to be readable: a terminal app not shipped with macOS and a shell installed with a package manager"

// readProcInfo reads one process through sysctl: kern.proc.pid for the parent
// pid, command name and owner, kern.procargs2 for argv[0] and the environment
// it started with. Another user's environment isn't readable (envForeign).
// For this user's process, macOS returns a platform binary's arguments with
// no environment, which can't be told from a process started with none, so
// an environment that fails to read or reads empty is envUnreadable. Only
// the environment's variable names are kept: a value is never kept, logged
// or returned.
func readProcInfo(pid int) (procInfo, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return procInfo{}, err
	}
	if kp.Proc.P_pid != int32(pid) {
		return procInfo{}, fmt.Errorf("no such process")
	}
	info := procInfo{PPid: int(kp.Eproc.Ppid)}
	comm := kp.Proc.P_comm[:]
	if i := bytes.IndexByte(comm, 0); i >= 0 {
		comm = comm[:i]
	}
	info.Exe = string(comm)
	if raw, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
		info.Argv0, info.EnvNames = parseProcArgs2(raw)
	}
	switch {
	case int(kp.Eproc.Ucred.Uid) != os.Geteuid():
		info.Env = envForeign
	case len(info.EnvNames) == 0:
		info.Env = envUnreadable
	}
	return info, nil
}

// parseProcArgs2 reads a kern.procargs2 buffer: argc, the executable path,
// NUL padding, argc arguments, then the environment. It returns argv[0] and
// the environment's names only.
func parseProcArgs2(raw []byte) (argv0 string, envNames []string) {
	if len(raw) < 4 {
		return "", nil
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	rest := raw[4:]
	// The executable path, then the padding.
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return "", nil
	}
	rest = rest[i:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	for n := 0; n < argc; n++ {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return argv0, nil
		}
		if n == 0 {
			argv0 = string(rest[:j])
		}
		rest = rest[j+1:]
	}
	if j := bytes.Index(rest, []byte{0, 0}); j >= 0 {
		rest = rest[:j]
	}
	return argv0, envNamesOf(rest)
}
