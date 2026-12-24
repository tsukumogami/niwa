package removal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// listTimeout bounds the one process listing a pass takes. A variable so a
// test can watch it fire without waiting ten seconds.
var listTimeout = 10 * time.Second

// Process is one running process as the listing saw it.
type Process struct {
	PID, PPID int
	// Start is when the process started. Together with PID it tells one
	// process from a later one that reused the PID.
	Start time.Time
	// Cwd is the working directory and Files the open files, as absolute
	// paths exactly as the OS reports them; links in them are never followed.
	Cwd   string
	Files []string
	// Instance and BuildTrees are filled by Attribute.
	Instance   string
	BuildTrees []string
}

// Listing is one pass's view of the running processes. A nil Listing, or one
// with Err set, decides nothing: no process can be said to be absent from it.
type Listing struct {
	Procs []Process
	Err   error
}

// ListProcesses takes the pass's process listing under its own short context.
// The calling process is left out. Any failure, a timeout or output that
// doesn't parse sets Err; a listing is never returned partial.
func (e *Env) ListProcesses(ctx context.Context) *Listing {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	procs, err := e.readProcesses(ctx)
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("process listing: %v: %w", ctx.Err(), err)
		}
		return &Listing{Err: err}
	}
	self := os.Getpid()
	kept := make([]Process, 0, len(procs))
	for _, p := range procs {
		if p.PID != self {
			kept = append(kept, p)
		}
	}
	return &Listing{Procs: kept}
}

// dirForms is a directory as given, cleaned, plus its canonical form when that
// differs, so a process path the OS reports through the resolved form (macOS
// reports /private/var for /var, and every name in the case it is stored in)
// still matches.
type dirForms struct {
	name  string
	forms []string
}

func formsOf(dir string) (dirForms, bool) {
	if dir == "" {
		return dirForms{}, false
	}
	clean := filepath.Clean(dir)
	d := dirForms{name: dir, forms: []string{clean}}
	if r := filelock.CanonicalPath(clean); r != clean {
		d.forms = append(d.forms, r)
	}
	return d, true
}

func formsOfAll(dirs []string) []dirForms {
	var out []dirForms
	for _, dir := range dirs {
		if d, ok := formsOf(dir); ok {
			out = append(out, d)
		}
	}
	return out
}

// contains reports whether p, cleaned but never resolved, is at or below one
// of d's forms. The comparison is by path component, so /a/b doesn't contain
// /a/bc.
func (d dirForms) contains(p string) bool {
	if p == "" {
		return false
	}
	p = filepath.Clean(p)
	for _, f := range d.forms {
		if within(p, f) {
			return true
		}
	}
	return false
}

func (d dirForms) containsAny(paths []string) bool {
	for _, p := range paths {
		if d.contains(p) {
			return true
		}
	}
	return false
}

// Attribute fills each process's Instance and BuildTrees. Instance is the
// instance directory its working directory sits in or, failing that, the
// first one (in the order given) holding one of its open files. BuildTrees is
// every build tree its working directory or an open file sits in. Both are
// reported as given in the arguments.
func (l *Listing) Attribute(instances []string, buildTrees []string) {
	if l == nil {
		return
	}
	inst := formsOfAll(instances)
	trees := formsOfAll(buildTrees)
	for i := range l.Procs {
		p := &l.Procs[i]
		p.Instance = ""
		p.BuildTrees = nil
		for _, d := range inst {
			if d.contains(p.Cwd) {
				p.Instance = d.name
				break
			}
		}
		if p.Instance == "" {
			for _, d := range inst {
				if d.containsAny(p.Files) {
					p.Instance = d.name
					break
				}
			}
		}
		for _, d := range trees {
			if d.contains(p.Cwd) || d.containsAny(p.Files) {
				p.BuildTrees = append(p.BuildTrees, d.name)
			}
		}
	}
}

// CwdWithin returns the processes whose working directory is dir or lies
// under it.
func (l *Listing) CwdWithin(dir string) []Process {
	if l == nil {
		return nil
	}
	d, ok := formsOf(dir)
	if !ok {
		return nil
	}
	var out []Process
	for _, p := range l.Procs {
		if d.contains(p.Cwd) {
			out = append(out, p)
		}
	}
	return out
}

// Within returns the processes whose working directory, or one of whose open
// files, is dir or lies under it.
func (l *Listing) Within(dir string) []Process {
	if l == nil {
		return nil
	}
	d, ok := formsOf(dir)
	if !ok {
		return nil
	}
	var out []Process
	for _, p := range l.Procs {
		if d.contains(p.Cwd) || d.containsAny(p.Files) {
			out = append(out, p)
		}
	}
	return out
}

