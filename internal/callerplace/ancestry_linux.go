//go:build linux

package callerplace

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// procRoot is where the process table is mounted. Tests point it at a fake.
var procRoot = "/proc"

// ttyPath is the controlling terminal's device. Tests point it elsewhere.
var ttyPath = "/dev/tty"

// statFields returns the fields of a /proc/<pid>/stat line after the command
// name. The name in parentheses may hold spaces or ')', so the fields are
// read after the last ')': index 0 is the state, 1 the parent pid, 4 the
// controlling terminal, 6 the kernel's flags and 19 the start time.
func statFields(stat []byte) ([]string, error) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return nil, fmt.Errorf("malformed stat")
	}
	return strings.Fields(string(stat[i+1:])), nil
}

// ReadProc reads one process from /proc. The parent pid and start time must
// be read; the command line, command name, executable and environment are
// best effort. Only the environment's variable names are kept: a value is
// never kept, logged or returned.
//
// An environment that can't be read is absent for another user's process
// and for one withheldFromSameUser says the kernel withholds from every
// process of this user. Any other process is this user's own to read, so a
// failed read marks it EnvUnreadable, and so does a withheld process whose
// command name and line are hidden too (hidepid), since then nothing about
// it can be checked.
//
// A process that ends while niwa reads it counts as not read: it is marked
// EnvUnreadable too, unless it is another user's.
//
// The error matches ErrNoProcess when no process has the id.
func ReadProc(pid int) (ProcInfo, error) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	ppid, start, _, err := readStat(dir)
	if err != nil {
		return ProcInfo{}, noProcess(pid, err)
	}
	info := ProcInfo{PPid: ppid, Start: start}
	namesRead := false
	if cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		namesRead = true
		if j := bytes.IndexByte(cmdline, 0); j >= 0 {
			cmdline = cmdline[:j]
		}
		info.Argv0 = string(cmdline)
	}
	if comm, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
		namesRead = true
		info.Comm = strings.TrimSuffix(string(comm), "\n")
	}
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
		info.Exe = exe
	}
	if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
		info.EnvNames = envNamesOf(env)
	} else {
		switch withheld, ok := withheldFromSameUser(dir); {
		case !ok:
			info.EnvUnreadable = true
		case withheld && !namesRead:
			info.Withheld = true
			info.EnvUnreadable = true
		case withheld:
			info.Withheld = true
		default:
			info.EnvUnreadable = true
		}
	}
	// Every file above was read after the first stat. If the pid was reused
	// in between, they may describe another process, so a start time that
	// changed makes the whole read fail, and the walk reads it as unknown.
	procReadHook(dir)
	_, again, ended, err := readStat(dir)
	if err != nil || again != start {
		changed := fmt.Errorf("process %d changed while it was read", pid)
		if err != nil {
			return ProcInfo{}, noProcess(pid, changed)
		}
		return ProcInfo{}, changed
	}
	if ended && !anotherUsers(dir) {
		info.EnvUnreadable = true
	}
	return info, nil
}

// procReadHook runs between a process's reads and the start time's re-check.
// Tests use it to replace the process mid-read.
var procReadHook = func(string) {}

// procOwner is the user a /proc/<pid> directory belongs to: the process's own,
// also once it has ended. Tests replace it.
var procOwner = func(dir string) (uint32, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("no owner")
	}
	return st.Uid, nil
}

// anotherUsers reports whether dir's process is another user's, which this
// one couldn't have read while it ran either. Root reads every user's.
func anotherUsers(dir string) bool {
	euid := os.Geteuid()
	if euid == 0 {
		return false
	}
	uid, err := procOwner(dir)
	return err == nil && uid != uint32(euid)
}

// flagExiting is PF_EXITING in a stat's flags field. The kernel sets it when a
// process starts to end, before its state changes, and never clears it.
const flagExiting = 0x4

// readStat reads a /proc/<pid> entry's parent pid and start time, and whether
// the process has ended or is ending.
func readStat(dir string) (ppid int, start uint64, ended bool, err error) {
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return 0, 0, false, err
	}
	fields, err := statFields(stat)
	if err != nil {
		return 0, 0, false, err
	}
	if len(fields) < 20 {
		return 0, 0, false, fmt.Errorf("malformed stat")
	}
	if ppid, err = strconv.Atoi(fields[1]); err != nil {
		return 0, 0, false, fmt.Errorf("malformed stat: %w", err)
	}
	if start, err = strconv.ParseUint(fields[19], 10, 64); err != nil {
		return 0, 0, false, fmt.Errorf("malformed stat: %w", err)
	}
	flags, err := strconv.ParseUint(fields[6], 10, 64)
	if err != nil {
		return 0, 0, false, fmt.Errorf("malformed stat: %w", err)
	}
	ended = fields[0] == "Z" || fields[0] == "X" || flags&flagExiting != 0
	return ppid, start, ended, nil
}

// withheldFromSameUser reports whether the kernel withholds dir's process
// from every process of this user, so a failed environment read says nothing
// about the process: true for another user's process, for a non-dumpable
// one (sshd's per-user session process is one; the kernel then shows the
// files in its /proc entry, though not the directory, as root's), and for
// one holding a capability this process lacks (the user's own
// `systemd --user` is one; reading it needs the capability too). Those are
// skipped by the walk, as another user's process always was, after their
// command name and argv[0] are checked. ok is false when it can't tell,
// which the caller reads as unreadable.
//
// What this leaves open: the command name and argv[0] that check reads are
// the process's own to rewrite (Node's process.title sets both), and once a
// process is withheld its exe link can't be read either, so the versioned
// install check can't fire. An agent that makes a process of its own
// non-dumpable and renames it is skipped, its variable names unread. The
// ancestors above it are still read. Only a sandbox closes this.
func withheldFromSameUser(dir string) (withheld, ok bool) {
	fi, err := os.Stat(filepath.Join(dir, "environ"))
	if err != nil {
		return false, false
	}
	st, isStat := fi.Sys().(*syscall.Stat_t)
	if !isStat {
		return false, false
	}
	if st.Uid != uint32(os.Geteuid()) {
		return true, true
	}
	theirs, err := permittedCaps(filepath.Join(dir, "status"))
	if err != nil {
		return false, false
	}
	ours, err := permittedCaps(filepath.Join(procRoot, "self", "status"))
	if err != nil {
		return false, false
	}
	return theirs&^ours != 0, true
}

// permittedCaps reads the CapPrm mask from a /proc status file.
func permittedCaps(path string) (uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, found := strings.CutPrefix(sc.Text(), "CapPrm:"); found {
			return strconv.ParseUint(strings.TrimSpace(v), 16, 64)
		}
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("no CapPrm line")
}

// readTerminal reports whether this process has a controlling terminal: its
// stat's tty_nr is non-zero and the terminal device opens.
func readTerminal() bool {
	stat, err := os.ReadFile(filepath.Join(procRoot, "self", "stat"))
	if err != nil {
		return false
	}
	fields, err := statFields(stat)
	if err != nil || len(fields) < 5 {
		return false
	}
	if tty, err := strconv.ParseInt(fields[4], 10, 64); err != nil || tty == 0 {
		return false
	}
	f, err := os.OpenFile(ttyPath, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}
