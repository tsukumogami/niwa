package removal

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// The temp file the instance marker is written through (workspace.StateTempPrefix
// names the same literal) is niwa's own, so one a kill left behind never counts
// as a file outside every repository. So is the settings file of a composed
// launch, with what a killed write of it left.
func TestNiwaGeneratedName_StateTempFile(t *testing.T) {
	if stateTempPrefix != "instance.json.tmp-" {
		t.Fatalf("stateTempPrefix = %q, want the prefix workspace.StateTempPrefix writes", stateTempPrefix)
	}
	for name, want := range map[string]bool{
		"instance.json":                                 true,
		"instance.json.tmp-abc":                         true,
		"instance.json.bak":                             false,
		workspace.LaunchSettingsFile:                    true,
		workspace.LaunchSettingsFile + ".123456789.tmp": true,
		workspace.LaunchSettingsFile + ".mine":          false,
		workspace.LaunchSettingsFile + ".mine.tmp":      false,
		workspace.LaunchSettingsFile + "..tmp":          false,
		"notes.txt":                                     false,
	} {
		if got := niwaGeneratedName(name); got != want {
			t.Errorf("niwaGeneratedName(%q) = %v, want %v", name, got, want)
		}
	}
}
