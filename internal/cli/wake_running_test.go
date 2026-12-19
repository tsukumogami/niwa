package cli

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// The running hold: a live idle session with a met item is held running and
// never stopped, and marked running-overdue once the hold has stood for the
// same wait for wakeRunningOverdue.

// liveRunAt runs one PreStop for a live idle session against home at now and
// returns its refusal reason.
func liveRunAt(t *testing.T, home string, now time.Time) string {
	t.Helper()
	w, _ := wakeTestRun(t)
	w.home = home
	w.now = func() time.Time { return now }
	return hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(liveIdle)))
}

// The running hold carries the session's wake count, read before the hold.
func TestWakeRunningHoldCarriesTheCount(t *testing.T) {
	w, home := wakeTestRun(t)
	since := wakeTestNow.Add(-time.Hour)
	writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 4, WakesSince: &since})
	if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(liveIdle))); got != wakeReasonRunning {
		t.Fatalf("reason = %q", got)
	}
	rec := readTestRecord(t, home)
	if rec.Reason != wakeReasonRunning || rec.Wakes != 4 || rec.WakesSince == nil || !rec.WakesSince.Equal(since) {
		t.Fatalf("record = %+v, want the count of 4 carried", rec)
	}
	// A person's turn newer than the count's start starts it again, as for
	// every other hold.
	typed := wakeTestNow.Add(-30 * time.Minute)
	w2, _ := wakeTestRun(t)
	w2.home = home
	w2.person = personAt(typed)
	_ = w2.preStop(context.Background(), wakeTestSnapshot(liveIdle))
	if rec := readTestRecord(t, home); rec.Wakes != 0 || rec.WakesSince == nil || !rec.WakesSince.Equal(typed) {
		t.Fatalf("record = %+v, want the count started again at the person's turn", rec)
	}
}

// A wait that isn't met, has changed or can't be read gives no hold.
func TestWakeRunningHoldNeedsAMetWait(t *testing.T) {
	cases := map[string]struct {
		answer wake.Answer
		want   string
	}{
		"not met":      {wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "time", At: "2027-01-01T00:00:00Z"}}}, wakeReasonNotMet},
		"wait changed": {metTimeAnswer("w-other"), wakeReasonWaitChanged},
		"no wait":      {wake.Answer{Kind: wake.NoWait}, wakeReasonWaitChanged},
		"can't tell":   {wake.Answer{Kind: wake.CantTell, Reason: "waits-timeout"}, wakeReasonCantTell},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.asks = func(observe.Marker) wake.Answer { return tc.answer }
			if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(liveIdle))); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
			assertNoRecord(t, home)
		})
	}
}

// Overdue is time since held_since: not at five minutes, at seven, keeping
// the time the running hold began, and it stays overdue on a later pass.
func TestWakeRunningOverdue(t *testing.T) {
	_, home := wakeTestRun(t)
	start := wakeTestNow
	if got := liveRunAt(t, home, start); got != wakeReasonRunning {
		t.Fatalf("first pass = %q", got)
	}
	if got := liveRunAt(t, home, start.Add(5*time.Minute)); got != wakeReasonRunning {
		t.Fatalf("pass at five minutes = %q, want running", got)
	}
	if rec := readTestRecord(t, home); rec.Reason != wakeReasonRunning || !rec.HeldSince.Equal(start) {
		t.Fatalf("record at five minutes = %+v", rec)
	}
	if got := liveRunAt(t, home, start.Add(7*time.Minute)); got != wakeReasonRunningOverdue {
		t.Fatalf("pass at seven minutes = %q, want running-overdue", got)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonRunningOverdue || !rec.HeldSince.Equal(start) || rec.WaitID != wakeTestWait {
		t.Fatalf("overdue record = %+v, want held_since kept at %v", rec, start)
	}
	if got := liveRunAt(t, home, start.Add(9*time.Minute)); got != wakeReasonRunningOverdue {
		t.Fatalf("later pass = %q, want it to stay running-overdue", got)
	}
	if rec := readTestRecord(t, home); rec.Reason != wakeReasonRunningOverdue || !rec.HeldSince.Equal(start) {
		t.Fatalf("record after a later pass = %+v", rec)
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"held:running", "held:running-overdue"}) {
		t.Fatalf("log = %v", got)
	}
}

// Exactly six minutes is overdue; a moment under isn't.
func TestWakeRunningOverdueAtTheBound(t *testing.T) {
	_, home := wakeTestRun(t)
	_ = liveRunAt(t, home, wakeTestNow)
	if got := liveRunAt(t, home, wakeTestNow.Add(wakeRunningOverdue-time.Second)); got != wakeReasonRunning {
		t.Fatalf("just under = %q", got)
	}
	if got := liveRunAt(t, home, wakeTestNow.Add(wakeRunningOverdue)); got != wakeReasonRunningOverdue {
		t.Fatalf("at the bound = %q", got)
	}
}

// Two passes back to back can't mark a session overdue: time decides it.
func TestWakeRunningBackToBackPassesGiveNoMark(t *testing.T) {
	_, home := wakeTestRun(t)
	for i := 0; i < 5; i++ {
		if got := liveRunAt(t, home, wakeTestNow.Add(time.Duration(i)*time.Second)); got != wakeReasonRunning {
			t.Fatalf("pass %d = %q", i, got)
		}
	}
	if rec := readTestRecord(t, home); rec.Reason != wakeReasonRunning {
		t.Fatalf("record = %+v", rec)
	}
}

