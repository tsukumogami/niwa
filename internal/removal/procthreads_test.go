package removal

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// endedLine is statLine for a process or thread that has ended.
func endedLine(id int, startTicks uint64) string {
	return endedLineOf(id, startTicks, 1)
}

// endedLineOf is endedLine for a process that still has that many threads.
func endedLineOf(id int, startTicks uint64, threads int) string {
	return fmt.Sprintf("%d (make) Z 500 0 0 0 -1 %d 0 0 0 0 0 0 0 0 20 0 %d 0 %d 0 0\n", id, pfExiting, threads, startTicks)
}

const (
	endedPID   = 501
	endedTicks = 7
)

// endedFirstThread builds a fake /proc tree holding process 500, which reads
// as usual, and process 501 of user uid, whose first thread has ended. It
// returns the tree's root and 501's directory; its other threads are the
// test's to add with fakeThread.
func endedFirstThread(t *testing.T, uid int) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	fakeProc(t, root, 500, statLine(500, "sh", 1, 1), "/", map[string]string{"0": "/dev/null"})
	dir = fakeProc(t, root, endedPID, endedLine(endedPID, endedTicks), "", nil)
	status := fmt.Sprintf("Name:\tmake\nUid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid)
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeThread(t, dir, endedPID, endedLine(endedPID, endedTicks), "")
	return root, dir
}

// fakeThread adds a thread to a fake process, with one open file when it has
// a working directory.
func fakeThread(t *testing.T, dir string, tid int, stat, cwd string) string {
	t.Helper()
	var fds map[string]string
	if cwd != "" {
		fds = map[string]string{"3": filepath.Join(cwd, "out.o")}
	}
	return fakeProc(t, filepath.Join(dir, "task"), tid, stat, cwd, fds)
}

// onProcRead calls f with the name of each /proc file about to be read, for
// the rest of the test. When f returns an error, the read fails with it.
func onProcRead(t *testing.T, f func(name string) error) {
	t.Helper()
	origFile, origLink := procReadFile, procReadlink
	t.Cleanup(func() { procReadFile, procReadlink = origFile, origLink })
	procReadFile = func(name string) ([]byte, error) {
		if err := f(name); err != nil {
			return nil, &fs.PathError{Op: "read", Path: name, Err: err}
		}
		return origFile(name)
	}
	procReadlink = func(name string) (string, error) {
		if err := f(name); err != nil {
			return "", &fs.PathError{Op: "readlink", Path: name, Err: err}
		}
		return origLink(name)
	}
}

func rewrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// wantListed reads the tree and checks that 501 is listed in cwd, or left out
// when cwd is empty, and that 500 is listed either way.
func wantListed(t *testing.T, root, cwd string) {
	t.Helper()
	got, err := readProc(root, time.Unix(0, 0), 100)
	if err != nil {
		t.Fatalf("the listing failed: %v", err)
	}
	if len(got) == 0 || got[0].PID != 500 {
		t.Fatalf("read %+v, want process 500 first", got)
	}
	if cwd == "" {
		if len(got) != 1 {
			t.Errorf("read %+v, want only process 500", got)
		}
		return
	}
	if len(got) != 2 {
		t.Fatalf("read %+v, want processes 500 and 501", got)
	}
	p := got[1]
	start := time.Unix(0, 0).Add(endedTicks * 10 * time.Millisecond)
	if p.PID != endedPID || p.PPID != 500 || !p.Start.Equal(start) || p.Cwd != cwd ||
		len(p.Files) != 1 || p.Files[0] != filepath.Join(cwd, "out.o") {
		t.Errorf("read %+v, want 501 of parent 500, started %v, in %s with its open file", p, start, cwd)
	}
}

// wantFailed reads the tree and checks that the listing fails with want.
func wantFailed(t *testing.T, root, want string) {
	t.Helper()
	got, err := readProc(root, time.Unix(0, 0), 100)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("read %+v with error %v, want an error with %q", got, err, want)
	}
}

