package removal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A Linux process whose first thread has ended while another runs reads as a
// zombie under /proc/<pid>: its state is Z, its working directory is gone and
// its descriptors and environment are refused. A process that has fully
// exited and isn't reaped yet reads exactly the same. Only the directories
// under /proc/<pid>/task tell the two apart, and a thread that still runs
// answers there for the whole process (niwa#1778).

// threadLooks is how often fromLiveThread looks through a process's threads
// before it gives up on one whose threads change under each look.
const threadLooks = 3

// errWithheld means a process runs and refuses to have itself read.
var errWithheld = errors.New("the process runs and refuses the read")

// readHeldByThread reads the working directory and open files of process pid,
// which started at ticks and whose own /proc directory dir didn't give them,
// from a thread that still runs. ok is false when the process is to be left
// out: it is gone, or it isn't niwa's to read. An error means the process is
// still there and gave no clear answer.
func readHeldByThread(dir string, pid int, ticks uint64) (cwd string, files []string, ok bool, err error) {
	now, ending, err := readEnding(dir, pid)
	switch {
	case errors.Is(err, ErrNoProcess), errors.Is(err, fs.ErrPermission):
		return "", nil, false, nil
	case err != nil:
		return "", nil, false, err
	case now != ticks || !ending:
		// A later process under the same pid, or one that runs and isn't
		// ours to read.
		return "", nil, false, nil
	}
	// Another user's process is settled before its threads are looked at, so
	// nothing it does with them can fail the listing.
	ours, err := readableByUser(dir, pid)
	if err != nil || !ours {
		return "", nil, false, err
	}
	err = fromLiveThread(dir, pid, ticks, func(thread string) (err error) {
		cwd, files, err = readHeld(thread, pid)
		return err
	})
	switch {
	case err == nil:
		return cwd, files, true, nil
	case errors.Is(err, ErrNoProcess):
		return "", nil, false, nil
	case errors.Is(err, errWithheld):
		// The process runs as niwa's user and still refuses the read, as a
		// key agent or a browser does that turned off reading of itself. It
		// may well work in an instance, and niwa can't know. This one case is
		// left out, as it is while its first thread lives, because failing
		// here would stop every removal on the machine for as long as one
		// such program runs. Any other unclear answer fails the listing.
		return "", nil, false, nil
	}
	return "", nil, false, err
}

// readableByUser reports whether the user niwa runs as may read process pid's
// links: root may, and otherwise the process's real, effective and saved user
// must all be that user. A process that is gone, or whose status is refused,
// isn't.
func readableByUser(dir string, pid int) (bool, error) {
	euid := os.Geteuid()
	if euid == 0 {
		return true, nil
	}
	status, err := procReadFile(filepath.Join(dir, "status"))
	if err != nil {
		if procSkippable(err) {
			return false, nil
		}
		return false, fmt.Errorf("reading process %d user: %w", pid, err)
	}
	uids, err := parseStatusUids(status)
	if err != nil {
		return false, fmt.Errorf("process %d: %w", pid, err)
	}
	for _, uid := range uids[:3] {
		if uid != uint32(euid) {
			return false, nil
		}
	}
	return true, nil
}

// fromLiveThread calls read with the /proc directory of a thread of process
// pid that still runs, until one read succeeds. dir is the process's own
// directory, whose stat shows it ending, and ticks its start time.
//
// ErrNoProcess means the process is gone: every thread has ended, or the pid
// is free or belongs to a process with another start time. errWithheld means a
// thread runs and refuses the read. Any other error
// means the process is still there and gave no clear answer.
func fromLiveThread(dir string, pid int, ticks uint64, read func(thread string) error) error {
	for range threadLooks {
		done, err := lookThroughThreads(dir, pid, ticks, read)
		if done || err != nil {
			return err
		}
	}
	return fmt.Errorf("process %d: its threads changed under each of %d looks, so it can't be told whether it still runs", pid, threadLooks)
}

