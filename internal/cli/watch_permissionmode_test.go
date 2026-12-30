package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// settingsMode is permissions.defaultMode of the instance's settings.
func settingsMode(t *testing.T, inst string) string {
	t.Helper()
	mode, _ := postureDefaultMode(readReviewSettingsDoc(t, inst))
	return mode
}

// The launch flag and the settings a stage writes name the same mode, for a
// review with and without the sandbox and for a document session.
func TestWatchLaunch_FlagAndSettingsNameTheSameMode(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		name := "review unsandboxed"
		if sandbox {
			name = "review sandboxed"
		}
		t.Run(name, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			client := newPullHeadServer(t)
			cmd, _, _ := newWatchCharCmd()
			stubDispatchRand(t, constByteReader(0xab))
			if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{sandbox: sandbox}); err != nil {
				t.Fatal(err)
			}
			if len(fakes.launches) != 1 {
				t.Fatalf("launches = %d, want 1", len(fakes.launches))
			}
			requirePermissionMode(t, fakes.launches[0].Passthrough, "dontAsk")
			if got := settingsMode(t, fakes.provisioned.path); got != "dontAsk" {
				t.Errorf("settings name mode %q, the launch dontAsk", got)
			}
		})
	}
	t.Run("document", func(t *testing.T) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		stubWatchTrust(t, home, false)
		stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
		stubDispatchRand(t, constByteReader(0xab))
		setReviewCallerEnv(t)
		t.Setenv(config.KotoHomeEnv, filepath.Join(home, "dev-koto"))
		s, _ := newTestDocumentSource(t, root, true)
		if _, err := stageOneDocument(t, s); err != nil {
			t.Fatal(err)
		}
		if len(fakes.launches) != 1 {
			t.Fatalf("launches = %d, want 1", len(fakes.launches))
		}
		requirePermissionMode(t, fakes.launches[0].Passthrough, "dontAsk")
		inst := fakes.launches[0].InstanceDir
		if got := settingsMode(t, inst); got != "dontAsk" {
			t.Errorf("settings name mode %q, the launch dontAsk", got)
		}
		if cmds := preToolUseCommands(readReviewSettingsDoc(t, inst), "Skill"); !containsWith(cmds, "watch guard-skill", "--plugin '"+docPluginName+"'") {
			t.Errorf("the skill guard doesn't name the configured plugin: %q", cmds)
		}
	})
}

// A request without the mode is refused before the launcher runs.
func TestLaunchContainedSession_RefusesWithoutTheMode(t *testing.T) {
	prev := dispatchLaunch
	t.Cleanup(func() { dispatchLaunch = prev })
	launched := 0
	dispatchLaunch = func(context.Context, launchRequest) error { launched++; return nil }
	places := testReadPlaces(t.TempDir())
	if err := places.WriteLaunchSettings(map[string]any{}); err != nil {
		t.Fatal(err)
	}

	// What buildDispatchPassthrough gives for an agent with no mode flag.
	flags := claudeLaunchSpec().Flags
	flags.PermissionMode = ""
	noFlag := buildDispatchPassthrough(flags, "s", "", watch.ReviewPermissionMode)
	for name, pass := range map[string][]string{
		"agent with no mode flag": noFlag,
		"other mode":              {"--permission-mode", "bypassPermissions"},
		"mode twice":              {"--permission-mode", "dontAsk", "--permission-mode", "default"},
	} {
		err := launchContainedSession(context.Background(), launchRequest{Spec: agentplan.LaunchSpec{}, Passthrough: pass}, places)
		if err == nil || !strings.Contains(err.Error(), "--permission-mode") || !strings.Contains(err.Error(), "wasn't started") {
			t.Errorf("%s: error = %v, want a refusal naming the flag", name, err)
		}
	}
	if launched != 0 {
		t.Errorf("the launcher ran %d times for refused requests", launched)
	}
	for _, sources := range [][]string{nil, {"--setting-sources", "user,project"}} {
		req := launchRequest{Passthrough: append([]string{"--permission-mode", "dontAsk"}, sources...)}
		if err := launchContainedSession(context.Background(), req, places); err == nil || !strings.Contains(err.Error(), "--setting-sources") || launched != 0 {
			t.Errorf("setting sources %q: err %v, launches %d, want a refusal naming the flag", sources, err, launched)
		}
	}
	good := launchRequest{Passthrough: []string{"--permission-mode", "dontAsk", "--setting-sources", "user"}}
	if err := launchContainedSession(context.Background(), good, places); err != nil || launched != 1 {
		t.Errorf("a request with the mode and the setting sources: err %v, launches %d", err, launched)
	}
	// Nor does a session start on a settings file that isn't the one written.
	writeTestFile(t, places.Settings, `{"permissions":{}}`)
	if err := launchContainedSession(context.Background(), good, places); err == nil || !strings.Contains(err.Error(), places.Settings) || launched != 1 {
		t.Errorf("a changed settings file: err %v, launches %d, want a refusal naming it", err, launched)
	}
}

