package cli

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// These tests start real processes in a staged review's instance and let the
// real process listing and the real attribution read (/proc on Linux,
// KERN_PROCARGS2 on macOS) find them, so they exercise each platform's
// reader where CI runs it.

// hookSleepVar holds the duration this test binary sleeps for instead of
// running tests, as a hook hookIn starts. The init below reads it, and has
// to: it runs before TestMain, so the child never starts the suite. With
// hookReadyVar set to 1 as well, the sleeper first writes one byte to its
// file descriptor 3, so hookIn can wait until the child runs its own code.
const (
	hookSleepVar = "NIWA_TEST_HOOK_SLEEP"
	hookReadyVar = "NIWA_TEST_HOOK_READY"
)

func init() {
	v := os.Getenv(hookSleepVar)
	if v == "" {
		return
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if os.Getenv(hookReadyVar) == "1" {
		ready := os.NewFile(3, "ready")
		ready.Write([]byte{1})
		ready.Close()
	}
	time.Sleep(d)
	os.Exit(0)
}

// hookIn starts this test binary as a sleeper for d with its working
// directory in dir and env, beside PATH, hookSleepVar and hookReadyVar, as
// its whole environment, standing in for a hook a session started. It
// returns the process's pid. It isn't /bin/sleep, because a Mac with System
// Integrity Protection on shows no environment for a program of its own, so
// niwa couldn't tie the process to its session there.
//
// It returns only once the child has written its ready byte. os/exec's Start
// returns part way through the child's exec on Linux, and an environment
// read in that window isn't the hook's own: on a loaded host it failed with
// permission denied, and discard then didn't wait for the hook.
// internal/removal's startSleeper closes the same window the same way.
func hookIn(t *testing.T, dir string, d time.Duration, env ...string) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command(self)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", hookSleepVar + "=" + d.String(), hookReadyVar + "=1"}, env...)
	cmd.ExtraFiles = []*os.File{w}
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-done
	})
	if err := r.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatalf("the hook never said it was running: %v", err)
	}
	return cmd.Process.Pid
}

// stagedReview stages one review and returns its record, with its session
// id, after the fake capture. The fixture stubs the process listing; the
// real one is put back, for the wait and for the removal rule alike.
func stagedReview(t *testing.T) (*discardEnv, watch.StagedRecord) {
	t.Helper()
	d := newDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	realProcessListing(t)
	return d, d.recordFor(t, 1)
}

// A hook the review's session started, still finishing in the instance when
// discard stops the session, is waited for, and the instance goes once it
// ends (niwa#1225).
func TestWatchDiscard_WaitsForTheSessionsOwnHookAndRemovesTheInstance(t *testing.T) {
	d, rec := stagedReview(t)
	// Long enough that the hook still runs when discard looks for it, on a
	// slow host too, and well inside discard's wait.
	hook := hookIn(t, rec.InstancePath, 4*time.Second, "CLAUDE_CODE_SESSION_ID="+rec.SessionID)

	began := time.Now()
	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if took := time.Since(began); took >= 9*time.Second {
		t.Errorf("discard took %s; it should end soon after the hook does", took)
	}
	if strings.Contains(out, "the removal rule kept its instance") || strings.Contains(out, "discard didn't wait") {
		// The hook's pid tells whether a process named here is the hook
		// itself or another process in the instance (niwa#1500).
		t.Fatalf("a hook of the review's own session (pid %d), still running, keeps the instance:\n%s", hook, out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the instance wasn't destroyed:\n%s", out)
	}
}
