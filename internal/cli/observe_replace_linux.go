//go:build linux

package cli

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"syscall"
)

// watcherProcess reads what the replacement needs about process pid: the
// path its program can be run from again and its argument vector. The
// program is /proc/<pid>/exe, which still runs the binary the process
// started from after an upgrade has replaced or removed the file. A process
// that isn't the current user's is refused.
func watcherProcess(pid int) (exe string, argv []string, err error) {
	dir := "/proc/" + strconv.Itoa(pid)
	info, err := os.Stat(dir)
	if err != nil {
		return "", nil, fmt.Errorf("reading process %d: %w", pid, err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return "", nil, fmt.Errorf("process %d isn't yours", pid)
	}
	data, err := os.ReadFile(dir + "/cmdline")
	if err != nil {
		return "", nil, fmt.Errorf("reading process %d's command line: %w", pid, err)
	}
	for _, a := range bytes.Split(bytes.TrimRight(data, "\x00"), []byte{0}) {
		argv = append(argv, string(a))
	}
	return dir + "/exe", argv, nil
}
