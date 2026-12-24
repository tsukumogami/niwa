package removal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A Linux process whose first thread has ended while another runs reads as a
// zombie under /proc/<pid>: its state is Z, its working directory is gone and
// its descriptors and environment are refused. A process that has fully
// exited and isn't reaped yet reads exactly the same. Only the directories
// under /proc/<pid>/task tell the two apart, and a thread that still runs
// answers there for the whole process (niwa#1778).

const (
	// threadLooks is how often a process that gives no clear answer is looked
	// at, and threadPause the wait before each look after the first. A process
	// being killed can take a few looks to lose its threads. A listing waits
	// once for all such processes together.
	threadLooks = 10
	threadPause = 5 * time.Millisecond

	// runningReads is how often readRunning reads a process that runs but
	// fails the read, or answers it in part. One read can fall just before an
	// exec that brings the process's first thread back.
	runningReads = 3
)

// pauseThreads waits between two looks. A variable so a test can count the
// waits.
var pauseThreads = func() { time.Sleep(threadPause) }

// errWithheld means a process runs and refuses to have itself read. errUnclear
// means it is still there and one look couldn't tell whether it still runs.
var (
	errWithheld = errors.New("the process runs and refuses the read")
	errUnclear  = errors.New("its threads kept changing, so it can't be told whether it still runs")
)

