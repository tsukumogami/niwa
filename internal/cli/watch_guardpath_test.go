package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// installedNiwa is a file standing in for the niwa a session was staged by.
func installedNiwa(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "niwa-1.0.0", "niwa")
	writeTestFile(t, p, "#!/bin/sh\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// guardPathCases are what can differ after an upgrade, for open. want is a
// part of the refusal, "" when open goes on.
var guardPathCases = []struct {
	name string
	// change is given the instance and returns the path the record holds.
	change func(t *testing.T, inst, old string) string
	want   string
}{
	{"recorded path", func(_ *testing.T, _, old string) string { return old }, ""},
	{"no recorded path", func(*testing.T, string, string) string { return "" }, "aren't the ones"},
	{"another path than the recorded one", func(t *testing.T, _, _ string) string { return installedNiwa(t) }, "aren't the ones"},
	{"settings.json edited", func(t *testing.T, inst, old string) string {
		editReviewSettings(t, inst, func(s map[string]any) { s["model"] = "x" })
		return old
	}, "aren't the ones"},
	{"recorded niwa gone", func(t *testing.T, _, old string) string {
		if err := os.Remove(old); err != nil {
			t.Fatal(err)
		}
		return old
	}, "is gone or can't be run"},
	{"another entry of the instance's settings changed", func(t *testing.T, inst, old string) string {
		writeTestFile(t, filepath.Join(inst, ".claude", "notes.md"), "x")
		return old
	}, "changed since the session was staged"},
}

// open passes a session an earlier niwa staged when only niwa's own path
// differs, and the path is the recorded one of a file nobody edited.
func TestCheckOpenContained_GuardPath(t *testing.T) {
	check := func(t *testing.T, err error, want string) {
		t.Helper()
		if want == "" && err != nil {
			t.Errorf("refused: %v", err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("err = %v, want a refusal saying %q", err, want)
		}
	}
	for _, tt := range guardPathCases {
		for _, sandbox := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{false: "/review off", true: "/review sandboxed"}[sandbox], func(t *testing.T) {
				old := installedNiwa(t)
				t.Cleanup(watch.SetGuardBinPath(old))
				f := newWatchContinueFixture(t, sandbox, nil)
				prev := reviewFollowupPlanFunc
				reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{sandbox: sandbox}, nil }
				t.Cleanup(func() { reviewFollowupPlanFunc = prev })
				rec := f.loadRecord(t)
				rec.GuardPath = tt.change(t, f.inst, old)
				watch.SetGuardBinPath("/new/niwa")
				check(t, checkOpenContained(context.Background(), rec, nil), tt.want)
			})
		}
		t.Run(tt.name+"/document", func(t *testing.T) {
			old := installedNiwa(t)
			t.Cleanup(watch.SetGuardBinPath(old))
			f := setupDecide(t)
			rec := f.rec
			rec.GuardPath = tt.change(t, f.inst, old)
			watch.SetGuardBinPath("/new/niwa")
			check(t, checkOpenContained(context.Background(), rec, &f.store), tt.want)
		})
	}
}

