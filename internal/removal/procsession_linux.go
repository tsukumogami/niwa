package removal

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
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
//
// A process that is exiting refuses its own user too: once it gives up its
// memory, the kernel hands its /proc files to root (stat and status stay
// readable by every user), and a zombie stays that way until it is reaped. A refused read is
// told apart by the stat read after it, and an exiting process is returned
// as ErrNoProcess, since it is gone for every purpose the caller has
// (niwa#1500). One live process reads the same for a moment: when a thread
// other than the leader of a multithreaded process calls exec, the old
// leader exits under the process's pid before the new program takes it
// over. SessionOwnsProcess's one caller, discard's hook wait
// (waitSessionProcesses in internal/cli), takes a gone answer as a reason to
// list the processes again on its next poll, and that poll lists the process
// anew, so the moment costs one more poll there.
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
		if procVanished(err) || (errors.Is(err, fs.ErrPermission) && procExiting(pid)) {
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

// pfExiting is PF_EXITING in the kernel flags word, field 9 of
// /proc/<pid>/stat. do_exit sets it before the process gives up its memory,
// and a zombie keeps it.
const pfExiting = 0x4

// procExiting reports whether the process is exiting or already gone, from a
// fresh read of /proc/<pid>/stat, which the kernel leaves readable by every
// user throughout. A stat that can't be read for any other reason, or
// doesn't parse, reports false, so the caller keeps the error it had.
func procExiting(pid int) bool {
	stat, err := procReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return procVanished(err)
	}
	exiting, err := procStatExiting(pid, stat)
	return err == nil && exiting
}

// procStatExiting reads the state (field 3) and the flags word (field 9) of a
// /proc/<pid>/stat line: a zombie (Z), a dead task (X or x) or one whose
// flags carry PF_EXITING is exiting. Fields are counted from after the
// command name's last ')', as parseProcStat counts them.
func procStatExiting(pid int, stat []byte) (bool, error) {
	s := strings.TrimSuffix(string(stat), "\n")
	head, _, ok := strings.Cut(s, " (")
	end := strings.LastIndexByte(s, ')')
	if !ok || end < 0 || head != strconv.Itoa(pid) {
		return false, fmt.Errorf("process %d status does not parse", pid)
	}
	fields := strings.Fields(s[end+1:])
	// fields[0] is field 3, so field n is fields[n-3].
	if len(fields) < 7 {
		return false, fmt.Errorf("process %d status does not parse", pid)
	}
	flags, err := strconv.ParseUint(fields[6], 10, 64)
	if err != nil {
		return false, fmt.Errorf("process %d status does not parse: flags %q", pid, fields[6])
	}
	switch fields[0] {
	case "Z", "X", "x":
		return true, nil
	}
	return flags&pfExiting != 0, nil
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
