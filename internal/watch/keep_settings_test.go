package watch

import (
	"os"
	"path/filepath"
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
	if err := ApplyReviewSettings(inst, true, testReadPlaces(inst)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(inst, ".claude", "settings.json")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := ReviewSettingsDigest(inst)
	if err != nil {
		t.Fatal(err)
	}

	putBack := KeepReviewSettings(inst, before)
	SetGuardBinPath("/new/niwa")
	if err := ReapplyReviewSettings(inst, true, testReadPlaces(inst), "/old/niwa"); err != nil {
		t.Fatal(err)
	}
	if changed, _ := ReviewSettingsDigest(inst); changed == before {
		t.Fatal("the re-apply changed nothing, so the test shows nothing")
	}
	if err := putBack(); err != nil {
		t.Fatalf("putting the settings back: %v", err)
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
	if err := KeepReviewSettings(inst, "")(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(inst, ".claude")); !os.IsNotExist(err) {
		t.Errorf(".claude appeared: %v", err)
	}
}
