package removal

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReadProcess reads one process from /proc: its parent and start time from
// stat, the way the listing reads them, its working directory from the cwd
// link (read, never followed) and its program from cmdline. A process that
// isn't there, or exits mid-read, is ErrNoProcess.
func (e *Env) ReadProcess(_ context.Context, pid int) (ProcessInfo, error) {
	if pid <= 0 {
		return ProcessInfo{}, ErrNoProcess
	}
	procStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return ProcessInfo{}, fmt.Errorf("reading the system statistics: %w", err)
	}
	boot, err := parseBootTime(procStat)
	if err != nil {
		return ProcessInfo{}, err
	}
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := procReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		if procVanished(err) {
			return ProcessInfo{}, ErrNoProcess
		}
		return ProcessInfo{}, fmt.Errorf("reading process %d status: %v", pid, err)
	}
	ppid, ticks, err := parseProcStat(pid, stat)
	if err != nil {
		return ProcessInfo{}, err
	}
	cwd, err := procReadlink(filepath.Join(dir, "cwd"))
	if err != nil {
		if procVanished(err) {
			return ProcessInfo{}, ErrNoProcess
		}
		return ProcessInfo{}, fmt.Errorf("reading process %d working directory: %v", pid, err)
	}
	cmdline, err := procReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		if procVanished(err) {
			return ProcessInfo{}, ErrNoProcess
		}
		return ProcessInfo{}, fmt.Errorf("reading process %d command line: %v", pid, err)
	}
	command, _, _ := bytes.Cut(cmdline, []byte{0})
	name := string(command)
	if name == "" {
		name = statComm(stat)
	}
	return ProcessInfo{
		PID:     pid,
		PPID:    ppid,
		Start:   startFromTicks(boot, ticks, linuxTicksPerSec),
		Cwd:     cwd,
		Command: name,
	}, nil
}

// statComm is the command name in field 2 of a /proc/<pid>/stat line, the
// text between the first '(' and the last ')'.
func statComm(stat []byte) string {
	s := string(stat)
	open := strings.IndexByte(s, '(')
	end := strings.LastIndexByte(s, ')')
	if open < 0 || end <= open {
		return ""
	}
	return s[open+1 : end]
}