// Every launch niwa watch makes goes through launchContainedSession: no other
// function in its files calls the launcher.
func TestWatchFiles_LaunchOnlyThroughTheCheck(t *testing.T) {
	files, err := filepath.Glob("watch*.go")
	if err != nil {
		t.Fatal(err)
	}
	direct, checked := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		direct += strings.Count(string(data), "dispatchLaunch(")
		checked += strings.Count(string(data), ":= launchContainedSession(")
	}
	if direct != 1 || checked != 2 {
		t.Errorf("dispatchLaunch( appears %d times and launchContainedSession is used %d times; want 1 (inside the check) and 2 (review and document)", direct, checked)
	}
}

// A continued review keeps the mode it was launched with: the saved options
// the wake re-applies name it, and so do the settings after the continuation.
func TestContinueReview_KeepsTheMode(t *testing.T) {
	for _, sandbox := range []bool{false, true} {
		f := newWatchContinueFixture(t, sandbox, nil)
		out, _, err := f.run(t)
		if err != nil || !strings.Contains(out, "niwa watch: continued review for") {
			t.Fatalf("sandbox=%v: continueReview: %v\n%s", sandbox, err, out)
		}
		opts, err := readSavedOptions(defaultJobsDir(), watchCharSessionID)
		if err != nil {
			t.Fatal(err)
		}
		requirePermissionMode(t, opts, "dontAsk")
		if got := settingsMode(t, f.inst); got != "dontAsk" {
			t.Errorf("sandbox=%v: settings name mode %q after the continuation", sandbox, got)
		}
	}
}

// A review whose saved options don't set the mode is never woken.
func TestContinueReview_RefusesAReviewStagedWithoutTheMode(t *testing.T) {
	f := newWatchContinueFixture(t, false, func(f *watchContinueFixture, s *watchContinueSetup) {
		s.Session.Respawn = withoutMode(testReviewLaunch(f.inst, watchContinueHandle, "p", "", false, testPlaces(f.inst, false), watchLaunchEnv(f.root, s.Record.ReapKey)).Passthrough)
	})
	out, _, err := f.run(t)
	if strings.Contains(out, "niwa watch: continued review for") || slices.Contains(f.eventLog(), "wake") {
		t.Fatalf("the review was woken without the mode: err %v, events %v\n%s", err, f.eventLog(), out)
	}
	if !strings.Contains(out, watchDeferSavedOptions) || !strings.Contains(out, "--permission-mode") {
		t.Errorf("the output doesn't say the saved options lack --permission-mode:\n%s", out)
	}
}

// withoutMode drops the --permission-mode pair from opts.
func withoutMode(opts []string) []string {
	i := slices.Index(opts, "--permission-mode")
	return slices.Delete(slices.Clone(opts), i, i+2)
}