// NewWithin returns the processes the later listing finds within laterDir
// (the working directory or an open file there) that the earlier listing
// didn't find within any of earlierDirs, told apart by PID and start time.
// earlierDirs names the instance in every form the earlier listing could
// report it in (as given and with its links resolved), so a process found
// there is the same process and not new whichever form the later listing
// reports it under. A later listing that is missing or failed is an
// error, and so is an earlier one: no process can be said to be absent
// from it.
func NewWithin(earlier *Listing, earlierDirs []string, later *Listing, laterDir string) ([]Process, error) {
	switch {
	case earlier == nil:
		return nil, errors.New("no earlier process listing was taken")
	case earlier.Err != nil:
		return nil, fmt.Errorf("the earlier process listing failed: %v", earlier.Err)
	case later == nil:
		return nil, errors.New("no process listing was taken")
	case later.Err != nil:
		return nil, fmt.Errorf("the process listing failed: %v", later.Err)
	}
	seen := map[procKey]bool{}
	for _, dir := range earlierDirs {
		for _, p := range earlier.Within(dir) {
			seen[keyOf(p)] = true
		}
	}
	var out []Process
	for _, p := range later.Within(laterDir) {
		if !seen[keyOf(p)] {
			out = append(out, p)
		}
	}
	return out, nil
}

// procKey identifies one process across listings: a PID reused by a later
// process has a different start.
type procKey struct {
	pid  int
	sec  int64
	nsec int
}

func keyOf(p Process) procKey {
	return procKey{pid: p.PID, sec: p.Start.Unix(), nsec: p.Start.Nanosecond()}
}

// Changed returns the processes in later that earlier doesn't hold: a PID
// earlier lacks, or one earlier holds with a different start. A nil earlier
// holds nothing.
func Changed(earlier, later *Listing) []Process {
	if later == nil {
		return nil
	}
	seen := map[procKey]bool{}
	if earlier != nil {
		for _, p := range earlier.Procs {
			seen[keyOf(p)] = true
		}
	}
	var out []Process
	for _, p := range later.Procs {
		if !seen[keyOf(p)] {
			out = append(out, p)
		}
	}
	return out
}

// isDecimal reports whether s is a non-empty run of ASCII digits.
func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseID(s string) (int, error) {
	if !isDecimal(s) {
		return 0, fmt.Errorf("%q is not a process id", s)
	}
	return strconv.Atoi(s)
}

// acceptLsof decides whether an lsof run gave a listing. Exit 0 is a listing
// when its output parses. lsof exits 1 when it couldn't list some files and
// still prints what it could; that is accepted only when the output parses
// in full, every set complete, and otherwise the listing failed. Any other
// exit is no listing.
func acceptLsof(code int, out []byte) ([]Process, error) {
	switch code {
	case 0:
		return parseLsof(out)
	case 1:
		procs, err := parseLsof(out)
		if err != nil {
			return nil, fmt.Errorf("lsof exited 1 and its output does not parse in full: %v", err)
		}
		return procs, nil
	default:
		return nil, fmt.Errorf("lsof exited %d", code)
	}
}

// parseLsof reads lsof -n -P -w -F 0pRn output. With -F0 every field ends in
// NUL and every set ends in a newline after its last field. A process set is
// exactly p<pid> then R<ppid>; each file set after it is exactly f<fd> then
// n<name>. The file with fd cwd is the working directory; of the other names
// only absolute paths are kept, since lsof names pipes and sockets with
// other text. Anything else is an error.
func parseLsof(out []byte) ([]Process, error) {
	if len(out) == 0 {
		return nil, errors.New("process listing is empty")
	}
	if !bytes.HasSuffix(out, []byte("\x00\n")) {
		return nil, errors.New("process listing does not end a set")
	}
	var procs []Process
	seen := map[int]bool{}
	var cur *Process
	for _, set := range strings.Split(string(out[:len(out)-2]), "\x00\n") {
		fields := strings.Split(set, "\x00")
		for _, f := range fields {
			if f == "" || strings.Contains(f, "\n") {
				return nil, fmt.Errorf("process listing has a set that does not parse: %q", set)
			}
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("process listing has a set that does not parse: %q", set)
		}
		first, second := fields[0], fields[1]
		switch {
		case first[0] == 'p' && second[0] == 'R':
			pid, err := parseID(first[1:])
			if err != nil {
				return nil, fmt.Errorf("process listing: %v", err)
			}
			ppid, err := parseID(second[1:])
			if err != nil {
				return nil, fmt.Errorf("process listing: %v", err)
			}
			if seen[pid] {
				return nil, fmt.Errorf("process listing names process %d twice", pid)
			}
			seen[pid] = true
			procs = append(procs, Process{PID: pid, PPID: ppid})
			cur = &procs[len(procs)-1]
		case first[0] == 'f' && second[0] == 'n':
			if cur == nil {
				return nil, errors.New("process listing has a file before any process")
			}
			fd, name := first[1:], second[1:]
			if fd == "" {
				return nil, fmt.Errorf("process listing has a file with no descriptor: %q", set)
			}
			switch {
			case fd == "cwd":
				cur.Cwd = name
			case strings.HasPrefix(name, "/"):
				cur.Files = append(cur.Files, name)
			}
		default:
			return nil, fmt.Errorf("process listing has a set that does not parse: %q", set)
		}
	}
	return procs, nil
}

