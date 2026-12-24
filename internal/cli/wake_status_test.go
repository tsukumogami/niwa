package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/wake"
)

// statusOf writes rec, when it has a state, as answerTestSession's record,
// appends lines to the log, and returns niwa wake status's output.
func statusOf(t *testing.T, f *wakePassFixture, rec wake.Record, lines ...wake.Entry) string {
	t.Helper()
	if rec.State != "" {
		rec.SessionID, rec.Instance = answerTestSession, f.inst
		if err := wake.WriteRecord(f.home, wake.HeldInstanceLock(f.inst), rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range lines {
		e.SessionID, e.Workspace = answerTestSession, f.root
		if err := wake.AppendLog(f.home, e); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	if err := printWakeStatus(f.home, &out, os.Stderr); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// Each held reason's line says what releases it.
func TestWakeStatusSaysWhatReleasesAHold(t *testing.T) {
	since := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	quiet := since.Add(9 * time.Minute)
	cases := []struct {
		reason string
		quiet  *time.Time
		want   string
	}{
		{wakeReasonSwitchOff, nil, "; sent once niwa wake on is run"},
		{wakeReasonQuietPeriod, &quiet, "; quiet until 2026-12-18T10:09:00Z, 15 minutes after the last turn in it that is, or may be, a person's"},
		{wakeReasonStoppedOnPurpose, nil, "; stopped with niwa stop; a turn a person types in the session, niwa retask or niwa resume releases it"},
		{wakeReasonReleaseUnknown, nil, "; stopped with niwa stop, and niwa can't tell whether anybody has taken it up again since; a turn a person types in the session, niwa retask or niwa resume releases it"},
		{wakeReasonWakeLimit, nil, "; woken 10 times since a person last typed in it, and their next turn in the session releases it"},
		{wakeReasonUnitOver, nil, "; its unit is marked over, and the removal takes the unit"},
		{wakeReasonRunning, nil, "; still running; woken once its process ends"},
		{wakeReasonAttached, nil, "; a terminal is attached to it, and niwa never stops a session with one attached; its turn is sent once the terminal closes"},
		{wakeReasonAttachedOverdue, nil, "; a terminal has been attached to it past three passes with a met wait, and niwa never stops a session with one attached; its turn is sent once the terminal closes, or send it from that terminal. Ending or retasking the session would lose anything typed into an attached terminal and not sent" +
			"; no alert sent: the wake pass is off on this host"},
		{wakeReasonAttachUnknown, nil, "; niwa can't tell whether a terminal is attached to it (what was read isn't recorded), so it doesn't stop it; its turn is sent once Claude Code's status record says no terminal is attached, or once its process ends"},
		{wakeReasonAttachUnknownOverdue, nil, "; niwa can't tell whether a terminal is attached to it (what was read isn't recorded), and hasn't stopped it for three passes with a met wait; its turn is sent once Claude Code's status record says no terminal is attached, or once its process ends, and if a terminal is attached the turn can be sent from there. Ending or retasking the session would lose anything typed into an attached terminal and not sent" +
			"; no alert sent: the wake pass is off on this host"},
		{wakeReasonRunningOverdue, nil, "; still running past three passes with a met wait: look at the session and end what keeps it running, or let it go on; niwa retask sends the turn by hand, and stops the session and kills its background work; or niwa stop ends the session" +
			"; no alert sent: the wake pass is off on this host"},
		{wakeReasonKeptUp, nil, "; its turn is over and a background shell or Monitor keeps it up; woken once its process ends"},
		{wakeReasonKeptUpOverdue, nil, "; a background shell or Monitor has kept it up past three passes with a met wait: look at the session and end the background task if it is done, or let it go on; niwa retask sends the turn by hand, and stops the session and kills its background work; or niwa stop ends the session" +
			"; no alert sent: the wake pass is off on this host"},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			f := newWakePassFixture(t)
			got := statusOf(t, f, wake.Record{WaitID: passWait, State: wake.StateHeld, Reason: tc.reason, HeldSince: &since, QuietUntil: tc.quiet})
			want := answerTestSession + ": held (" + tc.reason + ") for wait w-1 since 2026-12-18T10:00:00Z" + tc.want + "\n"
			if !strings.Contains(got, want) {
				t.Fatalf("status = %q, want the line %q", got, want)
			}
		})
	}
}

// A spent record whose wake was lost says niwa retask delivers the lost turn.
func TestWakeStatusSaysALostWakeIsDeliveredByHand(t *testing.T) {
	f := newWakePassFixture(t)
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	got := statusOf(t, f, wake.Record{WaitID: passWait, State: wake.StateSpent, Reason: wakeReasonOutcomeLost, SettledAt: &at})
	want := answerTestSession + ": spent (outcome-lost) for wait w-1 since 2026-12-18T10:00:00Z; the wake was lost, and niwa retask delivers the lost turn; no alert sent: no alert route is set\n"
	if !strings.Contains(got, want) {
		t.Fatalf("status = %q, want the line %q", got, want)
	}
}

// A last log line that is refused or deferred is shown when it is newer than
// the session's record, or the session has none, and not when the record
// was written after it.
func TestWakeStatusShowsARefusalOrDeferral(t *testing.T) {
	at := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	t.Run("deferred with no record", func(t *testing.T) {
		f := newWakePassFixture(t)
		got := statusOf(t, f, wake.Record{}, wake.Entry{At: at, Event: wake.EventDeferred, WaitID: passWait, Reason: wakeReasonPassFull})
		if want := answerTestSession + ": deferred (pass-full) for wait w-1 at 2026-12-18T11:00:00Z\n"; !strings.Contains(got, want) {
			t.Fatalf("status = %q, want %q", got, want)
		}
	})
	t.Run("refused after the record", func(t *testing.T) {
		f := newWakePassFixture(t)
		settled := at.Add(-time.Hour)
		got := statusOf(t, f, wake.Record{WaitID: "w-0", State: wake.StateDelivered, SettledAt: &settled},
			wake.Entry{At: at, Event: wake.EventRefused, WaitID: passWait, Reason: retaskConcurrency})
		if want := answerTestSession + ": refused (" + retaskConcurrency + ") for wait w-1 at 2026-12-18T11:00:00Z\n"; !strings.Contains(got, want) {
			t.Fatalf("status = %q, want %q", got, want)
		}
	})
	t.Run("refused before the record", func(t *testing.T) {
		f := newWakePassFixture(t)
		settled := at.Add(time.Hour)
		got := statusOf(t, f, wake.Record{WaitID: passWait, State: wake.StateDelivered, SettledAt: &settled},
			wake.Entry{At: at, Event: wake.EventRefused, WaitID: passWait, Reason: retaskConcurrency})
		if strings.Contains(got, ": refused") {
			t.Fatalf("status = %q shows a refusal the record is newer than", got)
		}
	})
	t.Run("a later delivered line", func(t *testing.T) {
		f := newWakePassFixture(t)
		got := statusOf(t, f, wake.Record{},
			wake.Entry{At: at, Event: wake.EventDeferred, WaitID: passWait, Reason: wakeReasonPassFull},
			wake.Entry{At: at.Add(time.Minute), Event: wake.EventDelivered, WaitID: passWait})
		if strings.Contains(got, "deferred") {
			t.Fatalf("status = %q shows a deferral a later line ended", got)
		}
	})
}