// A shell with another KOTO_HOME than the pass that staged a document session
// had is told which one to set, by decide and by open, and never to discard
// the session. With it set, both go on.
func TestDocument_OtherKotoHomeNamesTheOneToSet(t *testing.T) {
	refused := func(t *testing.T, f *watchDecideFixture, err error) {
		t.Helper()
		want := fmt.Sprintf("KOTO_HOME set to %q", filepath.Join(f.home, ".koto"))
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "discard") {
			t.Errorf("err = %v, want a refusal that says %s and names no discard", err, want)
		}
	}
	t.Run("decide", func(t *testing.T) {
		f := setupDecide(t)
		t.Setenv("KOTO_HOME", t.TempDir())
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideFailed {
			t.Errorf("err = %v, want %s", err, decideFailed)
		}
		refused(t, f, err)
		f.assertNothingRecorded(t)
		t.Setenv("KOTO_HOME", filepath.Join(f.home, ".koto"))
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
			t.Errorf("decide with the staged KOTO_HOME: %v", err)
		}
	})
	t.Run("open", func(t *testing.T) {
		f := setupDecide(t)
		prev := readSavedOptionsFunc
		t.Cleanup(func() { readSavedOptionsFunc = prev })
		readSavedOptionsFunc = func(string, string) ([]string, error) {
			return testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", f.store, testDocumentPlaces(f.inst, f.store), launchplan.EnvShape{ReapKey: "k"}).Passthrough, nil
		}
		t.Setenv("KOTO_HOME", t.TempDir())
		_, attached, err := f.openDocument(t)
		refused(t, f, err)
		if len(attached) != 0 {
			t.Errorf("attached %v, want nothing", attached)
		}
		t.Setenv("KOTO_HOME", filepath.Join(f.home, ".koto"))
		if _, _, err := f.openDocument(t); err != nil {
			t.Errorf("open with the staged KOTO_HOME: %v", err)
		}
	})
	// Settings that differ in anything else too keep the other refusal.
	t.Run("another difference", func(t *testing.T) {
		f := setupDecide(t)
		editReviewSettings(t, f.inst, func(s map[string]any) { s["disableAllHooks"] = true })
		t.Setenv("KOTO_HOME", t.TempDir())
		if _, _, err := f.openDocument(t); err == nil || strings.Contains(err.Error(), "KOTO_HOME") {
			t.Errorf("err = %v, want the refusal for settings that aren't niwa's", err)
		}
	})
}

// A host or configuration problem keeps open from checking a review, so its
// refusal says to fix that and doesn't send the reader to discard the review.
// Settings that don't match still do.
func TestWatchOpen_UnresolvedPostureKeepsTheReview(t *testing.T) {
	prevPlan := reviewFollowupPlanFunc
	t.Cleanup(func() { reviewFollowupPlanFunc = prevPlan })
	for _, tt := range []struct {
		name    string
		planErr error
		discard bool
	}{
		{"posture can't be resolved", errors.New("run `niwa setup-sandbox` once to enable it"), false},
		{"settings don't match", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newWatchOpenFixture(t)
			watchOpenContainedFunc = checkOpenContained
			reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{sandbox: true}, tt.planErr }
			f.rec.InstancePath = t.TempDir()
			f.rec.ReadPlaces = testReadPlaces(f.rec.InstancePath)
			writeTestFile(t, filepath.Join(f.rec.InstancePath, ".claude", "settings.json"), `{}`)
			_, err := f.open(t, &fakeWatchOpenClient{
				requested:           requestedPR(7),
				fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{7: {SHA: "aaaa111"}}},
			})
			if err == nil || len(f.attached) != 0 || !f.recordKept(t) {
				t.Fatalf("err %v, attached %v, record kept %v; want a refusal that keeps the review", err, f.attached, f.recordKept(t))
			}
			if got := strings.Contains(err.Error(), dismissReviewHint(f.rec)); got != tt.discard {
				t.Errorf("discard advice = %v, want %v: %v", got, tt.discard, err)
			}
			if tt.planErr != nil && (!strings.Contains(err.Error(), tt.planErr.Error()) ||
				!strings.Contains(err.Error(), "then run niwa watch open "+f.rec.Handle+" again")) {
				t.Errorf("the refusal doesn't name the fix and the next command: %v", err)
			}
		})
	}
}

