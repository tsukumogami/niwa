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
// under /proc/<pid>/task tell the two apart, and the first thread found
// running there answers for the process (niwa#1778). A thread that took a
// working directory or descriptors of its own isn't told apart.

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

// errWithheld means a process isn't niwa's to read: it belongs to another
// user, or runs as niwa's and refuses to have itself read. errUnclear
// means it is still there and one look couldn't tell whether it still runs.
var (
	errWithheld = errors.New("the process refuses the read")
	errUnclear  = errors.New("it is still there but gives no clear answer")
)

// readHeldAgain reads the working directory and open files of process pid,
// which started at ticks and whose /proc directory dir didn't give them in
// one read. ErrNoProcess means the process is gone, errWithheld that it isn't
// niwa's to read, and errUnclear that another look may tell more. Any other
// error means it is still there and can't be read.
func readHeldAgain(dir string, pid int, ticks uint64) (cwd string, files []string, err error) {
	st, err := readTaskStat(dir, pid)
	switch {
	case err != nil:
		return "", nil, err
	case st.ticks != ticks:
		return "", nil, ErrNoProcess
	}
	if st.ending {
		// Another user's process is settled before its threads are looked
		// at, so nothing it does with them can fail the listing.
		if err := readableByUser(dir, pid, ticks); err != nil {
			return "", nil, err
		}
	} else if _, err := procReadlink(filepath.Join(dir, "cwd")); errors.Is(err, fs.ErrPermission) {
		// The common case, a process that runs and isn't ours to read. An
		// ended thread of ours has no working directory to refuse.
		return "", nil, errWithheld
	}
	// A process that runs as niwa's user can still refuse the read, as a key
	// agent or a browser does that turned off reading of itself. It may well
	// work in an instance, and niwa can't know. That errWithheld is left out of
	// the listing too, whether its first thread lives or has ended, because
	// failing there would stop every removal on the machine for as long as one
	// such program runs. Any other unclear answer fails the listing.
	err = readRunning(dir, pid, ticks, func(from string) (whole bool, err error) {
		cwd, files, whole, err = readHeld(from, pid)
		return whole, err
	})
	if err != nil {
		return "", nil, err
	}
	return cwd, files, nil
}

// goneOrUnclear settles what it means that a file of process pid, or its list
// of threads, reads as gone. Only the stat of the process says that the
// process is gone: while a thread calls exec, the others can read so for a
// moment too. It returns ErrNoProcess when stat is gone or shows another start
// time than ticks, and errUnclear when the process is still there.
func goneOrUnclear(dir string, pid int, ticks uint64) error {
	st, err := readTaskStat(dir, pid)
	switch {
	case err != nil:
		return err
	case st.ticks != ticks:
		return ErrNoProcess
	}
	return errUnclear
}

// readableByUser returns nil when the user niwa runs as may read process pid's
// links, and errWithheld when not: root may, and otherwise the process's real,
// effective and saved user must all be that user. A process whose status is
// refused isn't readable, and one whose status reads as gone is
// goneOrUnclear's to settle.
func readableByUser(dir string, pid int, ticks uint64) error {
	euid := os.Geteuid()
	if euid == 0 {
		return nil
	}
	status, err := procReadFile(filepath.Join(dir, "status"))
	switch {
	case err == nil:
	case procVanished(err):
		return goneOrUnclear(dir, pid, ticks)
	case errors.Is(err, fs.ErrPermission):
		return errWithheld
	default:
		return fmt.Errorf("reading process %d user: %w", pid, err)
	}
	uids, err := parseStatusUids(status)
	if err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	for _, uid := range uids[:3] {
		if uid != uint32(euid) {
			return errWithheld
		}
	}
	return nil
}

// readRunning calls read with dir, the /proc directory of process pid, or
// with that of one of its threads, until something that runs answers. ticks is
// the process's start time. read says whether its answer is sure to be whole;
// one that isn't counts only from a process or thread that hasn't ended.
//
// ErrNoProcess means the process is gone: every thread has ended, or the pid
// is free or belongs to a process with another start time. A process whose
// stat shows it running isn't gone, whatever its other files answer.
// errWithheld means it runs and refuses the read, and errUnclear that another
// look may tell more. Any other error means the process is still there and
// can't be read.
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
			// It runs, but this read told nothing sure: read it again.
		case readErr == nil:
			return nil
		case procVanished(readErr):
			return errUnclear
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
	switch {
	case err != nil && procVanished(err):
		return goneOrUnclear(dir, pid, ticks)
	case err != nil:
		return err
	}
	var ended []int
	var refused error
	unclear := false
	for _, tid := range tids {
		thread := filepath.Join(taskDir, strconv.Itoa(tid))
		st, err := readThreadStat(taskDir, pid, tid)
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
		st, err = readThreadStat(taskDir, pid, tid)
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
	// and an ending thread starts none. A count of none is no proof: a stat
	// that catches the old first thread while an exec replaces it says so, and
	// a process that has ended counts its first thread until it is reaped.
	for _, tid := range ended {
		st, err := readThreadStat(taskDir, pid, tid)
		if errors.Is(err, ErrNoProcess) || (err == nil && !st.ending) {
			return errUnclear
		}
		if err != nil {
			return err
		}
	}
	if now.threads < 1 || now.threads > len(ended) {
		return errUnclear
	}
	return ErrNoProcess
}

// readThreadIDs lists the thread ids in a process's task directory.
func readThreadIDs(taskDir string, pid int) ([]int, error) {
	entries, err := procReadDir(taskDir)
	if err != nil {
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

// readTaskStat reads the stat file of process pid in its /proc directory dir.
// The kernel leaves it readable by every user to the end, except where /proc
// is mounted to hide other users' processes. ErrNoProcess means the process is
// gone, and errWithheld that its stat is refused.
func readTaskStat(dir string, pid int) (taskStat, error) {
	stat, err := readStat(dir, pid)
	if err != nil {
		return taskStat{}, err
	}
	return parseTaskStat(pid, stat)
}

// readThreadStat is readTaskStat for thread tid of process pid, whose task
// directory is taskDir. A thread that calls exec takes over the pid, and for a
// moment its stat shows that instead of tid. No thread tid is left then.
func readThreadStat(taskDir string, pid, tid int) (taskStat, error) {
	stat, err := readStat(filepath.Join(taskDir, strconv.Itoa(tid)), tid)
	if err != nil {
		return taskStat{}, err
	}
	if tid != pid && strings.HasPrefix(string(stat), strconv.Itoa(pid)+" (") {
		return taskStat{}, ErrNoProcess
	}
	return parseTaskStat(tid, stat)
}

func readStat(dir string, id int) ([]byte, error) {
	stat, err := procReadFile(filepath.Join(dir, "stat"))
	switch {
	case err == nil:
		return stat, nil
	case procVanished(err):
		return nil, ErrNoProcess
	case errors.Is(err, fs.ErrPermission):
		return nil, fmt.Errorf("%w: reading process %d status: %w", errWithheld, id, err)
	}
	return nil, fmt.Errorf("reading process %d status: %w", id, err)
}

func parseTaskStat(id int, stat []byte) (taskStat, error) {
	var st taskStat
	var err error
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
