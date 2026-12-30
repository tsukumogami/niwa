package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The settings file a watched session is launched with can hold the model
// credential and lies outside the instance. It goes with the instance, and
// before it only when niwa knows that the session never started or is over.

// launchSettingsOf is the settings file of the instance at inst.
func launchSettingsOf(t *testing.T, inst string) string {
	t.Helper()
	home, err := reviewHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return hostdir.WatchSettingsPath(home, filepath.Dir(inst), filepath.Base(inst))
}

var errDestroyStuck = errors.New("device busy")

// failDestroy makes every destroy fail with its instance still there.
func failDestroy(t *testing.T) {
	t.Helper()
	prev := destroyInstanceFunc
	destroyInstanceFunc = func(string) error { return errDestroyStuck }
	t.Cleanup(func() { destroyInstanceFunc = prev })
}

func TestLaunchSettingsOfAnInstanceThatStays(t *testing.T) {
	// refusedStage stages a review or a document whose launch is refused after
	// the file was written, and returns its instance.
	refusedStage := func(t *testing.T, stage func() error) string {
		var inst string
		dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
			inst = req.InstanceDir
			if pathGone(launchSettingsOf(t, inst)) {
				t.Error("no settings file at the launch")
			}
			return errors.New("launch boom")
		}
		if err := stage(); err == nil {
			t.Fatal("the stage went on past a refused launch")
		}
		if inst == "" {
			t.Fatal("nothing was launched")
		}
		return inst
	}
	// unsavedStage stages a review whose launch works and whose record can't be
	// saved after it, and returns its instance.
	unsavedStage := func(t *testing.T) string {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		stubWatchTrust(t, home, false)
		prev := saveStagedRecordFunc
		saveStagedRecordFunc = func(root string, rec watch.StagedRecord) error {
			if len(fakes.launches) > 0 {
				return errors.New("disk full")
			}
			return prev(root, rec)
		}
		t.Cleanup(func() { saveStagedRecordFunc = prev })
		failDestroy(t)
		cmd, _, _ := newWatchCharCmd()
		if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true}); err == nil {
			t.Fatal("the stage went on past a record it couldn't save")
		}
		if len(fakes.launches) != 1 {
			t.Fatalf("%d launches, want one", len(fakes.launches))
		}
		return fakes.provisioned.path
	}
	// The cases whose file stays with the instance: niwa doesn't know that the
	// session is over.
	stays := []string{
		"a review's rollback after its launch", "an instance the removal rule keeps", "a pass's discard",
		"a pass that can't read a job's state", "niwa watch discard of a session that isn't listed",
		"a decision an earlier run recorded", "a pass over a review with no session id",
	}
	for name, run := range map[string]func(t *testing.T) string{
		"a review's rollback after its launch": unsavedStage,
		"a pass that can't read a job's state": func(t *testing.T) string {
			root, rec := staysReview(t)
			writeTestFile(t, filepath.Join(defaultJobsDir(), rec.SessionID[:8], "state.json"), `{"cwd":`)
			failDestroy(t)
			prunePass(t, root)
			return rec.InstancePath
		},
		"a pass over a review with no session id": func(t *testing.T) string {
			root, rec := staysReview(t)
			rec.SessionID = ""
			if err := watch.SaveStagedRecord(root, rec); err != nil {
				t.Fatal(err)
			}
			failDestroy(t)
			prunePass(t, root)
			if _, err := watch.LoadStagedRecord(root, rec.Handle); err != nil {
				t.Errorf("the pass discarded a review it can't tell about: %v", err)
			}
			return rec.InstancePath
		},
		"niwa watch discard of a session that isn't listed": func(t *testing.T) string {
			_, rec, jobDir := judgeFirstReview(t)
			mustRemoveAll(t, jobDir)
			writeTestFile(t, launchSettingsOf(t, rec.InstancePath), `{}`)
			failDestroy(t)
			if out, err := runDiscard(t, "github", true, ""); err == nil {
				t.Errorf("discard exited 0 after a failed destroy:\n%s", out)
			}
			return rec.InstancePath
		},
		"a decision an earlier run recorded": func(t *testing.T) string {
			f := setupDecide(t)
			writeTestFile(t, launchSettingsOf(t, f.inst), `{}`)
			writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000005 accepted")
			f.plantExport(t)
			if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
				t.Fatalf("err = %v, want already-decided", err)
			}
			f.prunePass(t, false)
			return f.inst
		},
		"a review's rollback": func(t *testing.T) string {
			root, home := setupWatchCharEnv(t)
			installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			failDestroy(t)
			client := newPullHeadServer(t)
			cmd, _, _ := newWatchCharCmd()
			return refusedStage(t, func() error {
				return stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{sandbox: true})
			})
		},
		"a document's rollback": func(t *testing.T) string {
			root, home := setupWatchCharEnv(t)
			installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
			setReviewCallerEnv(t)
			provisionWithDocPlugin(t)
			failDestroy(t)
			s, _ := newTestDocumentSource(t, root, true)
			return refusedStage(t, func() error {
				_, err := stageOneDocument(t, s)
				return err
			})
		},
		"an instance the removal rule keeps": func(t *testing.T) string {
			root, home := setupWatchCharEnv(t)
			installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
			rec := stagedReviewInstance(t, root, "the review agent's draft\n")
			writeTestFile(t, launchSettingsOf(t, rec.InstancePath), `{}`)
			var out bytes.Buffer
			if discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
				t.Errorf("the discard went ahead:\n%s", out.String())
			}
			return rec.InstancePath
		},
		"a pass's discard": func(t *testing.T) string {
			f := newDocDraftEnv(t)
			f.dropSession(t)
			writeTestFile(t, launchSettingsOf(t, f.rec.InstancePath), `{}`)
			failDestroy(t)
			f.docs.mustRun(t)
			return f.rec.InstancePath
		},
		"niwa watch discard": func(t *testing.T) string {
			_, rec, _ := judgeFirstReview(t)
			writeTestFile(t, launchSettingsOf(t, rec.InstancePath), `{}`)
			failDestroy(t)
			if out, err := runDiscard(t, "github", true, ""); err == nil {
				t.Errorf("discard exited 0 after a failed destroy:\n%s", out)
			}
			return rec.InstancePath
		},
		"a draft decided discard": func(t *testing.T) string {
			f := setupDecide(t)
			stubDestroyAll(t)
			failDestroy(t)
			writeTestFile(t, launchSettingsOf(t, f.inst), `{}`)
			if _, _, err := runDecide(t, false, decideTestHandle, "discard"); err != nil {
				t.Fatal(err)
			}
			f.prunePass(t, false)
			return f.inst
		},
		"a draft decided accept": func(t *testing.T) string {
			f := setupDecide(t)
			stubDestroyAll(t)
			writeTestFile(t, launchSettingsOf(t, f.inst), `{}`)
			if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
				t.Fatal(err)
			}
			f.prunePass(t, false)
			return f.inst
		},
	} {
		t.Run(name, func(t *testing.T) {
			inst := run(t)
			if pathGone(inst) {
				t.Fatalf("the instance %s is gone, so this shows nothing", inst)
			}
			if path, want := launchSettingsOf(t, inst), !slices.Contains(stays, name); pathGone(path) != want {
				t.Errorf("%s gone = %v, want %v", path, !want, want)
			}
		})
	}
}

