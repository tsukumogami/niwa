package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestSwapSnapshotAtomic_KeepsWhatItRestored: a collecting reporter keeps the
// line that says a snapshot was put back.
func TestSwapSnapshotAtomic_KeepsWhatItRestored(t *testing.T) {
	dir := t.TempDir()
	target, staging := filepath.Join(dir, ".niwa"), filepath.Join(dir, ".niwa.next")
	for _, d := range []string{target + config.PrevSuffix, staging} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reporter := NewCollectingReporter()
	if err := SwapSnapshotAtomic(target, staging, reporter); err != nil {
		t.Fatal(err)
	}
	want := "niwa: " + config.RestoredSwapNotice(target)
	if got := reporter.Collected().Warnings; len(got) != 1 || got[0] != want {
		t.Errorf("collected %q, want %q", got, want)
	}
}
