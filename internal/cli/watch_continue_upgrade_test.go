package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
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
			staged := f.loadRecord(t).ReadPlaces
			before := string(settingsText(t, staged.Settings))
			undo := tc.stop(t, f)
			out, _, err := f.run(t)
			if err != nil {
				t.Fatalf("continueReview: %v\n%s", err, out)
			}
			assertDeferLine(t, out, tc.state)
			// The launch's file is whole again, and the record still fits it.
			if got := string(settingsText(t, staged.Settings)); got != before {
				t.Errorf("the launch's file after the stopped wake holds\n%s\nwant\n%s", got, before)
			}
			if kept := f.loadRecord(t).ReadPlaces; !reflect.DeepEqual(kept, staged) || kept.CheckLaunchFile() != nil {
				t.Errorf("the record after the stopped wake: guard %q, %v", kept.Guard, kept.CheckLaunchFile())
			}

			undo()
			out, _, err = f.run(t)
			f.assertDelivered(t, out, err, 1, watchCharHeadSHA)
			assertRenewedLaunchFile(t, f, before)
		})
	}
}

// assertRenewedLaunchFile requires the launch's file, before at the stage, to
// run only this niwa's hooks, to hold the env it had, to be the user's alone
// and to have the hash the record holds.
func assertRenewedLaunchFile(t *testing.T, f *watchContinueFixture, before string) {
	t.Helper()
	places := f.loadRecord(t).ReadPlaces
	if err := places.CheckLaunchFile(); err != nil || places.Guard != "/new/niwa" {
		t.Errorf("the record holds guard %q: %v", places.Guard, err)
	}
	text := string(settingsText(t, places.Settings))
	if strings.Contains(text, "/old/niwa") || !strings.Contains(text, "'/new/niwa' watch guard-bash") {
		t.Error("the launch's file doesn't run this niwa's hooks alone")
	}
	env := func(text string) map[string]string {
		var doc struct{ Env map[string]string }
		if err := json.Unmarshal([]byte(text), &doc); err != nil || len(doc.Env) == 0 {
			t.Fatalf("the launch's file holds no env (%v)", err)
		}
		return doc.Env
	}
	if got, want := env(text), env(before); !reflect.DeepEqual(got, want) {
		t.Errorf("env after the wake = %v, want %v", got, want)
	}
	if info, err := os.Stat(places.Settings); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the launch's file: %v (err %v), want mode 0600", info, err)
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
	staged := f.loadRecord(t).ReadPlaces
	before := string(settingsText(t, staged.Settings))
	if _, _, err := f.followup(t, false, false); err == nil || !strings.Contains(err.Error(), ": "+retaskStateUnknown+": ") {
		t.Fatalf("follow-up = %v, want it refused %s", err, retaskStateUnknown)
	}
	if got := string(settingsText(t, staged.Settings)); got != before || staged.CheckLaunchFile() != nil {
		t.Errorf("the launch's file wasn't put back: %v", staged.CheckLaunchFile())
	}

	saveStagedRecordFunc = prev
	if _, _, err := f.followup(t, false, false); err != nil {
		t.Fatalf("the second follow-up was refused: %v", err)
	}
	assertRenewedLaunchFile(t, f, before)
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

// olderHooks gives the launch's file other hook text at this niwa's own path,
// as an upgrade in place leaves it, with the hash the record holds, and
// returns the file's text.
func olderHooks(t *testing.T, f *watchContinueFixture) string {
	t.Helper()
	rec := f.loadRecord(t)
	text := string(settingsText(t, rec.ReadPlaces.Settings))
	older := strings.ReplaceAll(text, "watch guard-bash", "watch guard-bash --older")
	if older == text {
		t.Fatal("the hooks weren't changed, so the test shows nothing")
	}
	if err := os.WriteFile(rec.ReadPlaces.Settings, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(older))
	rec.ReadPlaces.SettingsSum = hex.EncodeToString(sum[:])
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	return older
}

// A niwa upgraded in place keeps its path and can have other hooks. A wake
// writes them into the launch's file and records its new hash, also when
// nothing else of the review changed. A file that isn't the recorded one, by
// one byte, is refused and stays as it is.
func TestWakeRenewsChangedHooksAtTheSamePath(t *testing.T) {
	for name, wake := range map[string]func(t *testing.T, f *watchContinueFixture) (refused bool){
		"continuation": func(t *testing.T, f *watchContinueFixture) bool {
			out, _, err := f.run(t)
			if err != nil {
				t.Fatalf("continueReview: %v\n%s", err, out)
			}
			return strings.Contains(out, watchDeferSavedOptions)
		},
		"follow-up": func(t *testing.T, f *watchContinueFixture) bool {
			_, _, err := f.followup(t, false, false)
			return err != nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(watch.SetGuardBinPath("/new/niwa"))
			f := newFollowupFixture(t, true, nil)
			older := olderHooks(t, f)
			path := f.loadRecord(t).ReadPlaces.Settings
			if err := os.WriteFile(path, []byte(older+" "), 0o600); err != nil {
				t.Fatal(err)
			}
			if !wake(t, f) || len(wakeCalls(f.calls(t))) != 0 {
				t.Fatal("a file with one byte more was accepted")
			}
			if got := string(settingsText(t, path)); got != older+" " {
				t.Error("the refused file was changed")
			}

			if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
				t.Fatal(err)
			}
			if wake(t, f) || len(wakeCalls(f.calls(t))) != 1 {
				t.Fatal("the recorded file was refused")
			}
			assertRenewedLaunchFile(t, f, older)
			if strings.Contains(string(settingsText(t, path)), "--older") {
				t.Error("the launch's file still holds the older hooks")
			}
		})
	}
}