// A newer wait id starts a new running hold, with its own held_since, even
// after the old wait was overdue.
func TestWakeRunningNewerWaitStartsAgain(t *testing.T) {
	_, home := wakeTestRun(t)
	old := wakeTestNow.Add(-time.Hour)
	writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateHeld, Reason: wakeReasonRunningOverdue, HeldSince: &old})
	if got := liveRunAt(t, home, wakeTestNow); got != wakeReasonRunning {
		t.Fatalf("reason = %q, want running", got)
	}
	rec := readTestRecord(t, home)
	if rec.WaitID != wakeTestWait || rec.Reason != wakeReasonRunning || !rec.HeldSince.Equal(wakeTestNow) {
		t.Fatalf("record = %+v, want a new running hold for %s", rec, wakeTestWait)
	}
}

// Another hold for the same wait (the switch off, say) gives way to a new
// running hold with its own time; only a running hold turns overdue.
func TestWakeRunningAfterAnotherHoldStartsAgain(t *testing.T) {
	_, home := wakeTestRun(t)
	old := wakeTestNow.Add(-time.Hour)
	writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateHeld, Reason: wakeReasonSwitchOff, HeldSince: &old})
	if got := liveRunAt(t, home, wakeTestNow); got != wakeReasonRunning {
		t.Fatalf("reason = %q", got)
	}
	if rec := readTestRecord(t, home); !rec.HeldSince.Equal(wakeTestNow) {
		t.Fatalf("held_since = %v, want it restarted", rec.HeldSince)
	}
}

// A read that can't tell leaves the record as it stands: an overdue session
// isn't marked, and a marked one isn't put back to running.
func TestWakeRunningCantTellLeavesTheRecord(t *testing.T) {
	for _, reason := range []string{wakeReasonRunning, wakeReasonRunningOverdue} {
		t.Run(reason, func(t *testing.T) {
			w, home := wakeTestRun(t)
			old := wakeTestNow.Add(-time.Hour)
			writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateHeld, Reason: reason, HeldSince: &old})
			w.asks = func(observe.Marker) wake.Answer { return wake.Answer{Kind: wake.CantTell, Reason: "waits-timeout"} }
			if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(liveIdle))); got != wakeReasonCantTell {
				t.Fatalf("reason = %q", got)
			}
			if rec := readTestRecord(t, home); rec.Reason != reason || !rec.HeldSince.Equal(old) {
				t.Fatalf("record = %+v, want it left as it was", rec)
			}
		})
	}
}

// A running hold never replaces a woken record for the same wait.
func TestWakeRunningNeverReplacesAWokenRecord(t *testing.T) {
	for _, state := range []string{wake.StateDelivered, wake.StateSentUnconfirmed, wake.StateSpent} {
		_, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: state})
		if got := liveRunAt(t, home, wakeTestNow); got != wakeReasonAlreadyWoken {
			t.Fatalf("%s: reason = %q", state, got)
		}
		if got := readTestRecord(t, home).State; got != state {
			t.Fatalf("state = %q, want %q", got, state)
		}
	}
}

// Once the session's process ends, the next pass wakes it as any stopped
// session: the running hold gives way to the claim and the delivery.
func TestWakeRunningThenStoppedIsWoken(t *testing.T) {
	_, home := wakeTestRun(t)
	_ = liveRunAt(t, home, wakeTestNow)
	_ = liveRunAt(t, home, wakeTestNow.Add(7*time.Minute))
	w, _ := wakeTestRun(t)
	w.home = home
	w.now = func() time.Time { return wakeTestNow.Add(8 * time.Minute) }
	if ok, why := deliverOnce(t, w); !ok {
		t.Fatalf("the stopped session was refused %s", why)
	}
	if rec := readTestRecord(t, home); rec.State != wake.StateDelivered || rec.WaitID != wakeTestWait {
		t.Fatalf("record = %+v", rec)
	}
}

// Through the pass: a live idle worker gets no turn and is held running;
// once it stops, the next pass sends it its one turn.
func TestWakePassHoldsALiveIdleWorkerThenWakesItStopped(t *testing.T) {
	f := newWakePassFixture(t)
	f.turnOn(t)
	f.state = liveIdle
	out := f.run(t)
	if f.sent != 0 {
		t.Fatalf("%d turns sent to a live session", f.sent)
	}
	if !strings.Contains(out, "not woken for wait w-1: running") {
		t.Fatalf("pass output = %q", out)
	}
	if rec := f.record(t); rec.State != wake.StateHeld || rec.Reason != wakeReasonRunning || rec.WaitID != passWait {
		t.Fatalf("record = %+v", rec)
	}
	status := statusOf(t, f, wake.Record{})
	if !strings.Contains(status, "held (running) for wait w-1") || !strings.Contains(status, "still running; woken once its process ends") {
		t.Fatalf("status = %q", status)
	}
	if got := logEvents(t, f.home); !reflect.DeepEqual(got, []string{"held:running"}) {
		t.Fatalf("log = %v, want one held line and no refused line", got)
	}

	f.state = stoppedWithEntry
	f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent once the worker stopped, want 1", f.sent)
	}
	if got := f.record(t).State; got != wake.StateDelivered {
		t.Fatalf("state = %q", got)
	}
}
