package watch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

const provisionedTestSettings = "{\n  \"enabledPlugins\": {\n    \"tool@market\": true\n  }\n}\n"

// provisionedInstance is an instance with an empty state, as provisioning
// leaves one.
func provisionedInstance(t *testing.T) string {
	t.Helper()
	inst := t.TempDir()
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	return inst
}

func writeProvisionedSettings(t *testing.T, inst, content string) string {
	t.Helper()
	p := filepath.Join(inst, filepath.FromSlash(ProvisionedLocalSettingsRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// provisionedEntries returns the managed entries recorded for path.
func provisionedEntries(t *testing.T, inst, path string) []workspace.ManagedFile {
	t.Helper()
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	var out []workspace.ManagedFile
	for _, mf := range state.ManagedFiles {
		if mf.Path == path {
			out = append(out, mf)
		}
	}
	return out
}

// TestRecordProvisionedSettings_RecordsTheBytesItHoldsNow: the pre-warmed
// file is recorded once, with the hash of its bytes, and a second call
// leaves the one entry as it is.
func TestRecordProvisionedSettings_RecordsTheBytesItHoldsNow(t *testing.T) {
	inst := provisionedInstance(t)
	p := writeProvisionedSettings(t, inst, provisionedTestSettings)

	for i := 0; i < 2; i++ {
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		got := provisionedEntries(t, inst, p)
		if len(got) != 1 || got[0].ContentHash != workspace.HashBytes([]byte(provisionedTestSettings)) {
			t.Fatalf("call %d: managed entries %+v; want one with the file's hash", i+1, got)
		}
	}
}

// TestRecordProvisionedSettings_TakesTheNewInstancesBytes: at provisioning
// the file is niwa's, so an entry an earlier state held for the path is
// moved to the bytes the file holds now rather than compared with them.
func TestRecordProvisionedSettings_TakesTheNewInstancesBytes(t *testing.T) {
	inst := provisionedInstance(t)
	p := writeProvisionedSettings(t, inst, provisionedTestSettings)
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.ManagedFiles = append(state.ManagedFiles, workspace.ManagedFile{Path: p, ContentHash: workspace.HashBytes([]byte("{}\n"))})
	if err := workspace.SaveState(inst, state); err != nil {
		t.Fatal(err)
	}

	if err := RecordProvisionedSettings(inst); err != nil {
		t.Fatalf("RecordProvisionedSettings: %v", err)
	}
	got := provisionedEntries(t, inst, p)
	if len(got) != 1 || got[0].ContentHash != workspace.HashBytes([]byte(provisionedTestSettings)) {
		t.Fatalf("managed entries %+v; want one with the file's current hash", got)
	}
}

// TestRecordProvisionedSettings_RecordsNothingItCantVouchFor: no file, a
// link, a directory, a file over the cap and an instance with no state are
// each left unrecorded, with no error, so the removal rule keeps judging
// them as it did.
func TestRecordProvisionedSettings_RecordsNothingItCantVouchFor(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		inst := provisionedInstance(t)
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		state, err := workspace.LoadState(inst)
		if err != nil {
			t.Fatal(err)
		}
		if len(state.ManagedFiles) != 0 {
			t.Errorf("managed entries %+v; want none", state.ManagedFiles)
		}
	})
	t.Run("link", func(t *testing.T) {
		inst := provisionedInstance(t)
		target := filepath.Join(t.TempDir(), "settings.local.json")
		if err := os.WriteFile(target, []byte(provisionedTestSettings), 0o644); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(inst, filepath.FromSlash(ProvisionedLocalSettingsRel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		if got := provisionedEntries(t, inst, p); len(got) != 0 {
			t.Errorf("a link was recorded: %+v", got)
		}
	})
	t.Run("directory", func(t *testing.T) {
		inst := provisionedInstance(t)
		p := filepath.Join(inst, filepath.FromSlash(ProvisionedLocalSettingsRel))
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		if got := provisionedEntries(t, inst, p); len(got) != 0 {
			t.Errorf("a directory was recorded: %+v", got)
		}
	})
	t.Run("over the cap", func(t *testing.T) {
		inst := provisionedInstance(t)
		big := make([]byte, maxProvisionedSettingsBytes+1)
		for i := range big {
			big[i] = ' '
		}
		p := writeProvisionedSettings(t, inst, string(big))
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		if got := provisionedEntries(t, inst, p); len(got) != 0 {
			t.Errorf("a file over the cap was recorded: %+v", got)
		}
	})
	t.Run("no state", func(t *testing.T) {
		inst := t.TempDir()
		writeProvisionedSettings(t, inst, provisionedTestSettings)
		if err := RecordProvisionedSettings(inst); err != nil {
			t.Fatalf("RecordProvisionedSettings: %v", err)
		}
		if _, err := os.Stat(filepath.Join(inst, ".niwa")); !os.IsNotExist(err) {
			t.Errorf("an instance with no state got a state written (stat err %v)", err)
		}
	})
}
