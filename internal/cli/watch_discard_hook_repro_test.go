package cli

import (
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

// hookIn starts /bin/sleep for secs seconds with its working directory in
// dir and env as its whole environment, standing in for a hook a session
// started. It returns the process's pid.
func hookIn(t *testing.T, dir string, secs string, env ...string) int {
	t.Helper()
	cmd := exec.Command("/bin/sleep", secs)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-done
	})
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
	hookIn(t, rec.InstancePath, "1", "CLAUDE_CODE_SESSION_ID="+rec.SessionID)

	began := time.Now()
	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if took := time.Since(began); took >= 9*time.Second {
		t.Errorf("discard took %s; it should end soon after the hook does", took)
	}
	if strings.Contains(out, "the removal rule kept its instance") || strings.Contains(out, "discard didn't wait") {
		t.Fatalf("a hook of the review's own session, still running, keeps the instance:\n%s", out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("the instance wasn't destroyed:\n%s", out)
	}
}
