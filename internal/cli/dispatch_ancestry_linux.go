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

// unreadableEnvHint ends the walk's reason for an unreadable environment.
// Linux returns a same-user process's environment unless the process is
// non-dumpable or a security module refuses it, so there is no common cause
// to name.
const unreadableEnvHint = ""

// procRoot is where the process table is mounted. Tests point it at a fake.
var procRoot = "/proc"

// readProcInfo reads one process from /proc. The parent pid must be read; the
// command line and executable are best effort. Another user's environment
// isn't readable (envForeign, from the effective uid in status); this user's
// that fails to read, as a non-dumpable process's does, is envUnreadable, and
// so is one whose owner couldn't be read. An empty environment that reads is
// a real one on Linux. Only the environment's variable names are kept: a
// value is never kept, logged or returned.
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
	} else if uid, ok := procEUID(dir); ok && uid != os.Geteuid() {
		info.Env = envForeign
	} else {
		info.Env = envUnreadable
	}
	return info, nil
}

// procEUID reads the effective uid from a /proc/<pid>/status file.
func procEUID(dir string) (int, bool) {
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(status), "\n") {
		if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
			f := strings.Fields(rest)
			if len(f) < 2 {
				return 0, false
			}
			uid, err := strconv.Atoi(f[1])
			return uid, err == nil
		}
	}
	return 0, false
}
