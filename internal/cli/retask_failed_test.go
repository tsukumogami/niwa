package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// These tests cover a worker whose job Claude Code records as failed: what
// every session on a host is left as when all of them are killed at once.

// failedWorker makes the fixture's worker one Claude Code lists with no
// process and a job state that reads failed.
func failedWorker(_ *retaskFixture, s *retaskSetup) {
	s.Session.Alive, s.Session.Status = false, ""
	s.Session.State = "failed"
}

// claudeSessionsDir makes the directory Claude Code keeps its per-process
// session records in, beside the jobs directory, and returns it.
func claudeSessionsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRetaskWakesAFailedJob(t *testing.T) {
	rf := newRetaskFixture(t, failedWorker)
	claudeSessionsDir(t)
	if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask of a stopped worker whose job state reads failed: %v", err)
	}
	calls := rf.stubCalls(t)
	if stops, rms, wakes := actionCount(calls); stops != 0 || rms != 0 || wakes != 1 {
		t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want one wake alone:\n%s", stops, rms, wakes, claudestub.Quote(calls))
	}
	if got := rf.transcriptPrompts(t, resumeTestSessionID); !slices.Contains(got, retaskTestPrompt) {
		t.Errorf("the worker's transcript holds %q, not the prompt %q", got, retaskTestPrompt)
	}
	if got, _ := rf.stub.JobEntries(); !slices.Equal(got, []string{retaskTestShort}) {
		t.Errorf("job entries %q, want the worker's alone", got)
	}
}
