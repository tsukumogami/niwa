package removal

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
