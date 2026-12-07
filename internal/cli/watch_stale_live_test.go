package cli

import (
	"strings"
	"testing"
)

// TestRunWatchOnce_StaleLiveReviewNeverStagesASecond: a staged review whose PR
// was force-pushed off the reviewed head reads stale, but while its review
// session's job entry is listed, a pass never stages a second review for the
// PR beside it. The record stays and nothing is destroyed.
//
// An idle session is continued in place at the new head, as any live idle
// review is. A busy one is deferred pass after pass; once the user dismisses
// it, the next pass discards the record and stages a fresh review.
func TestRunWatchOnce_StaleLiveReviewNeverStagesASecond(t *testing.T) {
	t.Run("idle_session_is_continued", func(t *testing.T) {
		p := newWatchPassFixture(t, false, nil)
		p.setCompare("diverged")

		out, err := p.pass(t)
		if err != nil {
			t.Fatalf("pass returned %v\nstdout:\n%s", err, out)
		}
		p.assertNoSecondReview(t, out)
		if _, wakes := p.counts(t); wakes != 1 {
			t.Errorf("wakes = %d, want 1: the live idle review is continued at the new head", wakes)
		}
		if rec := p.loadRecord(t); rec.DispatchedSHA != watchCharHeadSHA {
			t.Errorf("DispatchedSHA = %q, want the new head %q after the continuation", rec.DispatchedSHA, watchCharHeadSHA)
		}
	})

	t.Run("busy_session_is_kept_until_dismissed", func(t *testing.T) {
		p := newWatchPassFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Status = "busy"
		})
		p.setCompare("diverged")

		for i := 0; i < 2; i++ {
			out, err := p.pass(t)
			if err != nil {
				t.Fatalf("pass %d returned %v\nstdout:\n%s", i+1, err, out)
			}
			p.assertNoSecondReview(t, out)
			if !strings.Contains(out, "kept staged review for acme/widget#7") {
				t.Errorf("pass %d didn't say it kept the stale review:\n%s", i+1, out)
			}
			if _, wakes := p.counts(t); wakes != 0 {
				t.Errorf("pass %d: wakes = %d, want 0 for a busy session", i+1, wakes)
			}
		}

		p.dismiss(t)
		out, err := p.pass(t)
		if err != nil {
			t.Fatalf("pass after the dismissal returned %v\nstdout:\n%s", err, out)
		}
		if !strings.Contains(out, "discarding staged review for acme/widget#7") {
			t.Errorf("the pass didn't discard the dismissed review:\n%s", out)
		}
		if p.provisions != 1 {
			t.Errorf("provisions = %d after the dismissal, want a fresh stage", p.provisions)
		}
	})
}

// assertNoSecondReview checks that the pass staged nothing for the PR, kept the
// original record and instance, and destroyed nothing.
func (p *watchPassFixture) assertNoSecondReview(t *testing.T, out string) {
	t.Helper()
	if p.provisions != 0 || len(p.fakes.launches) != 0 {
		t.Fatalf("watch staged a second review for acme/widget#7 while the first review's job entry is listed (provisions = %d, launches = %d)\nstdout:\n%s",
			p.provisions, len(p.fakes.launches), out)
	}
	if rec := p.loadRecord(t); rec.InstancePath != p.inst || rec.SessionID != watchCharSessionID {
		t.Errorf("record = %+v, want the original review's record kept", rec)
	}
	if n := len(*p.fakes.destroyed); n != 0 {
		t.Errorf("instances destroyed = %q, want none while the session is live", *p.fakes.destroyed)
	}
	if !sessionLive(defaultJobsDir(), watchCharSessionID, timeNow()) {
		t.Error("the review session's job entry is gone")
	}
}
