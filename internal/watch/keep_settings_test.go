package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Settings put back after a re-apply have the bytes and the mode they had
// before it, so their digest is the one it was. They are still recorded as
// niwa's own, so the removal rule doesn't keep the instance for them.
func TestKeepReviewSettings_PutsBackWhatTheReapplyChanged(t *testing.T) {
	t.Cleanup(SetGuardBinPath("/old/niwa"))
	inst := t.TempDir()
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	places := testReadPlaces(inst)
	if err := ApplyReviewSettings(inst, true, places); err != nil {
		t.Fatal(err)
	}
	putLaunchText(t, places, testLaunchText(inst, `{"K":"made-up"}`, nil, places))
	launch, recorded := fileText(t, places.Settings), *places
	path := filepath.Join(inst, ".claude", "settings.json")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := ReviewSettingsDigest(inst)
	if err != nil {
		t.Fatal(err)
	}

	putBack := KeepReviewSettings(inst, before, places)
	SetGuardBinPath("/new/niwa")
	if err := ReapplyReviewSettings(inst, true, places, "/old/niwa"); err != nil {
		t.Fatal(err)
	}
	if err := places.RenewLaunchSettings(inst); err != nil {
		t.Fatal(err)
	}
	if changed, _ := ReviewSettingsDigest(inst); changed == before {
		t.Fatal("the re-apply changed nothing, so the test shows nothing")
	}
	if fileText(t, places.Settings) == launch {
		t.Fatal("the launch's file wasn't renewed, so the test shows nothing")
	}
	if err := putBack(); err != nil {
		t.Fatalf("putting the settings back: %v", err)
	}
	if got := fileText(t, places.Settings); got != launch {
		t.Errorf("the launch's file holds\n%s\nwant\n%s", got, launch)
	}
	if places.Guard != recorded.Guard || places.SettingsSum != recorded.SettingsSum {
		t.Errorf("the record names guard %q and hash %q, want the old ones", places.Guard, places.SettingsSum)
	}
	if err := places.CheckLaunchFile(); err != nil {
		t.Errorf("the launch's file after it was put back: %v", err)
	}

	if after, err := ReviewSettingsDigest(inst); err != nil || after != before {
		t.Errorf("digest after = %s (%v), want %s", after, err, before)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("mode after = %v (%v), want 0640", fi.Mode(), err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.ManagedFiles) != 1 || state.ManagedFiles[0].ContentHash != workspace.HashBytes(data) {
		t.Errorf("managed files = %+v, want the settings with their own hash", state.ManagedFiles)
	}
}

// With no settings file there is nothing to put back.
func TestKeepReviewSettings_NoFile(t *testing.T) {
	inst := t.TempDir()
	if err := KeepReviewSettings(inst, "", testReadPlaces(inst))(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(inst, ".claude")); !os.IsNotExist(err) {
		t.Errorf(".claude appeared: %v", err)
	}
}

// A launch file that can't be written back doesn't keep settings.json from
// going back, and when neither can be, both errors are reported.
func TestKeepReviewSettings_OneFailureLeavesTheOther(t *testing.T) {
	for name, bothFail := range map[string]bool{"the launch's file": false, "both files": true} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(SetGuardBinPath("/old/niwa"))
			inst := t.TempDir()
			if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
				t.Fatal(err)
			}
			places := testReadPlaces(inst)
			if err := ApplyReviewSettings(inst, true, places); err != nil {
				t.Fatal(err)
			}
			putLaunchText(t, places, testLaunchText(inst, `{}`, nil, places))
			path := filepath.Join(inst, ".claude", "settings.json")
			before := fileText(t, path)
			digest, err := ReviewSettingsDigest(inst)
			if err != nil {
				t.Fatal(err)
			}
			putBack := KeepReviewSettings(inst, digest, places)
			SetGuardBinPath("/new/niwa")
			if err := ReapplyReviewSettings(inst, true, places, "/old/niwa"); err != nil {
				t.Fatal(err)
			}
			if err := places.RenewLaunchSettings(inst); err != nil {
				t.Fatal(err)
			}

			// A folder that isn't there takes no file.
			places.Settings = filepath.Join(t.TempDir(), "gone", "launch.json")
			if bothFail {
				mustRemove(t, path)
			}
			err = putBack()
			if err == nil || !strings.Contains(err.Error(), filepath.Dir(places.Settings)) {
				t.Errorf("err = %v, want the launch file's failure", err)
			}
			if bothFail {
				if !strings.Contains(err.Error(), path) {
					t.Errorf("err = %v, want the failure over settings.json too", err)
				}
			} else if got := fileText(t, path); got != before {
				t.Errorf("settings.json holds\n%s\nwant\n%s", got, before)
			}
		})
	}
}