// wantListedByALaterLook is wantListed for a process whose first look has to
// be unclear, which one wait shows. readProc looks again at a process that read
// as gone, and would list it from there too, but without a wait.
func wantListedByALaterLook(t *testing.T, root, cwd string) {
	t.Helper()
	pauses := countPauses(t)
	wantListed(t, root, cwd)
	if *pauses != 1 {
		t.Errorf("waited %d times, want once, after an unclear look", *pauses)
	}
}

func TestReadProcReadsAProcessFromAThreadThatStillRuns(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	fakeThread(t, dir, 601, endedLine(601, 8), "")
	fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
	wantListed(t, root, "/ws")
}

func TestReadProcLeavesOutAProcessWhoseEveryThreadEnded(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	fakeThread(t, dir, 601, endedLine(601, 8), "")
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
	wantListed(t, root, "")
}

// The kernel can leave a running thread out of the list it gives. The count
// in the process's own stat shows one is missing, so the list is read again.
func TestReadProcFindsAThreadMissingFromTheList(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
	first := filepath.Join(dir, "task", "501", "stat")
	reads := 0
	onProcRead(t, func(name string) error {
		// The second read of the first thread comes after the list and the
		// count, so the thread added here was missing from the list.
		if name == first {
			if reads++; reads == 2 {
				fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
			}
		}
		return nil
	})
	wantListedByALaterLook(t, root, "/ws")
}