// A file that can't be removed is told with its path and what to do, and stops
// nothing.
func TestLaunchSettingsThatStayAreTold(t *testing.T) {
	setupWatchCharEnv(t)
	inst := filepath.Join(canonicalTempDir(t), "ws+watch_Acme_Widgets_4207-1a2b3c4d")
	path := launchSettingsOf(t, inst)
	writeTestFile(t, filepath.Join(path, "in the way"), "")
	said := captureOSStderr(t, func() { removeLaunchSettings(inst) })
	for _, want := range []string{"warning", path, "by hand"} {
		if !strings.Contains(said, want) {
			t.Errorf("the warning lacks %q: %s", want, said)
		}
	}
	mustRemoveAll(t, path)
	if said := captureOSStderr(t, func() { removeLaunchSettings(inst) }); said != "" {
		t.Errorf("a file that isn't there was told: %s", said)
	}
}

func mustRemoveAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// The workspace's model credential is in the settings file alone, neither in the
// options nor in the process environment, and neither an unset name nor a value
// of the caller's own takes its place there.
func TestLaunchCredentialIsInTheFileAlone(t *testing.T) {
	const declared, callers = "made-up-declared-41", "made-up-callers-42"
	for name, own := range map[string]string{"caller has none": "", "caller has its own": callers} {
		t.Run(name, func(t *testing.T) {
			setupWatchCharEnv(t)
			t.Setenv("ANTHROPIC_API_KEY", own)
			if own == "" {
				os.Unsetenv("ANTHROPIC_API_KEY")
			}
			inst := t.TempDir()
			shape := launchplan.EnvShape{ReapKey: "abababab-abab-4bab-abab-abababababab", Unset: []string{"ANTHROPIC_API_KEY", "DROP_MARK"}, WithholdCredentials: true}
			req, err := watchReviewLaunch(inst, "slug", "p", "", true, testReadPlaces(inst), map[string]any{"ANTHROPIC_API_KEY": declared}, shape)
			if err != nil {
				t.Fatal(err)
			}
			env, _ := settingsEnvOf(t, req.Passthrough)
			if env["ANTHROPIC_API_KEY"] != declared || env[config.ReapKeyEnv] != shape.ReapKey {
				t.Errorf("the file's env lacks the credential or the reap key: names %v", slices.Sorted(maps.Keys(env)))
			}
			if strings.Contains(strings.Join(req.Passthrough, " "), declared) || strings.Contains(strings.Join(req.Env, " "), declared) {
				t.Error("the credential is on the command line or in the process environment")
			}
			if len(shape.Unset) != 2 || shape.Unset[0] != "ANTHROPIC_API_KEY" {
				t.Errorf("the caller's unset list was changed: %v", shape.Unset)
			}
		})
	}
}

