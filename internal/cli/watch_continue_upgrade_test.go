package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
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
			prev := sessionlist.ReviewDraftReader
			failDraftReads(t)
			return func() { sessionlist.ReviewDraftReader = prev }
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

// Only settings the record vouches for are put back. An edit the review's
// session made is never restored, nor recorded as niwa's own: one made before
// the wake's checks stays undone by the re-apply, and one made while the head
// is fetched stays on disk, where the next pass refuses it.
func TestContinueReview_AStoppedWakeNeverPutsBackAnEdit(t *testing.T) {
	for name, whileFetching := range map[string]bool{"before the checks": false, "during the fetch": true} {
		t.Run(name, func(t *testing.T) {
			f := newWatchContinueFixture(t, true, nil)
			path := filepath.Join(f.inst, ".claude", "settings.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := workspace.SaveState(f.inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, Created: timeNow(),
				ManagedFiles: []workspace.ManagedFile{{Path: path, ContentHash: workspace.HashBytes(original)}}}); err != nil {
				t.Fatal(err)
			}
			edited := bytes.Replace(original, []byte(`"defaultMode": "`+watch.ReviewPermissionMode+`"`), []byte(`"defaultMode": "bypassPermissions"`), 1)
			if bytes.Equal(edited, original) {
				t.Fatal("the settings weren't edited, so the test shows nothing")
			}
			edit := func() {
				if err := os.WriteFile(path, edited, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if whileFetching {
				prev := fetchPRHeadFunc
				t.Cleanup(func() { fetchPRHeadFunc = prev })
				fetchPRHeadFunc = func(context.Context, string, string, string, string) error { edit(); return nil }
			} else {
				edit()
			}
			opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
			if err != nil {
				t.Fatal(err)
			}
			wc := &watchContinuation{
				root: f.root, pr: watchCharPR, rec: f.loadRecord(t), inst: f.inst,
				head:    github.PullHead{SHA: watchCharHeadSHA, CloneURL: watchCharCloneURL},
				sandbox: true, stderr: io.Discard,
			}
			var de *watchDeferError
			if err := wc.preWake(t.Context(), workerSnapshot{Options: opts}); !errors.As(err, &de) || de.State != watchDeferSettingsDigest {
				t.Fatalf("preWake = %v, want a %s refusal", err, watchDeferSettingsDigest)
			}

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if want := whileFetching; bytes.Equal(got, edited) != want {
				t.Errorf("the edit is on disk: %v, want %v", !want, want)
			}
			state, err := workspace.LoadState(f.inst)
			if err != nil {
				t.Fatal(err)
			}
			for _, mf := range state.ManagedFiles {
				if mf.ContentHash == workspace.HashBytes(edited) {
					t.Error("the edit is recorded as niwa's own file")
				}
			}
		})
	}
}
