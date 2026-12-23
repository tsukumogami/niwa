package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// These tests cover the wait for a stopped worker's own process. Claude Code
// drops the pid from the listing, and the job state reads done, while the
// worker is still writing its exit hand-off; its daemon counts the session as
// running until that process exits, and a wake before then starts a copy
// (seen on Claude Code 2.1.337 under umask 002, which is where niwa#712 was
// reported). The stub's PROCESS knob, here Session.Process, gives the worker
// a real process, and LINGER keeps it running after the stop.

// underUmask runs the rest of the test with the process umask set to mask.
// The umask is process-wide, so a test that calls it must not run in
// parallel with others.
func underUmask(t *testing.T, mask int) {
	t.Helper()
	prev := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(prev) })
}

// groupWritableJobDir makes the worker's job directory and its tmp 0775, as
// Claude Code leaves them on a host whose umask is 002, and returns them.
func groupWritableJobDir(t *testing.T, rf *retaskFixture) (string, string) {
	t.Helper()
	dir := filepath.Join(rf.home, ".claude", "jobs", retaskTestShort)
	tmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o775); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, tmp} {
		if err := os.Chmod(d, 0o775); err != nil {
			t.Fatal(err)
		}
	}
	return dir, tmp
}

func dirMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// countSessions is how many sessions the stub lists.
func countSessions(t *testing.T) int {
	t.Helper()
	rows, err := removalpass.RealListClaudeSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func withRealWorkerProcess(_ *retaskFixture, s *retaskSetup) { s.Session.Process = true }

// TestRetaskWaitsForWorkerExit: the worker's process outlives the settle by
// half a second. Retask waits for it and continues the worker in place, and
// leaves the group-writable job directory and tmp as they are: their modes
// don't decide a copy.
func TestRetaskWaitsForWorkerExit(t *testing.T) {
	underUmask(t, 0o002)
	rf := newRetaskFixture(t, withRealWorkerProcess)
	setKnob(t, rf, "LINGER", "0.5")
	dir, tmp := groupWritableJobDir(t, rf)
	start := time.Now()
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	if waited := time.Since(start); waited < 400*time.Millisecond {
		t.Errorf("retask finished in %v, before the worker's process could have exited", waited)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Fatalf("stops %d, wakes %d; want 1 and 1", stops, wakes)
	}
	if n := countSessions(t); n != 1 {
		t.Errorf("%d sessions listed after the wake, want 1 (a copy was started)", n)
	}
	if listed, _ := rf.rowRunning(t, resumeTestSessionID); !listed {
		t.Error("the worker is no longer listed after the wake")
	}
	for _, d := range []string{dir, tmp} {
		if m := dirMode(t, d); m != 0o775 {
			t.Errorf("%s mode %o, want 775 left alone", d, m)
		}
	}
}

// TestRetaskWakeBeforeWorkerExitCopies: the same worker, woken without the
// wait (the process check reads it as gone at once, as retask behaved before
// it waited), gets a copy. This is the race the wait closes, and it shows the
// stub models it.
func TestRetaskWakeBeforeWorkerExitCopies(t *testing.T) {
	prev := workerProcessAlive
	workerProcessAlive = func(int, int64) bool { return false }
	t.Cleanup(func() { workerProcessAlive = prev })
	rf := newRetaskFixture(t, withRealWorkerProcess)
	setKnob(t, rf, "LINGER", "2")
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err == nil || !strings.Contains(err.Error(), "started a copy") {
		t.Fatalf("err = %v, want a refusal naming the copy", err)
	}
}

// TestRetaskWorkerExitTimeout: a worker process that is still running when
// the bound passes refuses settle-timeout, names the pid and wakes nothing.
//
// The one settle bound covers three waits in turn: the listing, the job
// state and the worker's process. Only the last should time out here, so
// the first two must settle on their first read whatever the runner's
// speed. SETTLE_LISTINGS=0 has the stub drop the pid from the first listing
// after the stop (by default it keeps it for two more, and three stub runs
// can take longer than the bound on a loaded runner, which timed the
// listing out instead), and the stub writes the job state within the stop.
// The process outlives the bound by LINGER, so that wait times out on any
// runner.
func TestRetaskWorkerExitTimeout(t *testing.T) {
	rf := newRetaskFixture(t, withRealWorkerProcess)
	shortenRetaskBounds(t, 300*time.Millisecond, time.Second)
	setKnob(t, rf, "SETTLE_LISTINGS", "0")
	setKnob(t, rf, "LINGER", "30")
	pid, err := os.ReadFile(filepath.Join(rf.stub.State, "sessions", retaskTestShort, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskSettleTimeout)
	if _, convErr := strconv.Atoi(string(pid)); convErr != nil || !strings.Contains(msg, "(pid "+string(pid)+")") {
		t.Errorf("refusal doesn't name the worker's pid %q:\n%s", pid, msg)
	}
	if _, _, wakes := actionCount(rf.stubCalls(t)); wakes != 0 {
		t.Errorf("%d wakes, want none", wakes)
	}
}
