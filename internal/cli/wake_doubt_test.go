package cli

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// doubtfulSession is a session niwa sent a prompt, where a person typed
// before the claim window closed, so niwa can't tell which turn was whose. It
// returns the later turn's time.
func doubtfulSession(t *testing.T) (stopNoteSession, time.Time) {
	t.Helper()
	s := newStopNoteSession(t)
	sent := wakeTestNow.Add(-5 * time.Minute)
	later := sent.Add(50 * time.Second)
	s.turns(t, wakeTestNow.Add(-3*time.Hour), sent.Add(5*time.Second), later)
	if err := workspace.AppendSessionLedger(t.Context(), s.root, stopNoteSID, "test", workspace.LedgerKindRetask, sent); err != nil {
		t.Fatal(err)
	}
	return s, later
}

// A person who types just after niwa sent a prompt holds the next wake for the
// quiet period, run from the later of the two turns, and no longer.
func TestDoubtfulTurnHoldsForTheQuietPeriod(t *testing.T) {
	s, later := doubtfulSession(t)
	end := later.Add(wakeQuietPeriod)
	for name, tc := range map[string]struct {
		now    time.Time
		reason string
	}{
		"right after":        {later.Add(time.Second), wakeReasonQuietPeriod},
		"a second before":    {end.Add(-time.Second), wakeReasonQuietPeriod},
		"at the end":         {end, ""},
		"16 minutes later":   {later.Add(16 * time.Minute), ""},
		"a day and one more": {later.Add(25 * time.Hour), ""},
	} {
		t.Run(name, func(t *testing.T) {
			reason, until := s.wakeAt(t, tc.now)
			if reason != tc.reason {
				t.Fatalf("the wake is refused %q, want %q", reason, tc.reason)
			}
			if reason != "" && !until.Equal(end) {
				t.Errorf("held until %v, want %v", until, end)
			}
		})
	}
}