// decide accepts the recorded path too, and goes on when that niwa is gone,
// since it runs none of the session's hooks. A record with no path, or with
// one the hooks don't name, is refused, and edited settings are tampering.
func TestDecide_GuardPath(t *testing.T) {
	for _, tt := range guardPathCases {
		want, known := map[string]string{
			"recorded path":                                    "",
			"recorded niwa gone":                               "",
			"no recorded path":                                 decideStagedEarlier,
			"another path than the recorded one":               decideStagedEarlier,
			"settings.json edited":                             decideStoreTampered,
			"another entry of the instance's settings changed": decideStoreTampered,
		}[tt.name]
		if !known {
			t.Fatalf("no answer listed for the case %q", tt.name)
		}
		t.Run(tt.name, func(t *testing.T) {
			old := installedNiwa(t)
			t.Cleanup(watch.SetGuardBinPath(old))
			f := setupDecide(t)
			f.rec.GuardPath = tt.change(t, f.inst, old)
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
			watch.SetGuardBinPath("/new/niwa")
			_, _, err := runDecide(t, false, decideTestHandle, "accept")
			if want == "" {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if decideWord(err) != want {
				t.Errorf("err = %v, want %s", err, want)
			}
		})
	}
}

// A settings file that would be refused under the running path is refused
// under the recorded one as well: only the path may differ.
func TestCheckOpenContained_GuardPathOnly(t *testing.T) {
	old := installedNiwa(t)
	t.Cleanup(watch.SetGuardBinPath(old))
	f := setupDecide(t)
	path := filepath.Join(f.inst, ".claude", "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	weaker := strings.Replace(string(data), "guard-tools --document", "guard-tools --other", 1)
	if weaker == string(data) {
		t.Fatal("the settings hold no guard-tools --document")
	}
	writeTestFile(t, path, weaker)
	rec := f.rec
	rec.GuardPath = old
	if rec.SettingsDigest, err = watch.ReviewSettingsDigest(f.inst); err != nil {
		t.Fatal(err)
	}
	watch.SetGuardBinPath("/new/niwa")
	if err := checkOpenContained(context.Background(), rec, &f.store); err == nil || !strings.Contains(err.Error(), "aren't the ones") {
		t.Errorf("err = %v, want a refusal for a guard hook this niwa wouldn't write", err)
	}
}

// open passes a review whose launch file holds other hooks at this niwa's own
// path when the file is the recorded one, and refuses it when it isn't.
func TestCheckOpenContained_LaunchFileHash(t *testing.T) {
	f := newWatchContinueFixture(t, true, nil)
	prev := reviewFollowupPlanFunc
	reviewFollowupPlanFunc = func(context.Context) (reviewPlan, error) { return reviewPlan{sandbox: true}, nil }
	t.Cleanup(func() { reviewFollowupPlanFunc = prev })

	older := olderHooks(t, f)
	rec := f.loadRecord(t)
	if err := checkOpenContained(context.Background(), rec, nil); err != nil {
		t.Fatalf("the recorded file was refused: %v", err)
	}
	edited := strings.ReplaceAll(older, "watch guard-bash --older", "watch guard-bash --other")
	if edited == older {
		t.Fatal("the hooks weren't changed, so the test shows nothing")
	}
	if err := os.WriteFile(rec.ReadPlaces.Settings, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkOpenContained(context.Background(), rec, nil); err == nil || !strings.Contains(err.Error(), "isn't as niwa wrote it") {
		t.Errorf("err = %v, want a refusal for a file that isn't the recorded one", err)
	}
}

// A wake after an upgrade leaves no hook naming the earlier niwa and records
// the running one's path, so the review still works once the earlier version
// is removed. A hook at a path the record doesn't hold stays.
func TestContinueReview_ReplacesTheRecordedGuardPath(t *testing.T) {
	// One hook as niwa writes it but at another path, and one at the recorded
	// path that niwa didn't write: niwa ends every command another way.
	const other = `'/other/niwa' watch guard-bash; ec=$?; if [ \"$ec\" = \"0\" ]; then exit 0; else cat >/dev/null 2>&1; exit 2; fi`
	const foreign = `'/old/niwa' watch guard-bash || exit 2`
	run := func(t *testing.T, recorded string) (string, watch.StagedRecord) {
		t.Cleanup(watch.SetGuardBinPath("/old/niwa"))
		f := newWatchContinueFixture(t, true, func(f *watchContinueFixture, s *watchContinueSetup) {
			s.Record.GuardPath = recorded
			s.BeforeApply = func(t *testing.T, inst string) {
				writeTestFile(t, filepath.Join(inst, ".claude", "settings.json"),
					`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"`+other+`"},{"type":"command","command":"`+foreign+`"}]}]}}`)
			}
		})
		watch.SetGuardBinPath("/new/niwa")
		out, _, err := f.run(t)
		f.assertDelivered(t, out, err, 1, watchCharHeadSHA)
		data, err := os.ReadFile(filepath.Join(f.inst, ".claude", "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data), f.loadRecord(t)
	}
	t.Run("recorded", func(t *testing.T) {
		settings, rec := run(t, "/old/niwa")
		if strings.Contains(strings.Replace(settings, foreign, "", 1), "/old/niwa") {
			t.Error("one of niwa's hooks still names the earlier niwa")
		}
		if !strings.Contains(settings, "'/other/niwa' watch guard-bash") || !strings.Contains(settings, foreign) {
			t.Error("a hook niwa didn't write was removed")
		}
		if rec.GuardPath != "/new/niwa" {
			t.Errorf("the record holds %q, want the running niwa's path", rec.GuardPath)
		}
	})
	t.Run("not recorded", func(t *testing.T) {
		if settings, _ := run(t, ""); !strings.Contains(strings.Replace(settings, foreign, "", 1), "/old/niwa") {
			t.Error("a hook niwa's record says nothing about was removed")
		}
	})
}

// A follow-up's wake does the same as a continuation's.
func TestReviewFollowup_ReplacesTheRecordedGuardPath(t *testing.T) {
	t.Cleanup(watch.SetGuardBinPath("/old/niwa"))
	f := newFollowupFixture(t, true, func(_ *watchContinueFixture, s *watchContinueSetup) { s.Record.GuardPath = "/old/niwa" })
	watch.SetGuardBinPath("/new/niwa")
	if _, _, err := f.followup(t, false, false); err != nil {
		t.Fatalf("follow-up refused: %v", err)
	}
	if rec := f.loadRecord(t); rec.GuardPath != "/new/niwa" {
		t.Errorf("the record holds %q, want the running niwa's path", rec.GuardPath)
	}
}

// Where discard isn't the way on, open's refusal says so: decide doesn't
// need a recorded niwa that's gone, and discard keeps one whose koto
// store can't be placed.
func TestWatchOpenDocument_RefusalsDecideOrDiscardCantFollow(t *testing.T) {
	t.Run("recorded niwa gone", func(t *testing.T) {
		old := installedNiwa(t)
		t.Cleanup(watch.SetGuardBinPath(old))
		f := setupDecide(t)
		f.rec.GuardPath = old
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(old); err != nil {
			t.Fatal(err)
		}
		watch.SetGuardBinPath("/new/niwa")
		_, attached, err := f.openDocument(t)
		if err == nil || len(attached) != 0 {
			t.Fatalf("attached %v, err %v; want a refusal", attached, err)
		}
		decide := strings.Index(err.Error(), "first try niwa watch decide "+decideTestHandle+" with accept or discard")
		if decide < 0 || strings.Index(err.Error(), discardDocumentAdvice(f.rec)) < decide {
			t.Errorf("the refusal doesn't name decide before discard: %v", err)
		}
	})
	t.Run("store can't be placed", func(t *testing.T) {
		f := setupDecide(t)
		f.rec.KotoRoot = filepath.Join(t.TempDir(), "elsewhere")
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
		_, attached, err := f.openDocument(t)
		if err == nil || len(attached) != 0 || !strings.Contains(err.Error(), "niwa watch discard keeps it for the same reason") ||
			!strings.Contains(err.Error(), f.inst) || strings.Contains(err.Error(), discardDocumentsCommand) {
			t.Errorf("attached %v, err %v; want a refusal that doesn't send the reader to discard", attached, err)
		}
	})
}