// While an exec replaces the first thread, the process's stat can count no
// threads and the list be empty. That isn't a process that has ended.
func TestReadProcDoesNotTakeACountOfNoneForTheEnd(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 0))
	removeAll(t, filepath.Join(dir, "task", "501"))
	pauses := countPauses(t)
	onProcRead(t, func(name string) error {
		if *pauses == 1 {
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
			fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
			*pauses++
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// Only stat says that a process is gone. Any other file of it that is missing
// in the first look, while stat shows the same start time, is read again, and
// one that stays missing fails the listing.
func TestReadProcTakesOnlyStatForTheEnd(t *testing.T) {
	const running, ended = false, true
	cases := map[string]struct {
		firstThreadEnded bool
		file             string
	}{
		"working directory":            {running, "cwd"},
		"descriptor list":              {running, "fd"},
		"user":                         {ended, "status"},
		"thread list":                  {ended, "task"},
		"a thread's stat":              {ended, filepath.Join("task", "601", "stat")},
		"a thread's working directory": {ended, filepath.Join("task", "601", "cwd")},
		"a thread's descriptor list":   {ended, filepath.Join("task", "601", "fd")},
	}
	for name, c := range cases {
		for _, stays := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, stays missing %v", name, stays), func(t *testing.T) {
				if name == "user" && os.Geteuid() == 0 {
					t.Skip("root's reads don't depend on the process's user")
				}
				root, dir := endedFirstThread(t, os.Geteuid())
				if c.firstThreadEnded {
					rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
					fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
				} else {
					removeAll(t, dir)
					fakeProc(t, root, endedPID, statLine(endedPID, "make", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
				}
				file, away := filepath.Join(dir, c.file), filepath.Join(t.TempDir(), "away")
				if err := os.Rename(file, away); err != nil {
					t.Fatal(err)
				}
				orig := pauseThreads
				t.Cleanup(func() { pauseThreads = orig })
				pauses := 0
				pauseThreads = func() {
					if pauses++; pauses == 1 && !stays {
						if err := os.Rename(away, file); err != nil {
							t.Error(err)
						}
					}
				}
				if stays {
					wantFailed(t, root, "process 501 (\"make\") after 10 looks")
					return
				}
				wantListed(t, root, "/ws")
				if pauses != 1 {
					t.Errorf("waited %d times, want once", pauses)
				}
			})
		}
	}
}

// A process counts as gone only when two looks say so. In each case the first
// look wrongly says it, and the second, which starts over from the table of
// processes, finds it.
func TestReadProcFindsAProcessTheFirstLookTookForGone(t *testing.T) {
	// The reads of its stat that a look makes: before its files, before its
	// user, before its threads, and after one of them has answered.
	for read := 1; read <= 4; read++ {
		t.Run(fmt.Sprintf("stat read %d missing", read), func(t *testing.T) {
			root, dir := endedFirstThread(t, os.Geteuid())
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
			fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
			reads := 0
			onProcRead(t, func(name string) error {
				if name == filepath.Join(dir, "stat") {
					if reads++; reads == read {
						return syscall.ESRCH
					}
				}
				return nil
			})
			wantListed(t, root, "/ws")
			if reads != read+4 {
				t.Errorf("read its stat %d times, want %d: a second look from the start", reads, read+4)
			}
		})
	}
	// The kernel doesn't fill in a stat line in one step, so its thread count
	// can be older than the mark that the first thread has ended.
	t.Run("thread count too low", func(t *testing.T) {
		root, dir := endedFirstThread(t, os.Geteuid())
		reads := 0
		onProcRead(t, func(name string) error {
			if name == filepath.Join(dir, "task", "501", "stat") {
				if reads++; reads == 2 {
					rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
					fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
				}
			}
			return nil
		})
		wantListed(t, root, "/ws")
	})
}

// A thread that ended can go before the count is read. The count then fits
// the list although a running thread is missing from it.
func TestReadProcTrustsTheCountOnlyWhileTheEndedThreadsAreThere(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
	ended := fakeThread(t, dir, 601, endedLine(601, 8), "")
	looked := false
	onProcRead(t, func(name string) error {
		if name != filepath.Join(ended, "stat") {
			return nil
		}
		if !looked {
			looked = true
			return nil
		}
		removeAll(t, ended)
		fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
		return syscall.ESRCH
	})
	wantListedByALaterLook(t, root, "/ws")
}

// An exec can take over the pid once every thread was seen ending. The process
// then runs again, and that it did have only ended threads proves nothing.
func TestReadProcLooksAgainWhenTheProcessRunsAgainAfterItsThreadsEnded(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	reads := 0
	onProcRead(t, func(name string) error {
		// The fourth read of its stat is the one for the count.
		if name == filepath.Join(dir, "stat") {
			if reads++; reads == 4 {
				fakeProc(t, root, endedPID, statLine(endedPID, "make", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
			}
		}
		return nil
	})
	wantListedByALaterLook(t, root, "/ws")
}

// Another user's process is left out whatever its threads do: here its task
// directory couldn't be read at all.
func TestReadProcLeavesOutAnotherUsersProcessWithoutLookingAtItsThreads(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every user's processes")
	}
	root, dir := endedFirstThread(t, os.Geteuid()+1)
	removeAll(t, filepath.Join(dir, "task"))
	rewrite(t, filepath.Join(dir, "task"), "")
	wantListed(t, root, "")
}

func TestReadProcFailsWhenAProcesssThreadsCannotBeRead(t *testing.T) {
	t.Run("the task directory", func(t *testing.T) {
		root, dir := endedFirstThread(t, os.Geteuid())
		removeAll(t, filepath.Join(dir, "task"))
		rewrite(t, filepath.Join(dir, "task"), "")
		wantFailed(t, root, "reading process 501 threads")
	})
	t.Run("the task directory is refused", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permissions don't hold for root")
		}
		root, dir := endedFirstThread(t, os.Geteuid())
		task := filepath.Join(dir, "task")
		if err := os.Chmod(task, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(task, 0o755) })
		wantFailed(t, root, "reading process 501 threads")
	})
	t.Run("a thread's stat", func(t *testing.T) {
		root, dir := endedFirstThread(t, os.Geteuid())
		thread := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
		failProcRead(t, filepath.Join(thread, "stat"), syscall.EIO)
		wantFailed(t, root, "reading process 601 status")
	})
	t.Run("a thread's working directory", func(t *testing.T) {
		root, dir := endedFirstThread(t, os.Geteuid())
		thread := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
		failProcRead(t, filepath.Join(thread, "cwd"), syscall.EIO)
		wantFailed(t, root, "reading process 501 working directory")
	})
}

