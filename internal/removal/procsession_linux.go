package removal

import (
	"bytes"
	"errors"
	"fmt"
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
// Root isn't refused, but reads an empty environment, or no such process on
// newer kernels. Each of these is told apart by the stat read after it, and a
// process whose every thread has ended is returned as ErrNoProcess, since it
// is gone for every purpose the caller has (niwa#1500). One whose first thread
// alone has ended answers the same way, so its environment is then read from
// a thread that still runs (niwa#1778). Without that, SessionOwnsProcess's one
// caller, discard's hook wait (waitSessionProcesses in internal/cli), would be
// told that a process it goes on listing is gone, and would wait its full time.
//
// A live process can still read as gone for a moment while a thread of it calls
// exec. There is no second look for that here, as there is in readProc: the
// hook wait lists the processes again on its next poll, so it costs one poll.
func readProcessIdentity(pid int) (processIdentity, error) {
	if pid <= 0 {
		return processIdentity{}, ErrNoProcess
	}
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	status, err := procReadFile(filepath.Join(dir, "status"))
	for look := 1; err != nil && procVanished(err); look++ {
		// Only its stat says that a process is gone. That it is the same
		// process throughout is SessionOwnsProcess's to check.
		if _, err := readTaskStat(dir, pid); err != nil {
			return processIdentity{}, err
		}
		if look == threadLooks {
			return processIdentity{}, errUnclear
		}
		pauseThreads()
		status, err = procReadFile(filepath.Join(dir, "status"))
	}
	if err != nil {
		return processIdentity{}, err
	}
	uids, err := parseStatusUids(status)
	if err != nil {
		return processIdentity{}, err
	}
	environ, err := procReadFile(filepath.Join(dir, "environ"))
	if (err != nil && procSkippable(err)) || (err == nil && len(environ) == 0) {
		st, statErr := readTaskStat(dir, pid)
		if errors.Is(statErr, ErrNoProcess) {
			return processIdentity{}, ErrNoProcess
		}
		if err == nil {
			err = statErr
		}
		for look := 1; statErr == nil; look++ {
			err = readRunning(dir, pid, st.ticks, func(from string) (whole bool, err error) {
				environ, err = procReadFile(filepath.Join(from, "environ"))
				return len(environ) > 0, err
			})
			if !errors.Is(err, errUnclear) || look == threadLooks {
				break
			}
			pauseThreads()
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
