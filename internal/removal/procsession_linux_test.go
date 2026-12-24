package removal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// A process listed while it ran and read after it has exited (niwa#1500).
// Once a task gives up its memory on the way out, the kernel hands its
// /proc/<pid>/environ to root, so even its own user's read is refused; a
// zombie stays in that state until its parent reaps it. The listing in
// discard's hook wait reads the working directory while the process runs, and
// the environment read that follows can land after the process has exited.
// Such a process is gone, not one whose environment can't be read.
func TestSessionOwnsProcess_AProcessThatExitedButIsNotReapedIsGone(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every process's environment, so the refusal this test is about doesn't happen")
	}
	e := hostEnv(t)
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Dir = dir
	cmd.Env = []string{sleeperVar + "=1", "PATH=/usr/bin:/bin", SessionEnvVar + "=sess-a"}
	startSleeper(t, cmd)
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	l := e.ListProcesses(context.Background())
	if l.Err != nil {
		t.Fatal(l.Err)
	}
	in := l.CwdWithin(dir)
	if len(in) != 1 || in[0].PID != cmd.Process.Pid {
		t.Fatalf("processes in the child's directory: %+v, want the child %d", in, cmd.Process.Pid)
	}
	p := in[0]

	// Kill the child and wait until it has exited without reaping it, so its
	// pid and start time stay as listed while its environment is root's.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, p.PID, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, syscall.EINTR) {
			if err != nil {
				t.Fatalf("waiting for the child to exit: %v", err)
			}
			break
		}
	}

	got, why := SessionOwnsProcess(p, []string{"sess-a"})
	if got != ProcessGone {
		t.Errorf("a child that exited and isn't reaped yet: got %v (%s), want gone", got, why)
	}
	cmd.Wait()
	reaped = true
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("the same child once reaped: got %v (%s), want gone", got, why)
	}
}

// standInProc makes procReadFile answer for pid's /proc files for the rest
// of the test: status reads as given, environ is refused with EACCES, and
// stat reads as given, or is gone when stat is empty. Its only thread is the
// first, with the same stat.
func standInProc(t *testing.T, pid int, status, stat string) {
	t.Helper()
	orig, origDir := procReadFile, procReadDir
	t.Cleanup(func() { procReadFile, procReadDir = orig, origDir })
	base := fmt.Sprintf("/proc/%d/", pid)
	threads := t.TempDir()
	if err := os.Mkdir(filepath.Join(threads, strconv.Itoa(pid)), 0o755); err != nil {
		t.Fatal(err)
	}
	procReadDir = func(name string) ([]os.DirEntry, error) {
		if name == base+"task" {
			name = threads
		}
		return origDir(name)
	}
	procReadFile = func(name string) ([]byte, error) {
		switch name {
		case base + "status":
			return []byte(status), nil
		case base + "environ":
			return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.EACCES}
		case base + "stat", base + fmt.Sprintf("task/%d/stat", pid):
			if stat == "" {
				return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.ENOENT}
			}
			return []byte(stat), nil
		}
		return orig(name)
	}
}

// statLineWithFlags is statLine with the kernel flags word (field 9) set.
func statLineWithFlags(pid int, flags uint64) string {
	return fmt.Sprintf("%d (niwa test) S 1 0 0 0 -1 %d 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0\n", pid, flags)
}

// A pid above the kernel's largest (4194304), so no real process answers.
const standInPID = 4242424

// The refused environment read, told apart by the stat flags read after it:
// an exiting process (PF_EXITING) is gone, and any other refusal (a
// non-dumpable process of the same user, say) stays an error, as before.
func TestReadProcessIdentity_ARefusedEnvironmentOfAnExitingProcessIsGone(t *testing.T) {
	status := fmt.Sprintf("Name:\tniwa test\nState:\tR (running)\nUid:\t%d\t%d\t%d\t%d\n", os.Getuid(), os.Getuid(), os.Getuid(), os.Getuid())

	standInProc(t, standInPID, status, statLineWithFlags(standInPID, pfExiting|0x400000))
	if _, err := readProcessIdentity(standInPID); !errors.Is(err, ErrNoProcess) {
		t.Errorf("an exiting process whose environment is refused: got %v, want ErrNoProcess", err)
	}

	standInProc(t, standInPID, status, "")
	if _, err := readProcessIdentity(standInPID); !errors.Is(err, ErrNoProcess) {
		t.Errorf("a process gone by the stat read: got %v, want ErrNoProcess", err)
	}

	standInProc(t, standInPID, status, statLineWithFlags(standInPID, 0x400100))
	_, err := readProcessIdentity(standInPID)
	if err == nil || errors.Is(err, ErrNoProcess) || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("a running process whose environment is refused: got %v, want the permission error", err)
	}

	standInProc(t, standInPID, status, "not a stat line")
	_, err = readProcessIdentity(standInPID)
	if err == nil || errors.Is(err, ErrNoProcess) || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("a refused environment and a stat that doesn't parse: got %v, want the permission error", err)
	}
}

func TestProcStatExiting(t *testing.T) {
	for _, tc := range []struct {
		stat string
		want bool
		ok   bool
	}{
		{statLineWithFlags(7, pfExiting), true, true},
		{statLineWithFlags(7, 0x404044), true, true},
		{statLineWithFlags(7, 0x400040), false, true},
		{"7 (a) b) Z 1 0 0 0 -1 0 0 0\n", true, true},
		{"7 (sh) X 1 0 0 0 -1 0 0 0\n", true, true},
		{"7 (sh) S 1 0 0\n", false, false},
		{"7 (sh) S 1 0 0 0 -1 x 0\n", false, false},
		{"8 (sh) S 1 0 0 0 -1 4 0\n", false, false},
	} {
		got, err := procStatExiting(7, []byte(tc.stat))
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("procStatExiting(%q) = %v, %v; want %v, ok %v", tc.stat, got, err, tc.want, tc.ok)
		}
	}
}