// countPauses counts the waits between looks, without waiting.
func countPauses(t *testing.T) *int {
	t.Helper()
	orig := pauseThreads
	t.Cleanup(func() { pauseThreads = orig })
	n := 0
	pauseThreads = func() { n++ }
	return &n
}

// A thread that runs and refuses the read: the process is left out after one
// look, and the listing stands (see readHeldAgain).
func TestReadProcLeavesOutAProcessWhoseRunningThreadRefusesTheRead(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	thread := fakeThread(t, dir, 601, statLine(601, "ssh-agent", 500, 8), "/ws")
	pauses, reads := countPauses(t), 0
	onProcRead(t, func(name string) error {
		if name == filepath.Join(thread, "cwd") {
			reads++
			return syscall.EACCES
		}
		return nil
	})
	wantListed(t, root, "")
	if reads != 1 || *pauses != 0 {
		t.Errorf("read the refusing thread %d times with %d waits, want once with none", reads, *pauses)
	}
}

// Processes that give no clear answer are looked at together, so many of them
// make the listing wait no longer than one. What is still unclear after the
// last look couldn't be checked: the listing fails and nothing counts as quiet.
func TestReadProcWaitsOnceForAllUnclearProcessesAndThenFails(t *testing.T) {
	root, first := endedFirstThread(t, os.Geteuid())
	status, err := os.ReadFile(filepath.Join(first, "status"))
	if err != nil {
		t.Fatal(err)
	}
	// Each counts one thread more than its list shows.
	rewrite(t, filepath.Join(first, "stat"), endedLineOf(endedPID, endedTicks, 2))
	for pid := 502; pid < 510; pid++ {
		dir := fakeProc(t, root, pid, endedLineOf(pid, endedTicks, 2), "", nil)
		rewrite(t, filepath.Join(dir, "status"), string(status))
		fakeThread(t, dir, pid, endedLine(pid, endedTicks), "")
	}
	pauses := countPauses(t)
	procs, err := readProc(root, time.Unix(0, 0), 100)
	if err == nil || !strings.Contains(err.Error(), "it is still there but gives no clear answer") {
		t.Fatalf("read %+v with error %v, want the listing to fail", procs, err)
	}
	if *pauses != threadLooks-1 {
		t.Errorf("waited %d times for nine processes, want %d", *pauses, threadLooks-1)
	}
	tree, checks := readTree(&Listing{Procs: procs, Err: err}, "/ws")
	if tree != TreeUnreadable || len(checks) != 1 || checks[0].Class != KeepCouldNotCheck {
		t.Errorf("a tree judged on that listing reads %v with %+v, want one that couldn't be checked", tree, checks)
	}
}

// A process one of whose threads refuses the read is left out even when
// another thread gives no clear answer: it never fails the listing.
func TestReadProcLeavesOutARefusingProcessWhoseThreadsChange(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 9))
	thread := fakeThread(t, dir, 601, statLine(601, "ssh-agent", 500, 8), "/ws")
	other := fakeThread(t, dir, 602, statLine(602, "ssh-agent", 500, 8), "/ws")
	failProcRead(t, filepath.Join(thread, "cwd"), syscall.EACCES)
	onProcRead(t, func(name string) error {
		if name == filepath.Join(other, "cwd") {
			return syscall.ENOENT
		}
		return nil
	})
	wantListed(t, root, "")
}

