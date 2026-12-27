package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// leftoverWorker makes the fixture's worker one whose turn is over and whose
// process is gone.
func leftoverWorker(_ *retaskFixture, s *retaskSetup) {
	s.Session.Alive, s.Session.Status = false, ""
	s.Session.State, s.Session.Tempo = "done", "idle"
}

// leftoverHelpers is the inFlight such a worker's job state goes on holding
// (niwa#1993).
func leftoverHelpers() map[string]any {
	return map[string]any{"tasks": 9, "queued": 0, "kinds": []string{"in_process_teammate"}}
}

// TestRetaskWakesAWorkerWithLeftoverHelpers: helpers run inside the session's
// process, so once it is gone a count of them is no sign of a turn.
func TestRetaskWakesAWorkerWithLeftoverHelpers(t *testing.T) {
	rf := newRetaskFixture(t, leftoverWorker)
	claudeSessionsDir(t)
	rf.setJobFields(t, map[string]any{"inFlight": leftoverHelpers()})
	if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask of a finished worker with no process: %v", err)
	}
	calls := rf.stubCalls(t)
	if stops, rms, wakes := actionCount(calls); stops != 0 || rms != 0 || wakes != 1 {
		t.Errorf("%d stops, %d removals and %d wakes, want one wake alone:\n%s", stops, rms, wakes, claudestub.Quote(calls))
	}
	if got := rf.transcriptPrompts(t, resumeTestSessionID); len(got) != 1 || got[0] != retaskTestPrompt {
		t.Errorf("the worker was sent %q, want the prompt once", got)
	}
}