// A pass removes the file of an instance that is gone and keeps the others.
func TestPassSweepsLaunchSettings(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	stays := filepath.Join(root, "test-ws+staging")
	if err := os.MkdirAll(stays, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := launchSettingsOf(t, filepath.Join(root, "test-ws+gone"))
	writeTestFile(t, gone, `{}`)
	writeTestFile(t, launchSettingsOf(t, stays), `{}`)
	// One that can't be removed is told with its whole path.
	stuck := launchSettingsOf(t, filepath.Join(root, "test-ws+watch_Acme_Widgets_4207-1a2b3c4d"))
	writeTestFile(t, filepath.Join(stuck, "in the way"), "")
	_, told, _ := runRefusedLaunchPass(t)
	if !strings.Contains(told, stuck) {
		t.Errorf("the pass doesn't name %s:\n%s", stuck, told)
	}
	if !pathGone(gone) {
		t.Error("the file of an instance that is gone stayed")
	}
	if pathGone(launchSettingsOf(t, stays)) {
		t.Error("the file of an instance that is there was removed")
	}
}

// A stage starts no session in an instance whose root holds a link the session
// would load through, in any letter case. The refusal names the link as it is
// spelled, also on a disk that ignores case.
func TestStageRefusesALinkAtTheRoot(t *testing.T) {
	setup := func(t *testing.T, l rootLink) (string, *watchCharFakes) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		stubWatchTrust(t, home, false)
		stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
		setReviewCallerEnv(t)
		provisionWithDocPlugin(t)
		prev := provisionInstanceFunc
		t.Cleanup(func() { provisionInstanceFunc = prev })
		provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
			res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
			if err == nil {
				if err = os.MkdirAll(filepath.Join(res.Path, ".claude"), 0o755); err == nil {
					l.put(t, res.Path)
				}
			}
			return res, err
		}
		return root, fakes
	}
	refused := func(t *testing.T, l rootLink, fakes *watchCharFakes, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), l.spelled+" at the instance's root is a link") || len(fakes.launches) != 0 {
			t.Errorf("err = %v with %d launches, want a refusal naming the link and none", err, len(fakes.launches))
		}
	}
	for _, l := range rootLinks(t) {
		t.Run("review, "+l.spelled, func(t *testing.T) {
			root, fakes := setup(t, l)
			cmd, _, _ := newWatchCharCmd()
			refused(t, l, fakes, stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true}))
		})
		t.Run("document, "+l.spelled, func(t *testing.T) {
			root, fakes := setup(t, l)
			s, _ := newTestDocumentSource(t, root, true)
			_, err := stageOneDocument(t, s)
			refused(t, l, fakes, err)
		})
	}
}

