package removal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// firstThreadVar makes this test binary keep running in a second thread
// instead of running tests: with firstThreadEnds its first thread ends, with
// firstThreadLives it stays. withheldVar set to 1 also makes the process
// refuse every read of its directory, files and environment, as a key agent
// does. The process holds heldFile in its working directory open.
const (
	firstThreadVar   = "NIWA_TEST_FIRST_THREAD"
	firstThreadEnds  = "ends"
	firstThreadLives = "lives"
	withheldVar      = "NIWA_TEST_WITHHELD"
	heldFile         = "held-open"
)

func init() {
	mode := os.Getenv(firstThreadVar)
	if mode == "" {
		return
	}
	// The runtime runs init functions on the process's first thread; the lock
	// keeps this goroutine there.
	runtime.LockOSThread()
	held, err := os.Open(heldFile)
	if err != nil {
		os.Exit(3)
	}
	if os.Getenv(withheldVar) == "1" {
		if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
			os.Exit(4)
		}
	}
	go func() {
		for mode == firstThreadEnds {
			stat, err := os.ReadFile("/proc/self/stat")
			if err != nil {
				os.Exit(5)
			}
			if bytes.Contains(stat, []byte(") Z ")) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		// startSleeper waits for a byte here.
		os.NewFile(3, "ready").Write([]byte{1})
		time.Sleep(60 * time.Second)
		runtime.KeepAlive(held)
		os.Exit(0)
	}()
	if mode == firstThreadEnds {
		// exit, not exit_group: only the calling thread ends. Syscall rather
		// than RawSyscall, so the runtime takes this thread's processor back.
		syscall.Syscall(syscall.SYS_EXIT, 0, 0, 0)
	}
	select {}
}

// threadChild starts this test binary with firstThreadVar set to mode, in its
// own temporary directory with env, and returns the directory and the command
// once its first thread is in the state mode asks for.
func threadChild(t *testing.T, mode string, env ...string) (string, *exec.Cmd) {
	t.Helper()
	// /proc names a held file by its resolved path, and TMPDIR may be a link.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, heldFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Dir = dir
	cmd.Env = append([]string{firstThreadVar + "=" + mode, "PATH=/usr/bin:/bin"}, env...)
	startSleeper(t, cmd)
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return dir, cmd
}

// listedIn returns the processes the host's listing has in dir.
func listedIn(t *testing.T, dir string) (*Listing, []Process) {
	t.Helper()
	l := hostEnv(t).ListProcesses(context.Background())
	if l.Err != nil {
		t.Fatal(l.Err)
	}
	return l, l.CwdWithin(dir)
}

// A process whose first thread has ended reads as a zombie under /proc/<pid>
// while another of its threads still works in the instance (niwa#1778).
func TestListProcesses_AProcessWhoseFirstThreadEndedIsListed(t *testing.T) {
	dir, cmd := threadChild(t, firstThreadEnds)
	l, in := listedIn(t, dir)
	if len(in) != 1 || in[0].PID != cmd.Process.Pid {
		t.Fatalf("the listing leaves out a live process whose first thread has ended: processes in its directory %+v, want pid %d", in, cmd.Process.Pid)
	}
	p := in[0]
	if p.PPID != os.Getpid() {
		t.Errorf("its parent is %d, want %d", p.PPID, os.Getpid())
	}
	if start, err := processStart(p.PID); err != nil || !start.Equal(p.Start) {
		t.Errorf("its start time is %v, want %v (%v)", p.Start, start, err)
	}
	if want := filepath.Join(dir, heldFile); !slices.Contains(p.Files, want) {
		t.Errorf("its open files %q don't hold %s", p.Files, want)
	}
	tree, checks := readTree(l, dir)
	if tree != TreeBusy || len(checks) != 1 || checks[0].Class != KeepHeld {
		t.Errorf("the tree it works in reads %v with %+v, want busy with one held check", tree, checks)
	}
}

// A process that has fully exited and that its parent hasn't reaped is the
// real zombie: nothing of it works anywhere.
func TestListProcesses_AnExitedProcessThatIsNotReapedIsLeftOut(t *testing.T) {
	dir, cmd := threadChild(t, firstThreadEnds)
	killUnreaped(t, cmd)
	l, in := listedIn(t, dir)
	if len(in) != 0 {
		t.Errorf("processes in the directory of an exited process: %+v, want none", in)
	}
	if tree, checks := readTree(l, dir); tree != TreeQuiet {
		t.Errorf("the tree of an exited process reads %v with %+v, want quiet", tree, checks)
	}
}

