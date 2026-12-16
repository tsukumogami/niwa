package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// When the pre-warmed settings file can't be recorded, the command that
// provisioned the instance warns, naming itself and the file, and says the
// removal rule will keep the instance on that file. Here the instance's
// state can't be parsed, so the record can't be written.
func TestRecordProvisionedSettings_WarnsWhenRecordingFails(t *testing.T) {
	inst := t.TempDir()
	writePrewarmLocalSettings(t, inst)
	stateDir := filepath.Join(inst, workspace.StateDir)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, workspace.StateFile), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	recordProvisionedSettings(&stderr, "dispatch", inst)

	got := stderr.String()
	for _, want := range []string{
		"niwa dispatch: warning: recording " + workspace.ProvisionedLocalSettingsRel + ": ",
		"; the removal rule will keep this instance on that file\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warning %q lacks %q", got, want)
		}
	}
	if strings.Count(got, "\n") != 1 {
		t.Errorf("warning %q is not one line", got)
	}
}

// A file that records cleanly prints nothing.
func TestRecordProvisionedSettings_SilentWhenRecorded(t *testing.T) {
	inst := t.TempDir()
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	writePrewarmLocalSettings(t, inst)

	var stderr bytes.Buffer
	recordProvisionedSettings(&stderr, "dispatch", inst)

	if stderr.Len() != 0 {
		t.Errorf("a recorded file printed %q", stderr.String())
	}
}