// The message about an unclear process names its program. The process sets that
// name, so nothing in it reaches a terminal as it is.
func TestProgramName(t *testing.T) {
	for stat, want := range map[string]string{
		"7 (make) S 1":        ` ("make")`,
		"7 (a) (b) S 1":       ` ("a) (b")`,
		"7 (a\x1b[2J\nb) S 1": ` ("a\x1b[2J\nb")`,
		"":                    "",
		"7 make":              "",
	} {
		dir := t.TempDir()
		rewrite(t, filepath.Join(dir, "stat"), stat)
		if got := programName(dir); got != want {
			t.Errorf("name in %q reads %q, want %q", stat, got, want)
		}
	}
	if got := programName(t.TempDir()); got != "" {
		t.Errorf("name of a process that is gone reads %q, want none", got)
	}
}

// A thread that runs and whose directory reads as gone is no answer.
func TestReadProcFailsWhenARunningThreadGivesNoAnswer(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	thread := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
	failProcRead(t, filepath.Join(thread, "cwd"), syscall.ENOENT)
	wantFailed(t, root, "process 501 (\"make\") after 10 looks: it is still there but gives no clear answer")
}

// The kernel lets a user read a process only when its real, effective and
// saved users are all that user. The file-system user plays no part.
func TestReadProcReadsOnlyAProcessWhollyOfItsUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every user's processes")
	}
	for i, name := range []string{"real", "effective", "saved", "file-system"} {
		t.Run(name, func(t *testing.T) {
			root, dir := endedFirstThread(t, os.Geteuid())
			fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
			uids := []int{os.Geteuid(), os.Geteuid(), os.Geteuid(), os.Geteuid()}
			uids[i]++
			rewrite(t, filepath.Join(dir, "status"), fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d\n", uids[0], uids[1], uids[2], uids[3]))
			want := ""
			if name == "file-system" {
				want = "/ws"
			}
			wantListed(t, root, want)
		})
	}
}

// A process whose stat is refused isn't niwa's to read, at whichever read that
// begins: one can change its user, by running sudo say, while it is looked at.
func TestReadProcLeavesOutAProcessWhoseStatIsRefused(t *testing.T) {
	for _, from := range []int{2, 3, 4} {
		t.Run(fmt.Sprintf("from read %d", from), func(t *testing.T) {
			root, dir := endedFirstThread(t, os.Geteuid())
			reads := 0
			onProcRead(t, func(name string) error {
				if name == filepath.Join(dir, "stat") {
					if reads++; reads >= from {
						return syscall.EACCES
					}
				}
				return nil
			})
			wantListed(t, root, "")
			if reads != from {
				t.Errorf("read its stat %d times, want %d", reads, from)
			}
		})
	}
}

