//go:build darwin

package cli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// watcherProcess reads what the replacement needs about process pid: the
// path of the program it was started from and its argument vector, from the
// kernel's kern.procargs2. A process that isn't the current user's is
// refused. When an upgrade replaced the file in place, the path runs the new
// binary, so the version read from it is the new one and the watcher reads
// as current: it is left alone, never replaced by mistake.
func watcherProcess(pid int) (exe string, argv []string, err error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", nil, fmt.Errorf("reading process %d: %w", pid, err)
	}
	if kp.Proc.P_pid != int32(pid) {
		return "", nil, fmt.Errorf("process %d is gone", pid)
	}
	if int(kp.Eproc.Ucred.Uid) != os.Getuid() {
		return "", nil, fmt.Errorf("process %d isn't yours", pid)
	}
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, fmt.Errorf("reading process %d's command line: %w", pid, err)
	}
	if len(raw) < 4 {
		return "", nil, errors.New("short kern.procargs2")
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	rest := raw[4:]
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return "", nil, errors.New("malformed kern.procargs2")
	}
	exe = string(rest[:i])
	rest = bytes.TrimLeft(rest[i:], "\x00")
	for len(argv) < argc && len(rest) > 0 {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			j = len(rest)
		}
		argv = append(argv, string(rest[:j]))
		if j == len(rest) {
			break
		}
		rest = rest[j+1:]
	}
	return exe, argv, nil
}