// watch open's check, on a real instance and saved options.
func TestCheckOpenContained_Review(t *testing.T) {
	check := func(t *testing.T, sandbox bool, mod func(*watchContinueFixture, *watchContinueSetup), after func(*watchContinueFixture)) error {
		t.Helper()
		f := newWatchContinueFixture(t, sandbox, mod)
		prev := reviewFollowupPlanFunc
		reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{sandbox: sandbox}, nil }
		t.Cleanup(func() { reviewFollowupPlanFunc = prev })
		if after != nil {
			after(f)
		}
		rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
		if err != nil {
			t.Fatal(err)
		}
		return checkOpenContained(context.Background(), rec, nil)
	}
	for _, sandbox := range []bool{false, true} {
		if err := check(t, sandbox, nil, nil); err != nil {
			t.Errorf("sandbox=%v: a review staged by this niwa was refused: %v", sandbox, err)
		}
	}
	err := check(t, false, func(f *watchContinueFixture, s *watchContinueSetup) {
		s.Session.Respawn = withoutMode(testReviewLaunch(f.inst, watchContinueHandle, "p", "", false, testPlaces(f.inst, false), watchLaunchEnv(f.root, s.Record.ReapKey)).Passthrough)
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "--permission-mode") {
		t.Errorf("saved options without the mode: %v, want a refusal naming the flag", err)
	}
	err = check(t, false, nil, func(f *watchContinueFixture) {
		writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.json"), `{}`)
	})
	if err == nil || !strings.Contains(err.Error(), "settings.json") {
		t.Errorf("settings without the mode and tool list: %v, want a refusal naming the file", err)
	}
	if err := check(t, true, nil, func(f *watchContinueFixture) {
		writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.local.json"), "")
	}); err != nil {
		t.Errorf("an empty settings.local.json, as the sandbox leaves while a command runs: %v", err)
	}
	if err := check(t, true, nil, func(f *watchContinueFixture) {
		empty := filepath.Join(f.inst, "empty")
		writeTestFile(t, empty, "")
		if err := os.Symlink(empty, filepath.Join(f.inst, ".claude", "settings.local.json")); err != nil {
			t.Fatal(err)
		}
	}); err == nil || !strings.Contains(err.Error(), "settings.local.json") {
		t.Errorf("a link to an empty file: %v, want a refusal naming settings.local.json", err)
	}
	for _, local := range []string{`{"disableAllHooks":true}`, `{"permissions":{"defaultMode":"acceptEdits"}}`, `{`} {
		err = check(t, false, nil, func(f *watchContinueFixture) {
			writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.local.json"), local)
		})
		if err == nil || !strings.Contains(err.Error(), "settings.local.json") {
			t.Errorf("settings.local.json %s: %v, want a refusal naming the file", local, err)
		}
	}
}

// A refused check attaches nothing, keeps the record and names discard.
func TestWatchOpen_RefusesAnUncontainedReview(t *testing.T) {
	f := newWatchOpenFixture(t)
	f.containedErr = os.ErrInvalid
	client := &fakeWatchOpenClient{
		fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{7: {SHA: "aaaa111"}}},
		requested:           requestedPR(7),
	}
	_, err := f.open(t, client)
	if err == nil || !strings.Contains(err.Error(), "niwa watch discard rev0001") || !strings.Contains(err.Error(), "Read its draft in") || !strings.Contains(err.Error(), os.ErrInvalid.Error()) {
		t.Fatalf("err = %v, want the check's refusal and the discard command", err)
	}
	if len(f.attached) != 0 || !f.recordKept(t) || len(f.destroyed) != 0 {
		t.Errorf("attached %v, destroyed %v", f.attached, f.destroyed)
	}
}