// killUnreaped kills cmd's process and returns once it has exited, without
// reaping it.
func killUnreaped(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			t.Fatalf("waiting for the child to exit: %v", err)
		}
		return
	}
}

// A process of niwa's own user that turned off reading of itself is left out
// whether its first thread lives or has ended, and never fails the listing:
// one key agent would otherwise hold every removal on the machine.
func TestListProcesses_AProcessThatRefusesToBeReadIsLeftOut(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every process, so nothing is refused")
	}
	for _, mode := range []string{firstThreadLives, firstThreadEnds} {
		t.Run("first thread "+mode, func(t *testing.T) {
			dir, cmd := threadChild(t, mode, withheldVar+"=1")
			l, in := listedIn(t, dir)
			if len(in) != 0 {
				t.Errorf("processes in its directory: %+v, want none", in)
			}
			for _, p := range l.Procs {
				if p.PID == cmd.Process.Pid {
					t.Errorf("the listing holds it: %+v", p)
				}
			}
		})
	}
}

// Discard's hook wait asks this of each listed process. A gone answer for one
// that still runs would make it wait its full time for nothing.
func TestSessionOwnsProcess_AProcessWhoseFirstThreadEndedIsRead(t *testing.T) {
	_, cmd := threadChild(t, firstThreadEnds, SessionEnvVar+"=sess-a")
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	p := Process{PID: cmd.Process.Pid, Start: start}
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != OwnedBySession {
		t.Errorf("asked about its own session: got %v (%s), want owned", got, why)
	}
	if got, why := SessionOwnsProcess(p, []string{"sess-b"}); got != NotOwned || !strings.Contains(why, "another Claude Code session") {
		t.Errorf("asked about another session: got %v (%s), want not owned", got, why)
	}
	killUnreaped(t, cmd)
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("once it has exited: got %v (%s), want gone", got, why)
	}
}

// Root isn't refused the environment of an ended first thread: it reads empty,
// or as no such process on newer kernels.
func TestSessionOwnsProcess_AnEndedFirstThreadsEmptyEnvironmentIsReadFromAnother(t *testing.T) {
	for name, answer := range map[string]error{"empty": nil, "no such process": syscall.ESRCH} {
		t.Run(name, func(t *testing.T) {
			_, cmd := threadChild(t, firstThreadEnds, SessionEnvVar+"=sess-a")
			start, err := processStart(cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			orig := procReadFile
			t.Cleanup(func() { procReadFile = orig })
			procReadFile = func(path string) ([]byte, error) {
				if path == fmt.Sprintf("/proc/%d/environ", cmd.Process.Pid) {
					return nil, answer
				}
				return orig(path)
			}
			got, why := SessionOwnsProcess(Process{PID: cmd.Process.Pid, Start: start}, []string{"sess-a"})
			if got != OwnedBySession {
				t.Errorf("got %v (%s), want owned", got, why)
			}
		})
	}
}

// A look that gives no clear answer is followed by a wait and another look. A
// file that stays missing while stat shows the process isn't the end of it.
func TestSessionOwnsProcess_AnUnclearLookIsRepeated(t *testing.T) {
	_, cmd := threadChild(t, firstThreadEnds, SessionEnvVar+"=sess-a")
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	p := Process{PID: cmd.Process.Pid, Start: start}
	for _, file := range []string{"/environ", "/status"} {
		t.Run(file[1:], func(t *testing.T) {
			pauses := countPauses(t)
			missingFor := 1
			orig := procReadFile
			t.Cleanup(func() { procReadFile = orig })
			procReadFile = func(path string) ([]byte, error) {
				if *pauses < missingFor && strings.HasSuffix(path, file) {
					return nil, syscall.ESRCH
				}
				return orig(path)
			}
			if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != OwnedBySession || *pauses != 1 {
				t.Errorf("got %v (%s) after %d waits, want owned after one", got, why, *pauses)
			}
			missingFor = 1000
			if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != NotOwned {
				t.Errorf("a file that stays missing: got %v (%s), want not owned", got, why)
			}
		})
	}
}

// One that refuses to be read isn't gone: niwa can't tell whose it is.
func TestSessionOwnsProcess_AProcessThatRefusesToBeReadIsNotGone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every process, so nothing is refused")
	}
	_, cmd := threadChild(t, firstThreadEnds, SessionEnvVar+"=sess-a", withheldVar+"=1")
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	got, why := SessionOwnsProcess(Process{PID: cmd.Process.Pid, Start: start}, []string{"sess-a"})
	if got != NotOwned || !strings.Contains(why, "permission denied") {
		t.Errorf("got %v (%s), want not owned with the refused read", got, why)
	}
}
