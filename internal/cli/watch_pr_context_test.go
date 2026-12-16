package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// assertPRContextWritten requires pr-context/pr.json and diff.patch in the
// instance, with the PR text in the files.
func assertPRContextWritten(t *testing.T, inst string) {
	t.Helper()
	dir := filepath.Join(inst, watch.DefaultContextRelDir)
	for _, name := range []string{watch.PRContextJSONName, watch.PRContextDiffName} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		if !strings.Contains(string(b), watchCharHostileText) {
			t.Errorf("%s doesn't hold the PR's text", name)
		}
	}
}

// assertNoPRTextInLaunch requires the PR's own text to stay out of
// everything the launch hands Claude Code: the prompt and its flags.
func assertNoPRTextInLaunch(t *testing.T, req launchRequest) {
	t.Helper()
	parts := append([]string{req.Prefix, req.Body}, req.Passthrough...)
	for _, p := range parts {
		if strings.Contains(p, watchCharHostileText) {
			t.Fatalf("the PR's text reached the launch's prompt or flags")
		}
	}
}

// TestStageReview_PRContext: the stage fetches the PR's metadata and diff
// before it provisions anything and writes them into pr-context/, never into
// the prompt; a fetch failure fails the stage with nothing provisioned and
// the PR unrecorded.
func TestStageReview_PRContext(t *testing.T) {
	t.Run("written", func(t *testing.T) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		stubWatchTrust(t, home, false)
		client := newPullHeadServer(t)
		cmd, _, _ := newWatchCharCmd()
		stubDispatchRand(t, constByteReader(0xab))

		if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{sandbox: true}); err != nil {
			t.Fatalf("stageReview: %v", err)
		}
		if fakes.contextFetches != 1 {
			t.Errorf("context fetches = %d, want 1", fakes.contextFetches)
		}
		if len(fakes.launches) != 1 {
			t.Fatalf("launches = %d, want 1", len(fakes.launches))
		}
		assertPRContextWritten(t, fakes.provisioned.path)
		assertNoPRTextInLaunch(t, fakes.launches[0])
	})

	t.Run("fetch_failure_provisions_nothing", func(t *testing.T) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		fakes.contextErr = errors.New("context boom")
		stubWatchTrust(t, home, false)
		client := newPullHeadServer(t)
		cmd, _, _ := newWatchCharCmd()

		err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{sandbox: true})
		if err == nil || !strings.Contains(err.Error(), "context boom") {
			t.Fatalf("stageReview error = %v, want the context fetch's", err)
		}
		if fakes.provisioned.path != "" {
			t.Errorf("an instance was provisioned at %s after the context fetch failed", fakes.provisioned.path)
		}
		if len(fakes.fetches) != 0 || len(fakes.launches) != 0 {
			t.Errorf("head fetches = %d, launches = %d, want none", len(fakes.fetches), len(fakes.launches))
		}
		if _, err := watch.LoadStagedRecord(root, "watch_acme_widget_7"); err == nil {
			t.Errorf("the PR was recorded as staged after the context fetch failed")
		}
	})
}

// TestContinueReview_PRContext: a continuation fetches the refreshed context
// before it stops the session and writes it after the stop settles, leaving
// the settings digest as it was; a fetch failure is a pass error before any
// stop.
func TestContinueReview_PRContext(t *testing.T) {
	t.Run("refreshed", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		before := f.loadRecord(t)
		if out, _, err := f.run(t); err != nil {
			t.Fatalf("continueReview: %v\nstdout:\n%s", err, out)
		}
		if f.fakes.contextFetches != 1 {
			t.Errorf("context fetches = %d, want 1", f.fakes.contextFetches)
		}
		assertPRContextWritten(t, f.inst)
		if !slices.Contains(f.eventLog(), "wake") {
			t.Fatalf("events %q, want a wake", f.eventLog())
		}
		after := f.loadRecord(t)
		if after.SettingsDigest != before.SettingsDigest {
			t.Errorf("settings digest changed:\n before %s\n after  %s", before.SettingsDigest, after.SettingsDigest)
		}
		digest, err := watch.ReviewSettingsDigest(f.inst)
		if err != nil {
			t.Fatalf("ReviewSettingsDigest: %v", err)
		}
		if digest != f.stageDigest {
			t.Errorf("the instance's settings digest moved after writing pr-context/")
		}
	})

	t.Run("fetch_failure_before_stop", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, nil)
		f.fakes.contextErr = errors.New("context boom")
		before := f.recordBytes(t)

		_, _, err := f.run(t)
		if err == nil || !strings.Contains(err.Error(), "context boom") {
			t.Fatalf("continueReview error = %v, want the context fetch's", err)
		}
		for _, e := range f.eventLog() {
			if strings.HasPrefix(e, "stop:") || e == "fetch" || e == "wake" {
				t.Fatalf("events %q, want no stop, fetch or wake after the context fetch failed", f.eventLog())
			}
		}
		if _, err := os.Stat(filepath.Join(f.inst, watch.DefaultContextRelDir)); !os.IsNotExist(err) {
			t.Errorf("pr-context/ exists after the context fetch failed (stat err %v)", err)
		}
		if got := f.recordBytes(t); string(got) != string(before) {
			t.Errorf("the staged record changed after the context fetch failed")
		}
	})
}