// parseBootTime reads the btime line of /proc/stat, the boot time in seconds
// since the epoch.
func parseBootTime(procStat []byte) (time.Time, error) {
	for _, line := range strings.Split(string(procStat), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok || key != "btime" {
			continue
		}
		value = strings.TrimSpace(value)
		if !isDecimal(value) {
			return time.Time{}, fmt.Errorf("boot time %q does not parse", value)
		}
		sec, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("boot time %q does not parse", value)
		}
		return time.Unix(sec, 0), nil
	}
	return time.Time{}, errors.New("no boot time in the system statistics")
}

// procReadFile, procReadlink and procReadDir are the reads niwa makes of a
// process's own files under /proc, procReadDir that of its list of threads. The
// list of its descriptors is read with os.ReadDir, not through these. Variables
// so a test can make one process vanish mid-read.
var (
	procReadFile = os.ReadFile
	procReadlink = os.Readlink
	procReadDir  = os.ReadDir
)

// procVanished reports whether a /proc read error can mean that the process
// exited while it was being read. Linux reports that as ENOENT or, for a read
// of a file already open, ESRCH. Only for the process's stat is it the answer:
// the others can read so while the process runs (see goneOrUnclear).
func procVanished(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

// procSkippable reports whether a /proc read error can mean that the process
// is gone or not ours to read. Such an error doesn't fail the listing by
// itself; for the working directory and descriptors, readHeldAgain settles
// what it means.
func procSkippable(err error) bool {
	return procVanished(err) || errors.Is(err, fs.ErrPermission)
}

// parseProcStat reads the parent PID (field 4) and start time in clock ticks
// since boot (field 22) from a /proc/<pid>/stat line. The command name in
// field 2 can hold spaces and parentheses, so fields are counted from after
// its last ')'.
func parseProcStat(pid int, stat []byte) (ppid int, startTicks uint64, err error) {
	s := strings.TrimSuffix(string(stat), "\n")
	head, _, ok := strings.Cut(s, " (")
	end := strings.LastIndexByte(s, ')')
	if !ok || end < 0 || head != strconv.Itoa(pid) {
		return 0, 0, fmt.Errorf("process %d status does not parse", pid)
	}
	fields := strings.Fields(s[end+1:])
	// fields[0] is field 3, so field n is fields[n-3].
	if len(fields) < 20 {
		return 0, 0, fmt.Errorf("process %d status does not parse", pid)
	}
	ppid, err = parseID(fields[1])
	if err != nil {
		return 0, 0, fmt.Errorf("process %d status does not parse: %v", pid, err)
	}
	if !isDecimal(fields[19]) {
		return 0, 0, fmt.Errorf("process %d status does not parse: start %q", pid, fields[19])
	}
	startTicks, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("process %d status does not parse: start %q", pid, fields[19])
	}
	return ppid, startTicks, nil
}

