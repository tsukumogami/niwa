package cli

import (
	"context"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// openElsewherePID is the process of the other program's row. Nothing reads
// the process itself: the row says it is running.
const openElsewherePID = 424242

// openElsewhere adds to Claude Code's listing the row another program's own
// process has for a session it opened: the job's session id, a live process
// and no short id. It is placed before the listed rows when first is true and
// after them otherwise. The returned func takes the row away again, as closing
// the session in the other program does.
func openElsewhere(t *testing.T, sessionID, cwd string, first bool) (closeIt func()) {
	t.Helper()
	prev := removalpass.ListClaudeSessionsFunc
	open := true
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prev(ctx)
		if err != nil || !open {
			return rows, err
		}
		other := removalpass.ClaudeSessionRow{SessionID: sessionID, Cwd: cwd, PID: openElsewherePID, Status: "idle"}
		if first {
			return append([]removalpass.ClaudeSessionRow{other}, rows...), nil
		}
		return append(append([]removalpass.ClaudeSessionRow{}, rows...), other), nil
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	return func() { open = false }
}

// bothRowOrders runs f with the other program's row after the job's row and
// before it: Claude Code promises no order.
func bothRowOrders(t *testing.T, f func(t *testing.T, otherFirst bool)) {
	t.Helper()
	t.Run("job's row first", func(t *testing.T) { f(t, false) })
	t.Run("job's row second", func(t *testing.T) { f(t, true) })
}

// newStoppedRetask is the retask fixture's worker stopped in place with a
// finished turn, ready to be woken.
func newStoppedRetask(t *testing.T) *retaskFixture {
	t.Helper()
	rf := newRetaskFixture(t, stoppedWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
	return rf
}

// A stopped session another program has open is refused: Claude Code answers a
// wake of one by starting a copy, which the stand-in does here too. Once the
// other program closes it, the same command wakes the same session.
func TestRetaskRefusesASessionOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		rf := newStoppedRetask(t)
		closeIt := openElsewhere(t, resumeTestSessionID, rf.instancePath(), otherFirst)
		setKnob(t, rf, "ALWAYS_COPY", "1")

		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, "open-elsewhere")
		rf.assertNoAction(t)
		if got, _ := rf.stub.JobEntries(); len(got) != 1 {
			t.Errorf("job entries %q, want the worker's only", got)
		}

		closeIt()
		if err := rf.stub.ClearKnob("ALWAYS_COPY"); err != nil {
			t.Fatal(err)
		}
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask of the session nobody has open: %v\nstderr:\n%s", err, stderr)
		}
		if got := wakeCalls(rf.stubCalls(t)); len(got) != 1 {
			t.Errorf("wake calls = %q, want one", got)
		}
	})
}