// A document session staged by an older niwa: its settings are as they were
// staged but don't hold what this niwa requires. decide says so under its own
// word and doesn't call it tampering, and open refuses it.
func TestDocumentStagedEarlier(t *testing.T) {
	stagedEarlier := func(t *testing.T) *watchDecideFixture {
		f := setupDecide(t)
		path := filepath.Join(f.inst, ".claude", "settings.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		old := strings.Replace(string(data), `"defaultMode": "dontAsk"`, `"defaultMode": "default"`, 1)
		if old == string(data) {
			t.Fatal("the settings don't name the mode")
		}
		writeTestFile(t, path, old)
		if f.rec.SettingsDigest, err = watch.ReviewSettingsDigest(f.inst); err != nil {
			t.Fatal(err)
		}
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
		return f
	}
	advice := func(f *watchDecideFixture) string {
		return "Read the draft in " + f.inst + ". Move it out of the instance if you want to keep it, or delete it. " +
			"Then have a person run niwa watch discard " + decideTestHandle + " from a terminal."
	}
	t.Run("decide", func(t *testing.T) {
		f := stagedEarlier(t)
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if decideWord(err) != decideStagedEarlier {
			t.Fatalf("err = %v, want %s", err, decideStagedEarlier)
		}
		for _, want := range []string{"older niwa", advice(f)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal doesn't say %q: %v", want, err)
			}
		}
		// The refusal says what to do, not which setting differs.
		if strings.Contains(err.Error(), "defaultMode") {
			t.Errorf("the refusal names a setting: %v", err)
		}
		f.assertNothingRecorded(t)
	})
	t.Run("open", func(t *testing.T) {
		f := stagedEarlier(t)
		_, attached, err := f.openDocument(t)
		if err == nil || len(attached) != 0 || !strings.Contains(err.Error(), advice(f)) {
			t.Fatalf("attached %v, err %v; want a refusal giving the discard advice", attached, err)
		}
		if strings.Contains(err.Error(), "watch decide") {
			t.Errorf("open points at decide, which refuses this session too: %v", err)
		}
	})
}

// The same check for a document session: its own settings, and the mode in its
// saved options.
func TestCheckOpenContained_Document(t *testing.T) {
	f := setupDecide(t)
	rec := f.rec
	rec.ShortID, rec.SessionID = "doc00001", watchCharSessionID
	var opts []string
	prev := readSavedOptionsFunc
	readSavedOptionsFunc = func(string, string) ([]string, error) { return opts, nil }
	t.Cleanup(func() { readSavedOptionsFunc = prev })
	check := func() error { return checkOpenContained(context.Background(), rec, &f.store) }

	staged := testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", f.store, rec.ReadPlaces, launchplan.EnvShape{ReapKey: "k"}).Passthrough
	opts = staged
	if err := check(); err != nil {
		t.Errorf("a document session staged by this niwa was refused: %v", err)
	}
	opts = withoutMode(staged)
	if err := check(); err == nil || !strings.Contains(err.Error(), "--permission-mode") {
		t.Errorf("saved options without the mode: %v, want a refusal naming the flag", err)
	}
	// The mode alone was enough before the launch carried the sandbox.
	opts = []string{"--permission-mode", watch.ReviewPermissionMode}
	if err := check(); err == nil || !strings.Contains(err.Error(), "--settings") {
		t.Errorf("saved options without the launch settings: %v, want a refusal naming the flag", err)
	}
	opts = staged
	writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.json"), `{}`)
	if err := check(); err == nil || !strings.Contains(err.Error(), "settings.json") {
		t.Errorf("settings without the mode and tool list: %v, want a refusal naming the file", err)
	}
}
