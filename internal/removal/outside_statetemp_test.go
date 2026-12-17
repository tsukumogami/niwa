package removal

import "testing"

// The temp file the instance marker is written through (workspace.StateTempPrefix
// names the same literal) is niwa's own, so one a kill left behind never counts
// as a file outside every repository.
func TestNiwaGeneratedName_StateTempFile(t *testing.T) {
	if stateTempPrefix != "instance.json.tmp-" {
		t.Fatalf("stateTempPrefix = %q, want the prefix workspace.StateTempPrefix writes", stateTempPrefix)
	}
	for name, want := range map[string]bool{
		"instance.json":         true,
		"instance.json.tmp-abc": true,
		"instance.json.bak":     false,
		"notes.txt":             false,
	} {
		if got := niwaGeneratedName(name); got != want {
			t.Errorf("niwaGeneratedName(%q) = %v, want %v", name, got, want)
		}
	}
}
