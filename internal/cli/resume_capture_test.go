package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// goesOnFixture is a resume whose session Claude Code continues in the record
// it had, so that only a listing after the launch can confirm it. after
// answers every listing from the launch on.
func goesOnFixture(t *testing.T, after func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error)) *olderRecordFixture {
	t.Helper()
	f := newOlderRecordFixture(t)
	f.putRecord(t, resumeTestSessionID[:8], resumeTestSessionID, "")
	f.at = func() { removalpass.ListClaudeSessionsFunc = after }
	return f
}

// A listing that never ends doesn't hold the resume past its own limit, and a
// new worker's record is still taken.
func TestResumeCaptureListingHangs(t *testing.T) {
	prevLimit := resumeListTimeout
	resumeListTimeout = 50 * time.Millisecond
	t.Cleanup(func() { resumeListTimeout = prevLimit })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hang := func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		<-release
		return nil, nil
	}

	t.Run("no new record", func(t *testing.T) {
		f := goesOnFixture(t, hang)
		start := time.Now()
		stderr := f.resume(t)
		f.unconfirmed(t, stderr)
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("the resume took %s with a capture limit of %s", took, resumeCaptureTimeout)
		}
	})
	t.Run("new record", func(t *testing.T) {
		f := goesOnFixture(t, hang)
		hangs := f.at
		f.at = func() {
			hangs()
			f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
		}
		f.movedToNew(t, f.resume(t))
	})
}

// A listing that hangs is also bounded by what is left of the capture's time.
func TestResumeCaptureListingEndsWithTheCapture(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f := goesOnFixture(t, func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		<-release
		return nil, nil
	})
	resumeCaptureTimeout = 100 * time.Millisecond
	start := time.Now()
	f.unconfirmed(t, f.resume(t))
	if took := time.Since(start); took >= resumeListTimeout {
		t.Errorf("the resume took %s, as long as a listing may take on its own", took)
	}
}

// A listing that fails confirms nothing, and the next one can.
func TestResumeCaptureListingFails(t *testing.T) {
	prevEvery := resumeListEvery
	resumeListEvery = 10 * time.Millisecond
	t.Cleanup(func() { resumeListEvery = prevEvery })

	t.Run("always", func(t *testing.T) {
		f := goesOnFixture(t, func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			return nil, errors.New("no listing")
		})
		f.unconfirmed(t, f.resume(t))
	})
	t.Run("once", func(t *testing.T) {
		calls := 0
		var f *olderRecordFixture
		f = goesOnFixture(t, func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("no listing")
			}
			return []removalpass.ClaudeSessionRow{f.row(resumeTestSessionID[:8], resumeTestSessionID, true)}, nil
		})
		stderr := f.resume(t)
		f.recordsUnder(t, resumeTestSessionID)
		if strings.Contains(stderr, "could not confirm") {
			t.Errorf("resume says it couldn't confirm the id: %s", stderr)
		}
		if calls != 2 {
			t.Errorf("%d listings, want 2", calls)
		}
	})
}

// The capture lists the sessions only while an older record could be the
// worker's, and then no more often than its interval.
func TestResumeCaptureListsSparingly(t *testing.T) {
	for _, c := range []struct {
		name      string
		short, id string
		want      int
	}{
		{name: "another session's unchanged record", short: olderSessionID[:8], id: olderSessionID, want: 0},
		{name: "the recorded session's record", short: resumeTestSessionID[:8], id: resumeTestSessionID, want: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			prevEvery := resumeListEvery
			resumeListEvery = time.Minute
			t.Cleanup(func() { resumeListEvery = prevEvery })
			f := newOlderRecordFixture(t)
			f.putRecord(t, c.short, c.id, "")
			calls := 0
			f.at = func() {
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
					calls++
					return nil, nil
				}
			}
			f.unconfirmed(t, f.resume(t))
			if calls != c.want {
				t.Errorf("%d listings, want %d", calls, c.want)
			}
		})
	}
}

// A capture that finds nothing in time, or two sessions, names dispatch only
// in dispatch's own message.
func TestCaptureErrorsNameTheirCommand(t *testing.T) {
	dir := t.TempDir()
	records := claudeLaunchSpec().Records

	_, _, err := captureSessionID(records, t.TempDir(), dir, 0, nil, time.Millisecond)
	want := fmt.Sprintf("dispatch: capture timed out after 0s waiting for a session with cwd %q", dir)
	if err == nil || err.Error() != want {
		t.Errorf("dispatch's timeout says %v, want %s", err, want)
	}

	t.Run("resume's timeout", func(t *testing.T) {
		f := newOlderRecordFixture(t)
		stderr := f.resume(t)
		f.unconfirmed(t, stderr)
		if !strings.Contains(stderr, ": capture timed out after ") || strings.Contains(stderr, "dispatch: capture") {
			t.Errorf("resume's warning: %s", stderr)
		}
	})
	t.Run("resume's two sessions", func(t *testing.T) {
		f := newOlderRecordFixture(t)
		f.at = func() {
			f.putRecord(t, lifecycleNewID[:8], lifecycleNewID, "")
			f.putRecord(t, olderSessionID[:8], olderSessionID, "")
		}
		stderr := f.resume(t)
		f.unconfirmed(t, stderr)
		if !strings.Contains(stderr, ": capture ambiguous: ") || strings.Contains(stderr, "dispatch: capture") {
			t.Errorf("resume's warning: %s", stderr)
		}
	})
}
