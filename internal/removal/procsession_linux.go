package removal

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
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
//
// A process that is exiting refuses its own user too: once it gives up its
// memory, the kernel hands its /proc files to root (stat and status stay
// readable by every user), and a zombie stays that way until it is reaped.
// Root isn't refused, but reads an empty environment. Either answer is told
// apart by the stat read after it, and a process whose every thread has ended
// is returned as ErrNoProcess, since it is gone for every purpose the caller
// has (niwa#1500). One whose first thread alone has ended answers the same
// way, so its environment is then read from a thread that still runs
// (niwa#1778). Without that, SessionOwnsProcess's one caller, discard's hook
// wait (waitSessionProcesses in internal/cli), would be told that a process it
// goes on listing is gone, and would wait its full time.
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
	if err != nil && procVanished(err) {
		return processIdentity{}, ErrNoProcess
	}
	if errors.Is(err, fs.ErrPermission) || (err == nil && len(environ) == 0) {
		ticks, ending, statErr := readEnding(dir, pid)
		if errors.Is(statErr, ErrNoProcess) {
			return processIdentity{}, ErrNoProcess
		}
		if statErr == nil && ending {
			err = fromLiveThread(dir, pid, ticks, func(thread string) (err error) {
				environ, err = procReadFile(filepath.Join(thread, "environ"))
				return err
			})
		}
	}
	if err != nil {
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
