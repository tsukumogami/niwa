package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// After a niwa upgrade a wake re-applies the review's settings with the new
// guard path. When that wake then stops before it is sent, for a cause that
// passes, a later pass still wakes the review: the settings on disk are the
// ones niwa wrote, so they aren't an edit by the session.
func TestContinueReview_AStoppedWakeAfterAnUpgradeIsTriedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		state string
		stop  func(t *testing.T, f *watchContinueFixture) (undo func())
	}{
		"the draft can't be read": {watchDeferDraftUnreadable, func(t *testing.T, f *watchContinueFixture) func() {
			writeReviewDraft(t, f.inst, "LGTM\n", timeNow())
			prev := reviewDraftReader
			failDraftReads(t)
			return func() { reviewDraftReader = prev }
		}},
		"the record can't be written": {watchDeferMarkerWrite, func(t *testing.T, f *watchContinueFixture) func() {
			prev := saveStagedRecordFunc
			saveStagedRecordFunc = func(string, watch.StagedRecord) error { return errors.New("no space left on device") }
			t.Cleanup(func() { saveStagedRecordFunc = prev })
			return func() { saveStagedRecordFunc = prev }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(watch.SetGuardBinPath("/old/niwa"))
			f := newWatchContinueFixture(t, true, nil)
			watch.SetGuardBinPath("/new/niwa")
			undo := tc.stop(t, f)
			out, _, err := f.run(t)
			if err != nil {
				t.Fatalf("continueReview: %v\n%s", err, out)
			}
			assertDeferLine(t, out, tc.state)

			undo()
			out, _, err = f.run(t)
			f.assertDelivered(t, out, err, 1, watchCharHeadSHA)
		})
	}
}

// A follow-up refused at the same point leaves the review as wakeable as a
// continuation does.
func TestReviewFollowup_AStoppedWakeAfterAnUpgradeIsTriedAgain(t *testing.T) {
	t.Cleanup(watch.SetGuardBinPath("/old/niwa"))
	f := newFollowupFixture(t, true, func(_ *watchContinueFixture, s *watchContinueSetup) { s.Record.GuardPath = "/old/niwa" })
	watch.SetGuardBinPath("/new/niwa")
	prev := saveStagedRecordFunc
	t.Cleanup(func() { saveStagedRecordFunc = prev })
	saveStagedRecordFunc = func(string, watch.StagedRecord) error { return errors.New("no space left on device") }
	if _, _, err := f.followup(t, false, false); err == nil || !strings.Contains(err.Error(), ": "+retaskStateUnknown+": ") {
		t.Fatalf("follow-up = %v, want it refused %s", err, retaskStateUnknown)
	}

	saveStagedRecordFunc = prev
	if _, _, err := f.followup(t, false, false); err != nil {
		t.Fatalf("the second follow-up was refused: %v", err)
	}
}

// Settings that can't be put back are said on stderr, since every later wake
// then refuses the review.
func TestPutBackReviewSettings_SaysWhenItFails(t *testing.T) {
	var errOut bytes.Buffer
	putBackReviewSettings(&errOut, func() error { return errors.New("read-only file system") })
	if !strings.Contains(errOut.String(), "couldn't be put back") {
		t.Errorf("stderr = %q, want the warning", errOut.String())
	}
}