// A thread that calls exec takes over the pid, and its own stat can show that
// already. The process then runs, and the next look reads it.
func TestReadProcLooksAgainWhenAThreadHasTakenOverThePid(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	running := statLine(endedPID, "cc", 500, endedTicks)
	fakeProc(t, root, endedPID, endedLineOf(endedPID, endedTicks, 2), "/ws", map[string]string{"3": "/ws/out.o"})
	rewrite(t, filepath.Join(dir, "status"), fmt.Sprintf("Uid:\t%d\t%[1]d\t%[1]d\t%[1]d\n", os.Geteuid()))
	thread := fakeThread(t, dir, 601, running, "/ws")
	taken := false
	onProcRead(t, func(name string) error {
		switch name {
		case filepath.Join(thread, "stat"):
			taken = true
			rewrite(t, filepath.Join(dir, "stat"), running)
		case filepath.Join(dir, "cwd"):
			if !taken {
				return syscall.ENOENT
			}
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// A thread that ends once its working directory has been read loses its
// descriptors, so what it gave has files missing and doesn't count.
func TestReadProcDropsTheAnswerOfAThreadThatEndsDuringItsRead(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	first := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
	fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
	onProcRead(t, func(name string) error {
		if name == filepath.Join(first, "fd", "3") {
			rewrite(t, filepath.Join(first, "stat"), endedLine(601, 8))
			return syscall.ENOENT
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// The same for the process's own read, when its first thread ends under it.
func TestReadProcReadsAProcessAgainWhenItsFirstThreadEndsDuringTheRead(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
	fakeProc(t, root, endedPID, statLine(endedPID, "make", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
	rewrite(t, filepath.Join(dir, "status"), fmt.Sprintf("Uid:\t%d\t%[1]d\t%[1]d\t%[1]d\n", os.Geteuid()))
	onProcRead(t, func(name string) error {
		if name == filepath.Join(dir, "fd", "3") {
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
			return syscall.ENOENT
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// Root isn't refused the descriptors of a first thread that has ended, but
// finds none.
func TestReadProcReadsAProcessAgainWhenItsDescriptorsAreGone(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
	fakeProc(t, root, endedPID, statLine(endedPID, "make", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
	rewrite(t, filepath.Join(dir, "status"), fmt.Sprintf("Uid:\t%d\t%[1]d\t%[1]d\t%[1]d\n", os.Geteuid()))
	onProcRead(t, func(name string) error {
		if name == filepath.Join(dir, "cwd") {
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
			removeAll(t, filepath.Join(dir, "fd", "3"))
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// A process whose file is missing in the first look and there in the second
// is listed with its files.
func TestReadProcListsAProcessThatAnswersInTheSecondLook(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	fakeProc(t, root, endedPID, statLine(endedPID, "cc", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
	pauses := countPauses(t)
	onProcRead(t, func(name string) error {
		if *pauses == 0 && name == filepath.Join(dir, "cwd") {
			return syscall.ENOENT
		}
		return nil
	})
	wantListed(t, root, "/ws")
	if *pauses != 1 {
		t.Errorf("waited %d times, want once", *pauses)
	}
}

// The first thread can end during the read and an exec take over the pid
// before the look at the process. It then runs, but the read missed files.
func TestReadProcReadsARunningProcessAgainWhenFilesWereMissing(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	fakeProc(t, root, endedPID, statLine(endedPID, "cc", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
	reads := 0
	onProcRead(t, func(name string) error {
		if name == filepath.Join(dir, "fd", "3") {
			if reads++; reads <= 2 {
				return syscall.ENOENT
			}
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// An exec can finish between the failed read and the look at the process,
// which then runs and is read again, more than once if need be.
func TestReadProcReadsAProcessAgainWhenAnExecHasJustFinished(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	removeAll(t, dir)
	fakeProc(t, root, endedPID, statLine(endedPID, "cc", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
	reads := 0
	onProcRead(t, func(name string) error {
		// The listing's own read, the check for a refusal, and all but the
		// last of readRunning's.
		if name == filepath.Join(dir, "cwd") {
			if reads++; reads < 2+runningReads {
				return syscall.ENOENT
			}
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// The refusal of a thread that has begun to end says nothing about the
// process. A thread it started is found by the next look.
func TestReadProcLooksAgainWhenAThreadEndsDuringItsRead(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	first := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/gone")
	onProcRead(t, func(name string) error {
		if name == filepath.Join(first, "cwd") {
			rewrite(t, filepath.Join(first, "stat"), endedLine(601, 8))
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 3))
			fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
			return syscall.EACCES
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// A thread can start another and end while the list is read. The new one is
// found by reading the list again.
func TestReadProcFindsAThreadStartedDuringTheLook(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	old := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/gone")
	onProcRead(t, func(name string) error {
		if name == filepath.Join(old, "stat") {
			rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
			fakeThread(t, dir, 602, statLine(602, "make", 500, 9), "/ws")
			removeAll(t, old)
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// Threads that change under every look leave no answer, and no answer isn't
// a process that has ended.
func TestReadProcFailsWhenTheThreadsChangeUnderEveryLook(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	rewrite(t, filepath.Join(dir, "stat"), endedLineOf(endedPID, endedTicks, 2))
	tid, looks := 601, 0
	thread := fakeThread(t, dir, tid, statLine(tid, "make", 500, 8), "/ws")
	onProcRead(t, func(name string) error {
		if name == filepath.Join(thread, "stat") {
			looks++
			removeAll(t, thread)
			tid++
			thread = fakeThread(t, dir, tid, statLine(tid, "make", 500, 8), "/ws")
			return syscall.ESRCH
		}
		return nil
	})
	wantFailed(t, root, "process 501 (\"make\") after 10 looks: it is still there but gives no clear answer")
	if looks != threadLooks {
		t.Errorf("looked %d times, want %d", looks, threadLooks)
	}
}

// A thread that calls exec takes over the pid: its own id is gone and the
// process's first thread runs again.
func TestReadProcFindsAProcessWhoseThreadTookOverThePidByExec(t *testing.T) {
	root, dir := endedFirstThread(t, os.Geteuid())
	thread := fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/gone")
	onProcRead(t, func(name string) error {
		if name == filepath.Join(thread, "stat") {
			removeAll(t, thread)
			removeAll(t, filepath.Join(dir, "task", "501"))
			fakeThread(t, dir, endedPID, statLine(endedPID, "cc", 500, endedTicks), "/ws")
			fakeProc(t, root, endedPID, statLine(endedPID, "cc", 500, endedTicks), "/ws", map[string]string{"3": "/ws/out.o"})
		}
		return nil
	})
	wantListed(t, root, "/ws")
}

// A process that is gone is left out, and the listing stands. When its pid has
// gone to a later process, that one is listed, with its own start time and
// nothing of the earlier one.
func TestReadProcLeavesOutAProcessThatGoesDuringTheLook(t *testing.T) {
	// The file whose read finds the process gone, and which read of it that is.
	stages := map[string]struct {
		file string
		read int
	}{
		"before it is read again":     {"stat", 2},
		"before its user is read":     {"status", 1},
		"after it was read again":     {"stat", 3},
		"as a thread is looked at":    {filepath.Join("task", "601", "stat"), 1},
		"as a thread is read":         {filepath.Join("task", "601", "cwd"), 1},
		"after a thread has answered": {"stat", 4},
	}
	for name, stage := range stages {
		t.Run("gone "+name, func(t *testing.T) {
			if stage.file == "status" && os.Geteuid() == 0 {
				t.Skip("root's reads don't depend on the process's user")
			}
			root, dir := endedFirstThread(t, os.Geteuid())
			fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
			reads := 0
			onProcRead(t, func(name string) error {
				if name == filepath.Join(dir, stage.file) {
					if reads++; reads == stage.read {
						removeAll(t, dir)
					}
				}
				return nil
			})
			wantListed(t, root, "")
		})
		t.Run("reused "+name, func(t *testing.T) {
			if stage.file == "status" && os.Geteuid() == 0 {
				t.Skip("root's reads don't depend on the process's user")
			}
			root, dir := endedFirstThread(t, os.Geteuid())
			fakeThread(t, dir, 601, statLine(601, "make", 500, 8), "/ws")
			reads := 0
			onProcRead(t, func(name string) error {
				if name == filepath.Join(dir, stage.file) {
					if reads++; reads == stage.read {
						removeAll(t, dir)
						fakeProc(t, root, endedPID, statLine(endedPID, "cc", 1, 900), "/later", map[string]string{"3": "/later/out.o"})
					}
				}
				return nil
			})
			got, err := readProc(root, time.Unix(0, 0), 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 {
				t.Fatalf("read %+v, want processes 500 and 501", got)
			}
			want := Process{PID: endedPID, PPID: 1, Start: time.Unix(9, 0), Cwd: "/later", Files: []string{"/later/out.o"}}
			if !got[1].Start.Equal(want.Start) {
				t.Errorf("started %v, want %v", got[1].Start, want.Start)
			}
			got[1].Start = want.Start
			if !reflect.DeepEqual(got[1], want) {
				t.Errorf("read %+v, want %+v", got[1], want)
			}
		})
	}
}
