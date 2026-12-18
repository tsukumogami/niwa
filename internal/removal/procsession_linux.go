package removal

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// processStart reads a process's start time the way the listing reads it, so
// the two compare equal for the same process.
func processStart(pid int) (time.Time, error) {
	if pid <= 0 {
		return time.Time{}, ErrNoProcess
	}
	procStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, fmt.Errorf("reading the system statistics: %w", err)
	}
	boot, err := parseBootTime(procStat)
	if err != nil {
		return time.Time{}, err
	}
	stat, err := procReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		if procVanished(err) {
			return time.Time{}, ErrNoProcess
		}
		return time.Time{}, err
	}
	_, ticks, err := parseProcStat(pid, stat)
	if err != nil {
		return time.Time{}, err
	}
	return startFromTicks(boot, ticks, linuxTicksPerSec), nil
}

// readProcessIdentity reads a process's user ids from the Uid line of
// /proc/<pid>/status (real, effective, saved and file-system) and its
// environment from /proc/<pid>/environ. The kernel lets only the process's
// own user (or root) read the environment; any other read fails and is
// returned as an error.
func readProcessIdentity(pid int) (processIdentity, error) {
	if pid <= 0 {
		return processIdentity{}, ErrNoProcess
	}
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	status, err := procReadFile(filepath.Join(dir, "status"))
	if err != nil {
		if procVanished(err) {
			return processIdentity{}, ErrNoProcess
		}
		return processIdentity{}, err
	}
	uids, err := parseStatusUids(status)
	if err != nil {
		return processIdentity{}, err
	}
	environ, err := procReadFile(filepath.Join(dir, "environ"))
	if err != nil {
		if procVanished(err) {
			return processIdentity{}, ErrNoProcess
		}
		return processIdentity{}, err
	}
	var env []string
	for _, kv := range bytes.Split(environ, []byte{0}) {
		if len(kv) > 0 {
			env = append(env, string(kv))
		}
	}
	return processIdentity{uids: uids, env: env}, nil
}

// parseStatusUids reads the four user ids on the Uid line of a
// /proc/<pid>/status file.
func parseStatusUids(status []byte) ([]uint32, error) {
	for _, line := range strings.Split(string(status), "\n") {
		rest, ok := strings.CutPrefix(line, "Uid:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 4 {
			return nil, fmt.Errorf("the process status Uid line does not parse")
		}
		uids := make([]uint32, 0, 4)
		for _, f := range fields {
			u, err := strconv.ParseUint(f, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("the process status Uid line does not parse")
			}
			uids = append(uids, uint32(u))
		}
		return uids, nil
	}
	return nil, fmt.Errorf("the process status has no Uid line")
}