// lookThroughThreads is one look of fromLiveThread. done is true when a read
// succeeded; false with no error means the threads changed too much to say.
func lookThroughThreads(dir string, pid int, ticks uint64, read func(thread string) error) (done bool, err error) {
	taskDir := filepath.Join(dir, "task")
	tids, err := readThreadIDs(taskDir, pid)
	if err != nil {
		return false, err
	}
	seen := map[int]bool{}
	changed := false
	var refused error
	for _, tid := range tids {
		seen[tid] = true
		thread := filepath.Join(taskDir, strconv.Itoa(tid))
		runs, err := threadRuns(thread, tid)
		if err != nil {
			return false, err
		}
		if !runs {
			continue
		}
		readErr := read(thread)
		if readErr == nil {
			// The thread's answer counts only for the process asked about.
			_, err := stillEnding(dir, pid, ticks)
			return err == nil, err
		}
		if !procSkippable(readErr) {
			return false, readErr
		}
		// A thread that ends during the read fails it the same way.
		runs, err = threadRuns(thread, tid)
		switch {
		case err != nil:
			return false, err
		case !runs:
		case errors.Is(readErr, fs.ErrPermission):
			refused = readErr
		default:
			changed = true
		}
	}

	// No thread answered. One that ended may have started another first, so
	// the list is read again: an ended thread starts none, and a list with
	// nothing new holds only ended threads.
	again, err := readThreadIDs(taskDir, pid)
	if err != nil {
		return false, err
	}
	for _, tid := range again {
		if !seen[tid] {
			changed = true
		}
	}
	// A thread that calls exec takes over the pid, which then runs again.
	ending, err := stillEnding(dir, pid, ticks)
	switch {
	case err != nil:
		return false, err
	case refused != nil:
		return false, fmt.Errorf("%w: %w", errWithheld, refused)
	case changed || !ending:
		return false, nil
	}
	return false, ErrNoProcess
}

// readThreadIDs lists the thread ids in a process's task directory. The
// kernel says that directory doesn't exist only once the process is gone.
func readThreadIDs(taskDir string, pid int) ([]int, error) {
	entries, err := os.ReadDir(taskDir)
	if err != nil {
		if procVanished(err) {
			return nil, ErrNoProcess
		}
		return nil, fmt.Errorf("reading process %d threads: %w", pid, err)
	}
	tids := make([]int, 0, len(entries))
	for _, ent := range entries {
		tid, err := parseID(ent.Name())
		if err != nil {
			return nil, fmt.Errorf("reading process %d threads: %w", pid, err)
		}
		tids = append(tids, tid)
	}
	return tids, nil
}

// threadRuns reports whether the thread in dir is there and not ending.
func threadRuns(dir string, tid int) (bool, error) {
	_, ending, err := readEnding(dir, tid)
	if errors.Is(err, ErrNoProcess) {
		return false, nil
	}
	return err == nil && !ending, err
}

// stillEnding is readEnding for the process that started at ticks. A pid that
// now belongs to another process is ErrNoProcess.
func stillEnding(dir string, pid int, ticks uint64) (bool, error) {
	now, ending, err := readEnding(dir, pid)
	if err != nil {
		return false, err
	}
	if now != ticks {
		return false, ErrNoProcess
	}
	return ending, nil
}

// readEnding reads the start time, in clock ticks since boot, of the process
// or thread id in the /proc directory dir, and whether it is ending. The
// kernel leaves stat readable by every user to the end. ErrNoProcess means it
// is gone.
func readEnding(dir string, id int) (ticks uint64, ending bool, err error) {
	stat, err := procReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		if procVanished(err) {
			return 0, false, ErrNoProcess
		}
		return 0, false, fmt.Errorf("reading process %d status: %w", id, err)
	}
	if _, ticks, err = parseProcStat(id, stat); err != nil {
		return 0, false, err
	}
	ending, err = procStatExiting(id, stat)
	return ticks, ending, err
}

// pfExiting is PF_EXITING in the kernel flags word, field 9 of
// /proc/<pid>/stat. do_exit sets it before the process gives up its memory,
// and a zombie keeps it.
const pfExiting = 0x4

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
