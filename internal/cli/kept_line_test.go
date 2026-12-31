package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A pass's kept line for a stopped session that Claude Code lists without a job
// entry sends a person to the agent view, with what to make sure of first. For one
// whose job entry is there, with no state to read in it, it names niwa cleanup.
func TestKeptLine_AStoppedSession(t *testing.T) {
	kept := func(t *testing.T, entry bool) string {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		m, err := workspace.ReadSessionMapping(f.root, tgtAlpha.sessionID)
		if err != nil {
			t.Fatal(err)
		}
		m.Ephemeral = true
		if err := workspace.WriteSessionMapping(f.root, m); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(filepath.Dir(f.jobs), "sessions"), 0o700); err != nil {
			t.Fatal(err)
		}
		gone := filepath.Join(f.jobs, tgtAlpha.handle)
		if entry {
			gone = filepath.Join(gone, "state.json")
		}
		if err := os.RemoveAll(gone); err != nil {
			t.Fatal(err)
		}
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobs, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(f.inst); err != nil {
			t.Fatalf("the pass removed the instance: %v", err)
		}
		if len(res.Kept) == 0 {
			return ""
		}
		return res.Kept[0].Reason
	}
	t.Run("without a job entry", func(t *testing.T) {
		got := kept(t, false)
		for _, want := range []string{"Claude session " + tgtAlpha.handle + " still exists", "once its work is over and niwa owes it no wake", "Claude Code's agent view", "leave it when unsure"} {
			if !strings.Contains(got, want) {
				t.Errorf("the kept line doesn't say %q: %q", want, got)
			}
		}
		if strings.Contains(got, "niwa cleanup") {
			t.Errorf("the kept line names niwa cleanup: %q", got)
		}
	})
	t.Run("with one", func(t *testing.T) {
		got := kept(t, true)
		if want := "which niwa cleanup " + tgtAlpha.handle + " does"; !strings.Contains(got, want) || strings.Contains(got, "agent view") {
			t.Errorf("the kept line doesn't say %q, or sends a person to the agent view: %q", want, got)
		}
	})
}
