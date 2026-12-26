package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestSwapSnapshotAtomic_SaysWhatItRestored: the line is worded the same with
// a reporter as without one, and a collecting reporter keeps it.
func TestSwapSnapshotAtomic_SaysWhatItRestored(t *testing.T) {
	var out bytes.Buffer
	collecting := NewCollectingReporter()
	for _, reporter := range []*Reporter{NewReporter(&out), collecting} {
		dir := t.TempDir()
		target, staging := filepath.Join(dir, ".niwa"), filepath.Join(dir, ".niwa.next")
		for _, d := range []string{target + config.PrevSuffix, staging} {
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := SwapSnapshotAtomic(target, staging, reporter); err != nil {
			t.Fatal(err)
		}
		want := "niwa: " + config.RestoredSwapNotice(target)
		if reporter == collecting {
			if got := reporter.Collected().Warnings; len(got) != 1 || got[0] != want {
				t.Errorf("collected %q, want %q", got, want)
			}
		} else if out.String() != want+"\n" {
			t.Errorf("printed %q, want %q", out.String(), want)
		}
	}
}