// readProc lists the processes in a /proc tree at root. A process that
// is gone by two looks at it, or whose working directory or descriptors aren't
// readable, is left out; any other error, or a status line that doesn't
// parse, fails the whole listing, and so does a process that is still there
// and gives no clear answer in threadLooks looks. One whose first thread has
// ended is read from a thread that still runs.
func readProc(root string, bootTime time.Time, ticksPerSec int64) ([]Process, error) {
	if ticksPerSec <= 0 {
		return nil, fmt.Errorf("clock ticks per second %d is not positive", ticksPerSec)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading the process table: %v", err)
	}
	var pids []int
	for _, ent := range entries {
		if !isDecimal(ent.Name()) {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil {
			continue
		}
		pids = append(pids, pid)
	}
	procs, gone, err := readPids(root, pids, bootTime, ticksPerSec)
	if err != nil {
		return nil, err
	}
	// A wrong "gone" would let an instance be removed under a process that
	// works in it, and the kernel can give one for a moment while a thread
	// calls exec. So every process that was in the table and reads as gone is
	// looked at a second time from the start, with nothing kept from the first
	// look, and only one that both looks say is gone is left out. One with
	// another start time by then is a later process under the same pid, or in a
	// rare case a thread of another process under it, and is listed as that.
	again, _, err := readPids(root, gone, bootTime, ticksPerSec)
	if err != nil {
		return nil, err
	}
	return append(procs, again...), nil
}

// readPids reads the processes pids in the /proc tree at root. gone holds
// those that read as gone. One that isn't niwa's to read is in neither result.
func readPids(root string, pids []int, bootTime time.Time, ticksPerSec int64) (procs []Process, gone []int, err error) {
	for look := 1; ; look++ {
		// The processes that gave no clear answer are looked at again
		// together, so the listing waits as long for many as for one.
		var unclear []int
		for _, pid := range pids {
			p, err := readProcOne(filepath.Join(root, strconv.Itoa(pid)), pid, bootTime, ticksPerSec)
			switch {
			case err == nil:
				procs = append(procs, p)
			case errors.Is(err, ErrNoProcess):
				gone = append(gone, pid)
			case errors.Is(err, errWithheld):
			case errors.Is(err, errUnclear):
				unclear = append(unclear, pid)
			default:
				return nil, nil, err
			}
		}
		if len(unclear) == 0 {
			return procs, gone, nil
		}
		if look == threadLooks {
			return nil, nil, fmt.Errorf("process %d%s after %d looks: %w",
				unclear[0], programName(filepath.Join(root, strconv.Itoa(unclear[0]))), look, errUnclear)
		}
		pids = unclear
		pauseThreads()
	}
}

// programName is the name in the stat file of a process, for a message to the
// person who has to find it, or nothing when that can't be read. The process
// can set the name itself, so it is quoted.
func programName(dir string) string {
	stat, err := procReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return ""
	}
	s := string(stat)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end <= open {
		return ""
	}
	return fmt.Sprintf(" (%q)", s[open+1:end])
}

// readProcOne reads one /proc/<pid> directory. ErrNoProcess means the process
// is gone, errWithheld that it isn't niwa's to read, and errUnclear that
// another look may tell more.
func readProcOne(dir string, pid int, bootTime time.Time, ticksPerSec int64) (Process, error) {
	stat, err := readStat(dir, pid)
	if err != nil {
		return Process{}, err
	}
	ppid, ticks, err := parseProcStat(pid, stat)
	if err != nil {
		return Process{}, err
	}
	cwd, files, whole, err := readHeld(dir, pid)
	if (err == nil && !whole) || (err != nil && procSkippable(err)) {
		// The process exited, isn't ours to read, or has lost only its first
		// thread.
		cwd, files, err = readHeldAgain(dir, pid, ticks)
	}
	if err != nil {
		return Process{}, err
	}
	start := startFromTicks(bootTime, ticks, ticksPerSec)
	return Process{PID: pid, PPID: ppid, Start: start, Cwd: cwd, Files: files}, nil
}

// readHeld reads the working directory and the open files of process pid from
// dir, its /proc directory or that of one of its threads. whole is false when
// files may be missing because the process or thread was ending. A failed read
// is returned as it came, for the caller to put to procSkippable.
func readHeld(dir string, pid int) (cwd string, files []string, whole bool, err error) {
	cwd, err = procReadlink(filepath.Join(dir, "cwd"))
	if err != nil {
		return "", nil, false, fmt.Errorf("reading process %d working directory: %w", pid, err)
	}
	fdDir := filepath.Join(dir, "fd")
	fds, err := os.ReadDir(fdDir)
	if err != nil {
		return "", nil, false, fmt.Errorf("reading process %d descriptors: %w", pid, err)
	}
	// One that is ending lists no descriptors, or loses those it listed.
	whole = len(fds) > 0
	for _, fd := range fds {
		target, err := procReadlink(filepath.Join(fdDir, fd.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			// The descriptor closed since the directory was read.
			whole = false
			continue
		}
		if err != nil {
			return "", nil, false, fmt.Errorf("reading process %d descriptor %s: %w", pid, fd.Name(), err)
		}
		// Pipes, sockets and anonymous inodes read as text like
		// socket:[123]; only paths are files.
		if strings.HasPrefix(target, "/") {
			files = append(files, target)
		}
	}
	return cwd, files, whole, nil
}
