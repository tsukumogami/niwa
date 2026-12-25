package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// Under umask 002 Claude Code makes job directories 0775, below a .claude it
// makes 0700. No other account gets through the closed .claude, so the group's
// write bit keeps nothing: niwa removes what is left, whoever is in the group.
func TestCleanupRemovesAGroupWritableJobDirectoryUnderAClosedOne(t *testing.T) {
	groupWritable := func(t *testing.T, f *cleanupFixture, dir string) {
		t.Helper()
		if err := os.Chmod(filepath.Dir(f.jobs), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "tmp", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{f.jobs, dir, filepath.Join(dir, "tmp"), filepath.Join(dir, "tmp", "scratch")} {
			if err := os.Chmod(d, 0o775); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("claude rm leaves it", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
		groupWritable(t, f, dir)
		leavingClaudeRm(f, tgtAlpha.sessionID, nil)
		if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if len(f.rms) != 1 {
			t.Errorf("claude rm ran %d times, want once", len(f.rms))
		}
		assertNothingAt(t, dir, "cleanup succeeded")
		assertNothingAt(t, f.inst, "cleanup succeeded")
	})
	t.Run("the entry is already gone", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dir := leftJobDir(t, f, tgtAlpha.sessionID)
		groupWritable(t, f, dir)
		if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		assertNothingAt(t, dir, "cleanup succeeded")
		assertNothingAt(t, f.inst, "cleanup succeeded")
	})
}