// The settings file is written before the record is saved, so the record holds
// its hash and an open or a wake can hold the file to it.
func TestStagedRecordHoldsTheSettingsHash(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	s, _ := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatal(err)
	}
	cmd, _, _ := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true}); err != nil {
		t.Fatal(err)
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil || len(handles) != 2 || len(fakes.launches) != 2 {
		t.Fatalf("%d records and %d launches (err %v), want two of each", len(handles), len(fakes.launches), err)
	}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			t.Fatal(err)
		}
		if rec.ReadPlaces.Settings != launchSettingsOf(t, rec.InstancePath) {
			t.Errorf("%s: the record names %q", h, rec.ReadPlaces.Settings)
		}
		if err := rec.ReadPlaces.CheckLaunchFile(); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
}

// A wake refuses a link at the instance's root in the place of anything the
// session loads there, both before the session is stopped and again in the gate
// after it. The settings digest refuses one it finds under the listed name, and
// the check of the root's links one in another letter case.
func TestWakeRefusesALinkAtTheRoot(t *testing.T) {
	f := newFollowupFixture(t, true, nil)
	rec := f.loadRecord(t)
	opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	gate := func() error {
		_, err := runReviewWakeGate(io.Discard, f.inst, rec, true, opts, snapshotReviewSettings(f.inst))
		return err
	}
	if err := reviewWakePrecheck(f.inst, rec); err != nil {
		t.Fatalf("the precheck refuses without a link: %v", err)
	}
	if err := gate(); err != nil {
		t.Fatalf("the gate refuses without a link: %v", err)
	}
	for _, l := range rootLinks(t) {
		want := watchDeferReviewSettings + ": " + l.spelled + " at the instance's root is a link"
		if l.listed {
			want = watchDeferSettingsDigest + `: the review instance changed since the review was staged ("` + l.name + `"`
		}
		takeBack := l.put(t, f.inst)
		for name, err := range map[string]error{"precheck": reviewWakePrecheck(f.inst, rec), "gate": gate()} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s, %s: err = %v, want a refusal saying %q", l.spelled, name, err, want)
			}
		}
		takeBack()
	}
	if err := gate(); err != nil {
		t.Errorf("the gate refuses with every link taken back: %v", err)
	}
}

// Create removes the settings file an earlier instance of the same name left,
// and one it can't remove is told with its path and doesn't stop it.
func TestCreateRemovesLeftOverLaunchSettings(t *testing.T) {
	for name, stuck := range map[string]bool{"removed": false, "can't be removed": true} {
		t.Run(name, func(t *testing.T) {
			isolateProvisioning(t)
			root := canonicalTempDir(t)
			writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"scratch\"\n")
			path := launchSettingsOf(t, filepath.Join(root, "scratch"))
			if stuck {
				writeTestFile(t, filepath.Join(path, "in the way"), "")
			} else {
				writeTestFile(t, path, `{}`)
			}
			chdir(t, root)
			var stderr bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(io.Discard)
			cmd.SetErr(&stderr)
			cmd.SetContext(context.Background())
			if err := runCreate(cmd, nil); err != nil {
				t.Fatalf("create: %v\n%s", err, stderr.String())
			}
			if pathGone(filepath.Join(root, "scratch")) {
				t.Fatal("no instance was created")
			}
			if told := strings.Contains(stderr.String(), path); told != stuck || pathGone(path) == stuck {
				t.Errorf("told = %v, file gone = %v:\n%s", told, pathGone(path), stderr.String())
			}
		})
	}
}
