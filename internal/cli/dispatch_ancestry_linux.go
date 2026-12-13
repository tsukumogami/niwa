//go:build linux

package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procRoot is where the process table is mounted. Tests point it at a fake.
var procRoot = "/proc"

// readProcInfo reads one process from /proc. The parent pid must be read; the
// command line, executable and environment are best effort (another user's
// are unreadable). Only the environment's variable names are kept: a value
// is never kept, logged or returned.
func readProcInfo(pid int) (procInfo, error) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return procInfo{}, err
	}
	// The command name in parentheses may hold spaces or ')', so the fields
	// are read after the last ')': state, then the parent pid.
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return procInfo{}, fmt.Errorf("malformed stat")
	}
	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 2 {
		return procInfo{}, fmt.Errorf("malformed stat")
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procInfo{}, fmt.Errorf("malformed stat: %w", err)
	}
	info := procInfo{PPid: ppid}
	if cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		if j := bytes.IndexByte(cmdline, 0); j >= 0 {
			cmdline = cmdline[:j]
		}
		info.Argv0 = string(cmdline)
	}
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
		info.Exe = exe
	}
	if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
		info.EnvNames = envNamesOf(env)
	}
	return info, nil
}
