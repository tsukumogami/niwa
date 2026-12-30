package cli

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// Like the reproduction beside them, these tests start real processes in a
// staged review's instance, found by the real listing and attribution read.

// setDiscardWait shortens discard's wait for the session's own processes.
func setDiscardWait(t *testing.T, wait time.Duration) {
	t.Helper()
	prev := discardSettleWait
	discardSettleWait = wait
	t.Cleanup(func() { discardSettleWait = prev })
}

func TestWatchDiscard_AHookOfTheSessionThatOutlivesTheWaitKeepsTheInstance(t *testing.T) {
	setDiscardWait(t, 300*time.Millisecond)
	d, rec := stagedReview(t)
	pid := hookIn(t, rec.InstancePath, time.Minute, removal.SessionEnvVar+"="+rec.SessionID)

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Errorf("discard exited 0 with a kept review:\n%s", out)
	}
	want := fmt.Sprintf("process %d, a process of its own session, still uses the instance", pid)
	if !strings.Contains(out, want) {
		t.Fatalf("no line naming the hook it waited for (%q):\n%s", want, out)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatal("the instance was destroyed with the hook still running")
	}
	// The record stays with the instance (issue 1335), and so does the session.
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{1}) || len(d.claude.rms) != 0 {
		t.Errorf("staged %v, rms %v", got, d.claude.rms)
	}
}

// A process niwa can't tie to the review's session keeps the instance
// exactly as before, and discard doesn't wait for it.
func TestWatchDiscard_AProcessNotTheSessionsOwnKeepsTheInstanceWithoutAWait(t *testing.T) {
	cases := map[string][]string{
		"another session": {removal.SessionEnvVar + "=0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"},
		"no session id":   nil,
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			setDiscardWait(t, 30*time.Second)
			d, rec := stagedReview(t)
			pid := hookIn(t, rec.InstancePath, time.Minute, env...)

			began := time.Now()
			out, err := runDiscard(t, "github", true, "")
			if err == nil || !slices.Equal(d.stagedNumbers(t), []int{1}) {
				t.Errorf("discard: %v, staged %v; want exit 1 and the record kept\n%s", err, d.stagedNumbers(t), out)
			}
			if took := time.Since(began); took >= 15*time.Second {
				t.Errorf("discard took %s; it shouldn't wait for a process it can't tie to the session", took)
			}
			if !strings.Contains(out, fmt.Sprintf("process %d works in the instance and isn't known to be its session's", pid)) {
				t.Fatalf("no line saying why process %d keeps the review:\n%s", pid, out)
			}
			if slices.Contains(*d.destroyed, rec.InstancePath) {
				t.Fatal("the instance was destroyed")
			}
		})
	}
}

// A process whose environment niwa can't read is never waited on and keeps
// the instance. A real one belongs to another user, which a test can't start,
// so the read is stood in for.
func TestWatchDiscard_AnUnreadableProcessKeepsTheInstanceWithoutAWait(t *testing.T) {
	setDiscardWait(t, 30*time.Second)
	prev := removalpass.SessionOwnsProcessFunc
	removalpass.SessionOwnsProcessFunc = func(removal.Process, []string) (removal.Ownership, string) {
		return removal.NotOwned, "its environment can't be read: permission denied"
	}
	t.Cleanup(func() { removalpass.SessionOwnsProcessFunc = prev })
	d, rec := stagedReview(t)
	pid := hookIn(t, rec.InstancePath, time.Minute, removal.SessionEnvVar+"="+rec.SessionID)

	began := time.Now()
	out, err := runDiscard(t, "github", true, "")
	if err == nil || !slices.Equal(d.stagedNumbers(t), []int{1}) {
		t.Errorf("discard: %v, staged %v; want exit 1 and the record kept\n%s", err, d.stagedNumbers(t), out)
	}
	if took := time.Since(began); took >= 15*time.Second {
		t.Errorf("discard took %s waiting on an unreadable process", took)
	}
	if !strings.Contains(out, fmt.Sprintf("process %d works in the instance and isn't known to be its session's (its environment can't be read", pid)) {
		t.Fatalf("no line naming the unreadable process:\n%s", out)
	}
	if len(d.claude.rms) != 0 || slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the instance wasn't kept:\n%s", out)
	}
}

// A hook whose environment reads empty can't be tied to the review's session,
// so discard doesn't wait for it and the instance is kept: a known limit,
// which fails safe. macOS shows no environment for its own programs, such as
// /bin/sleep or /bin/sh, whatever they were started with, so a session's hook
// run as one of them lands here (niwa#1386). The case starts /bin/sleep with
// an empty environment, which reads empty on Linux and macOS alike.
func TestWatchDiscard_AHookWhoseEnvironmentReadsEmptyKeepsTheInstanceWithoutAWait(t *testing.T) {
	setDiscardWait(t, 30*time.Second)
	d, rec := stagedReview(t)
	pid := emptyEnvHookIn(t, rec.InstancePath)

	began := time.Now()
	out, err := runDiscard(t, "github", true, "")
	if err == nil || !slices.Equal(d.stagedNumbers(t), []int{1}) {
		t.Errorf("discard: %v, staged %v; want exit 1 and the record kept\n%s", err, d.stagedNumbers(t), out)
	}
	if took := time.Since(began); took >= 15*time.Second {
		t.Errorf("discard took %s waiting on a process it can't tie to the session", took)
	}
	want := fmt.Sprintf("process %d works in the instance and isn't known to be its session's (its environment reads empty", pid)
	if !strings.Contains(out, want) {
		t.Fatalf("no line saying the hook's environment reads empty (%q):\n%s", want, out)
	}
	if len(d.claude.rms) != 0 || slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the instance wasn't kept:\n%s", out)
	}
}

// emptyEnvHookIn starts /bin/sleep in dir with an empty environment and
// returns its pid once its exec has finished. /bin/sleep can't write hookIn's
// ready byte, so on Linux it waits for /proc/<pid>/cmdline to read non-empty
// instead: the kernel records the new program's arguments late in exec, after
// os/exec's Start has returned (internal/removal's startSleeper comment
// describes the same window). macOS gets no wait: the window is a Linux one,
// and whether macOS has one too was reasoned about, not probed.
func emptyEnvHookIn(t *testing.T, dir string) int {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "60")
	cmd.Dir = dir
	cmd.Env = []string{}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-done
	})
	if runtime.GOOS == "linux" {
		path := fmt.Sprintf("/proc/%d/cmdline", cmd.Process.Pid)
		deadline := time.Now().Add(30 * time.Second)
		for {
			if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("pid %d never finished its exec of /bin/sleep", cmd.Process.Pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return cmd.Process.Pid
}

// With nothing running in the instance, discard doesn't wait at all.
func TestWatchDiscard_NoProcessInTheInstanceMeansNoWait(t *testing.T) {
	setDiscardWait(t, 30*time.Second)
	d, rec := stagedReview(t)
	began := time.Now()
	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if took := time.Since(began); took >= 15*time.Second {
		t.Errorf("discard took %s with nothing to wait for", took)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the instance wasn't destroyed:\n%s", out)
	}
}
