package cli

import (
	"os"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A doubtful turn holds the wake and no more: it doesn't start the wake count
// again, during the hold or after it.
func TestDoubtfulTurnLeavesTheWakeCount(t *testing.T) {
	s, later := doubtfulSession(t)
	since := wakeTestNow.Add(-24 * time.Hour)
	for name, tc := range map[string]struct {
		now  time.Time
		held bool
	}{
		"during the hold": {later.Add(time.Minute), true},
		"after it":        {later.Add(wakeQuietPeriod), false},
	} {
		t.Run(name, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.now = func() time.Time { return tc.now }
			w.person = wakePersonTurnOf
			writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
			err := w.preStop(t.Context(), s.snapshot())
			if tc.held != (err != nil) {
				t.Fatalf("preStop = %v, want held %v", err, tc.held)
			}
			if w.count.wakes != 3 {
				t.Errorf("the run counts %d wakes, want 3", w.count.wakes)
			}
			rec := readTestRecord(t, home)
			if rec.Wakes != 3 || rec.WakesSince == nil || !rec.WakesSince.Equal(since) {
				t.Errorf("record = %+v, want 3 wakes since %v", rec, since)
			}
		})
	}
}

// A doubtful turn that arrives between PreStop and PreDeliver holds the wake
// at the second read of the limits.
func TestDoubtfulTurnHoldsAtPreDeliver(t *testing.T) {
	s, later := doubtfulSession(t)
	w, home := wakeTestRun(t)
	w.now = func() time.Time { return later.Add(time.Minute) }
	if err := w.preStop(t.Context(), s.snapshot()); err != nil {
		t.Fatal(err)
	}
	w.person = wakePersonTurnOf
	if got := hookReason(t, w.preDeliver(t.Context(), s.snapshot())); got != wakeReasonQuietPeriod {
		t.Fatalf("reason = %q, want quiet-period", got)
	}
	end := later.Add(wakeQuietPeriod)
	if rec := readTestRecord(t, home); w.claimed || rec.State != wake.StateHeld || rec.QuietUntil == nil || !rec.QuietUntil.Equal(end) {
		t.Errorf("claimed %v, record %+v; want held until %v", w.claimed, rec, end)
	}
}

// An entry niwa can't count that may be newer than the doubtful turn still
// holds from its own time.
func TestDoubtfulTurnAndANewerUncountedEntry(t *testing.T) {
	for kind := range hiddenTurns(wakeTestNow, wakeTestNow) {
		t.Run(kind, func(t *testing.T) {
			s, later := doubtfulSession(t)
			at := later.Add(5 * time.Minute)
			h := hiddenTurns(at, wakeTestNow)[kind]
			body, err := os.ReadFile(s.transcript)
			if err != nil {
				t.Fatal(err)
			}
			hs := hiddenSession{s.root, stopNoteSID, s.transcript}
			hs.write(t, string(body)+h.lines, at)
			hs.sent(t, h.sent)
			end := at.Add(wakeQuietPeriod)
			if reason, until := s.wakeAt(t, end.Add(-time.Second)); reason != wakeReasonQuietPeriod || !until.Equal(end) {
				t.Errorf("reason %q until %v, want quiet-period until %v", reason, until, end)
			}
			if reason, _ := s.wakeAt(t, end); reason != "" {
				t.Errorf("at the end of the period the wake is refused %q", reason)
			}
		})
	}
}

// A session only niwa has sent prompts to is woken at once.
func TestOnlyNiwasPromptHoldsNoWake(t *testing.T) {
	s := newStopNoteSession(t)
	sent := wakeTestNow.Add(-5 * time.Minute)
	s.turns(t, wakeTestNow.Add(-3*time.Hour), sent.Add(5*time.Second))
	if err := workspace.AppendSessionLedger(t.Context(), s.root, stopNoteSID, "test", workspace.LedgerKindRetask, sent); err != nil {
		t.Fatal(err)
	}
	if reason, _ := s.wakeAt(t, sent.Add(6*time.Second)); reason != "" {
		t.Errorf("the wake is refused %q, want it to go on", reason)
	}
}

// niwa sessions says of a doubtful turn what it said before the wake read its
// time: unknown, an ambiguous claim, and no time.
func TestDoubtfulTurnReadsTheSameInTheListing(t *testing.T) {
	s, later := doubtfulSession(t)
	person := wakePersonTurnOf(s.snapshot(), wakeTestNow)
	if !person.DoubtAt.Equal(later) {
		t.Fatalf("activity = %+v, want the doubt at %v", person, later)
	}
	want := clidoc.Activity{State: clidoc.ActivityUnknown, Reason: activity.ReasonAmbiguousClaim}
	if got := sessionlist.ActivityDoc(person, activity.Activity{State: activity.StateNone}); got != want {
		t.Errorf("the listing has %+v, want %+v", got, want)
	}
}

// With no time to run the period from, a doubt is refused as it was.
func TestUnknownActivityWithoutADoubtIsRefused(t *testing.T) {
	w, _ := wakeTestRun(t)
	for _, reason := range []string{activity.ReasonAmbiguousClaim, activity.ReasonBeyondRead} {
		h, err := w.turnLimits(activity.Activity{State: activity.StateUnknown, Reason: reason}, wakeTestNow)
		if h != nil || err == nil || hookReason(t, err) != wakeReasonCantTell {
			t.Errorf("%s: held %+v, %v; want refused cant-tell", reason, h, err)
		}
	}
}