// readHeldAgain reads the working directory and open files of process pid,
// which started at ticks and whose /proc directory dir didn't give them in
// one read. ok is false when the process is to be left out: it is gone, or it
// isn't niwa's to read. An error means the process is still there and gave no
// clear answer; one that is errUnclear is worth another look.
func readHeldAgain(dir string, pid int, ticks uint64) (cwd string, files []string, ok bool, err error) {
	st, err := readTaskStat(dir, pid)
	switch {
	case errors.Is(err, ErrNoProcess), errors.Is(err, fs.ErrPermission):
		return "", nil, false, nil
	case err != nil:
		return "", nil, false, err
	case st.ticks != ticks:
		return "", nil, false, nil
	}
	if st.ending {
		// Another user's process is settled before its threads are looked
		// at, so nothing it does with them can fail the listing.
		ours, err := readableByUser(dir, pid)
		if err != nil || !ours {
			return "", nil, false, err
		}
	} else if _, err := procReadlink(filepath.Join(dir, "cwd")); errors.Is(err, fs.ErrPermission) {
		// The common case, a process that runs and isn't ours to read. An
		// ended thread of ours has no working directory to refuse.
		return "", nil, false, nil
	}
	err = readRunning(dir, pid, ticks, func(from string) (whole bool, err error) {
		cwd, files, whole, err = readHeld(from, pid)
		return whole, err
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
		// left out, whether its first thread lives or has ended, because
		// failing here would stop every removal on the machine for as long as
		// one such program runs. Any other unclear answer fails the listing.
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

// readRunning calls read with dir, the /proc directory of process pid, or
// with that of one of its threads, until something that runs answers. ticks is
// the process's start time. read says whether its answer is sure to be whole;
// one that isn't counts only from a process or thread that hasn't ended.
//
// ErrNoProcess means the process is gone: every thread has ended, or the pid
// is free or belongs to a process with another start time. A process that runs
// and is reported gone by runningReads reads in a row counts as gone too, as a
// single such read did before threads were looked at. errWithheld means
// it runs and refuses the read, and errUnclear that another look may tell more.
// Any other error means the process is still there and can't be read.
func readRunning(dir string, pid int, ticks uint64, read func(from string) (whole bool, err error)) error {
	for reads := 1; ; reads++ {
		whole, readErr := read(dir)
		if readErr != nil && !procSkippable(readErr) {
			return readErr
		}
		st, err := readTaskStat(dir, pid)
		switch {
		case err != nil:
			return err
		case st.ticks != ticks:
			return ErrNoProcess
		case readErr == nil && whole:
			return nil
		case st.ending:
			return lookThroughThreads(dir, pid, ticks, read)
		case reads < runningReads:
		case readErr == nil:
			return nil
		case procVanished(readErr):
			return ErrNoProcess
		default:
			return fmt.Errorf("%w: %w", errWithheld, readErr)
		}
	}
}

// lookThroughThreads is readRunning for a process whose first thread has
// ended: one look through its threads.
func lookThroughThreads(dir string, pid int, ticks uint64, read func(from string) (whole bool, err error)) error {
	taskDir := filepath.Join(dir, "task")
	tids, err := readThreadIDs(taskDir, pid)
	if err != nil {
		return err
	}
	var ended []int
	var refused error
	unclear := false
	for _, tid := range tids {
		thread := filepath.Join(taskDir, strconv.Itoa(tid))
		st, err := readTaskStat(thread, tid)
		if errors.Is(err, ErrNoProcess) {
			continue
		}
		if err != nil {
			return err
		}
		if st.ending {
			ended = append(ended, tid)
			continue
		}
		_, readErr := read(thread)
		if readErr != nil && !procSkippable(readErr) {
			return readErr
		}
		// A thread that ended during the read refuses it, or answers with
		// files missing, so its answer counts only if it still runs.
		st, err = readTaskStat(thread, tid)
		switch {
		case errors.Is(err, ErrNoProcess):
		case err != nil:
			return err
		case st.ending:
			ended = append(ended, tid)
		case readErr == nil:
			// And only for the process asked about, not a later one that
			// has its pid.
			now, err := readTaskStat(dir, pid)
			if err == nil && now.ticks != ticks {
				err = ErrNoProcess
			}
			return err
		case errors.Is(readErr, fs.ErrPermission):
			refused = readErr
		default:
			unclear = true
		}
	}

	now, err := readTaskStat(dir, pid)
	switch {
	case err != nil:
		return err
	case now.ticks != ticks:
		return ErrNoProcess
	case refused != nil:
		return fmt.Errorf("%w: %w", errWithheld, refused)
	case unclear || !now.ending:
		// A thread that calls exec takes over the pid, which then runs
		// again.
		return errUnclear
	}
	// No thread answered, which isn't yet proof that all have ended: the
	// kernel cuts the list of threads short when one it is listing goes, and
	// an ending thread may have started another first. The process's own
	// count is the proof. The threads seen ending that are still there now
	// were all in that count, so when it is no higher there was no other,
	// and an ending thread starts none.
	for _, tid := range ended {
		st, err := readTaskStat(filepath.Join(taskDir, strconv.Itoa(tid)), tid)
		if errors.Is(err, ErrNoProcess) || (err == nil && !st.ending) {
			return errUnclear
		}
		if err != nil {
			return err
		}
	}
	if now.threads > len(ended) {
		return errUnclear
	}
	return ErrNoProcess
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

// taskStat is what the stat file of a process or thread says of it.
type taskStat struct {
	// ticks is its start time in clock ticks since boot.
	ticks uint64
	// threads is how many threads its process has, the ended ones that
	// aren't released yet included.
	threads int
	// ending is whether it has ended or begun to.
	ending bool
}

// readTaskStat reads the stat file of process or thread id in its /proc
// directory dir, which the kernel leaves readable by every user to the end.
// ErrNoProcess means it is gone.
func readTaskStat(dir string, id int) (taskStat, error) {
	stat, err := procReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		if procVanished(err) {
			return taskStat{}, ErrNoProcess
		}
		return taskStat{}, fmt.Errorf("reading process %d status: %w", id, err)
	}
	var st taskStat
	if _, st.ticks, err = parseProcStat(id, stat); err != nil {
		return taskStat{}, err
	}
	if st.ending, err = procStatExiting(id, stat); err != nil {
		return taskStat{}, err
	}
	// The count is field 20. parseProcStat has checked that field 22 is there.
	s := string(stat)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if st.threads, err = parseID(fields[17]); err != nil {
		return taskStat{}, fmt.Errorf("process %d status does not parse: threads %q", id, fields[17])
	}
	return st, nil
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
