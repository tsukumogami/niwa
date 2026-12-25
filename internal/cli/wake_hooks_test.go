package cli

import (
	"context"
	"errors"
	"os"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	wakeTestSession  = "1f0e2d3c-4b5a-4968-8776-5a4b3c2d1e0f"
	wakeTestInstance = "/w/inst-1"
	wakeTestWait     = "w-3f9a1c2b7d4e"
)

// wakeTestRun is a wakeRun whose switch is on and whose waits read answers
// with one met time item of wakeTestWait, unless the test changes either. No
// limit applies: no person has typed in the session, its unit isn't marked
// over and nobody stopped it with niwa stop.
func wakeTestRun(t *testing.T) (*wakeRun, string) {
	t.Helper()
	home := t.TempDir()
	w := newWakeRun(home, wakeTarget{Root: "/w", SessionID: wakeTestSession, DispatchID: "d-1", WaitID: wakeTestWait}, nil)
	w.now = func() time.Time { return time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC) }
	w.readSw = func(string) (wake.Switch, error) {
		return wake.Switch{OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
	}
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(wakeTestWait) }
	noLimits(w)
	return w, home
}

// noLimits answers w's limit reads with none applying.
func noLimits(w *wakeRun) {
	w.person = func(workerSnapshot, time.Time) activity.Activity { return activity.Activity{State: activity.StateNone} }
	w.unitOver = func(workerSnapshot, time.Time) bool { return false }
	w.standing = func(workerSnapshot, time.Time) standingStop { return standingStop{} }
}

func metTimeAnswer(id string) wake.Answer {
	return wake.Answer{Kind: wake.InEffect, WaitID: id, Items: []wake.Item{{Kind: "time", At: "2026-12-18T10:05:00Z", Met: true}}}
}

func wakeTestSnapshot(state workerState) workerSnapshot {
	return workerSnapshot{View: workerView{SessionID: wakeTestSession, InstancePath: wakeTestInstance}, State: state}
}

func hookReason(t *testing.T, err error) string {
	t.Helper()
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) {
		t.Fatalf("hook error = %v, want a *retaskHookRefusal", err)
	}
	return hr.Reason
}

func assertNoRecord(t *testing.T, home string) {
	t.Helper()
	if _, err := wake.ReadRecord(home, wakeTestSession); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a wake record exists: %v", err)
	}
}

func TestWakePreStopRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("switch off holds", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonSwitchOff {
			t.Fatalf("reason = %q", got)
		}
		rec, err := wake.ReadRecord(home, wakeTestSession)
		if err != nil {
			t.Fatal(err)
		}
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonSwitchOff || rec.WaitID != wakeTestWait ||
			!reflect.DeepEqual(rec.Met, []string{"time"}) || rec.HeldSince == nil {
			t.Fatalf("held record = %+v", rec)
		}
		if w.logged != wake.EventHeld {
			t.Fatalf("logged = %q", w.logged)
		}
	})

	t.Run("switch off with the wait no longer met writes nothing", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		w.asks = func(observe.Marker) wake.Answer {
			return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "time", At: "2027-01-01T00:00:00Z"}}}
		}
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonNotMet {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("switch off with the session live and idle holds it running", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveIdle))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.State != wake.StateHeld || rec.Reason != wakeReasonRunning {
			t.Fatalf("record = %+v, want held running", rec)
		}
	})

	t.Run("live idle is held running", func(t *testing.T) {
		w, home := wakeTestRun(t)
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(liveIdle))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		rec := readTestRecord(t, home)
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonRunning || rec.WaitID != wakeTestWait ||
			!reflect.DeepEqual(rec.Met, []string{"time"}) || rec.HeldSince == nil || !rec.HeldSince.Equal(wakeTestNow) {
			t.Fatalf("record = %+v", rec)
		}
		if w.claimed {
			t.Fatal("the running hold claimed the wait")
		}
	})

	// A live waiting session reads its wait: wake_dialog_test.go covers it.
	for _, state := range []workerState{liveBusy} {
		t.Run(state.String()+" is refused running and holds nothing", func(t *testing.T) {
			w, home := wakeTestRun(t)
			asked := false
			w.asks = func(observe.Marker) wake.Answer { asked = true; return metTimeAnswer(wakeTestWait) }
			if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(state))); got != wakeReasonRunning {
				t.Fatalf("reason = %q", got)
			}
			assertNoRecord(t, home)
			if asked {
				t.Error("the wait was read for a session that isn't stopped or idle")
			}
		})
	}

	t.Run("already woken", func(t *testing.T) {
		w, home := wakeTestRun(t)
		rec := wake.Record{SessionID: wakeTestSession, WaitID: wakeTestWait, Instance: wakeTestInstance, State: wake.StateDelivered}
		if err := wake.WriteRecord(home, wake.HeldInstanceLock(wakeTestInstance), rec); err != nil {
			t.Fatal(err)
		}
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
			t.Fatalf("reason = %q", got)
		}
	})

	t.Run("not met", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.asks = func(observe.Marker) wake.Answer {
			return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "time", At: "2027-01-01T00:00:00Z"}}}
		}
		if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonNotMet {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})

	t.Run("passes a stopped session with a met wait", func(t *testing.T) {
		w, home := wakeTestRun(t)
		if err := w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry)); err != nil {
			t.Fatal(err)
		}
		assertNoRecord(t, home)
	})
}

func TestWakePreDeliverRefusesAChangedWait(t *testing.T) {
	w, home := wakeTestRun(t)
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-other") }
	if got := hookReason(t, w.preDeliver(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonWaitChanged {
		t.Fatalf("reason = %q", got)
	}
	assertNoRecord(t, home)
}

func TestWakeClaimThenDelivered(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateClaimed || rec.WaitID != wakeTestWait {
		t.Fatalf("record after the claim = %+v", rec)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskDelivered}); err != nil {
		t.Fatal(err)
	}
	rec, err = wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateDelivered || rec.SettledAt == nil {
		t.Fatalf("record after delivery = %+v", rec)
	}
	log, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Event != wake.EventDelivered || log[0].WaitID != wakeTestWait {
		t.Fatalf("log = %+v", log)
	}
	// A second run for the same wait refuses before it stops anything.
	w2, _ := wakeTestRun(t)
	w2.home = home
	if got := hookReason(t, w2.preStop(ctx, snap)); got != wakeReasonAlreadyWoken {
		t.Fatalf("second run's reason = %q", got)
	}
}

func TestWakeRefusedAfterClaimRestoresTheRecord(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
		t.Fatal(err)
	}
	assertNoRecord(t, home)
	log, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Event != wake.EventRefused || log[0].Reason != retaskBusy {
		t.Fatalf("log = %+v", log)
	}
}

func TestWakeUnconfirmedIsNeverSentAgain(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskUnconfirmed, State: retaskWakeUnconfirmed}); err != nil {
		t.Fatal(err)
	}
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateSentUnconfirmed || !wake.Woken(rec.State) {
		t.Fatalf("record = %+v", rec)
	}
}

func writeTestRecord(t *testing.T, home string, rec wake.Record) {
	t.Helper()
	rec.SessionID, rec.Instance = wakeTestSession, wakeTestInstance
	if err := wake.WriteRecord(home, wake.HeldInstanceLock(wakeTestInstance), rec); err != nil {
		t.Fatal(err)
	}
}

func readTestRecord(t *testing.T, home string) wake.Record {
	t.Helper()
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func logEvents(t *testing.T, home string) []string {
	t.Helper()
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Event+":"+e.Reason)
	}
	return out
}

// A held wake is recorded once per wait and reason: a second pass keeps the
// time it was first held and logs nothing new.
func TestWakeHoldIsRecordedAndLoggedOnce(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	snap := wakeTestSnapshot(stoppedWithEntry)
	_ = w.preStop(ctx, snap)
	first := readTestRecord(t, home)

	w2, _ := wakeTestRun(t)
	w2.home, w2.readSw = home, w.readSw
	w2.now = func() time.Time { return time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC) }
	if got := hookReason(t, w2.preStop(ctx, snap)); got != wakeReasonSwitchOff {
		t.Fatalf("second pass's reason = %q", got)
	}
	second := readTestRecord(t, home)
	if !second.HeldSince.Equal(*first.HeldSince) {
		t.Fatalf("held_since moved from %v to %v", first.HeldSince, second.HeldSince)
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"held:switch-off"}) {
		t.Fatalf("log = %v", got)
	}
}

// A held write never replaces a claim, a delivery or an unconfirmed send for
// the same wait.
func TestWakeHoldNeverReplacesAWokenRecord(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{wake.StateDelivered, wake.StateSentUnconfirmed, wake.StateSpent} {
		t.Run("preStop "+state, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
			writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: state})
			if got := hookReason(t, w.preStop(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
				t.Fatalf("reason = %q", got)
			}
			if got := readTestRecord(t, home).State; got != state {
				t.Fatalf("state = %q, want %q", got, state)
			}
		})
	}
	for _, state := range []string{wake.StateClaimed, wake.StateDelivered, wake.StateSentUnconfirmed} {
		t.Run("preDeliver "+state, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
			writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: state})
			if got := hookReason(t, w.preDeliver(ctx, wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
				t.Fatalf("reason = %q", got)
			}
			if got := readTestRecord(t, home).State; got != state {
				t.Fatalf("state = %q, want %q", got, state)
			}
		})
	}
	t.Run("hold itself", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateClaimed})
		rec := readTestRecord(t, home)
		if got := hookReason(t, w.hold(wakeTestSnapshot(stoppedWithEntry), &rec, []string{"time"}, switchOffHold)); got != wakeReasonAlreadyWoken {
			t.Fatalf("reason = %q", got)
		}
		if got := readTestRecord(t, home).State; got != wake.StateClaimed {
			t.Fatalf("state = %q", got)
		}
	})
}

// With the switch off, a hold leaves a claim for another wait as it is:
// overwriting it would drop the claim before a pass could mark it spent.
// (preStop spends any claim before it would hold; preDeliver and hold itself
// are the paths that reach it.)
func TestWakeHoldLeavesAnotherWaitsClaim(t *testing.T) {
	ctx := context.Background()
	other := wake.Record{WaitID: "other-wait", State: wake.StateClaimed}
	for _, path := range []string{"preDeliver", "hold"} {
		t.Run(path, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
			writeTestRecord(t, home, other)
			snap := wakeTestSnapshot(stoppedWithEntry)
			var err error
			if path == "hold" {
				rec := other
				err = w.hold(snap, &rec, []string{"time"}, switchOffHold)
			} else {
				err = w.preDeliver(ctx, snap)
			}
			if got := hookReason(t, err); got != wakeReasonSwitchOff {
				t.Fatalf("reason = %q", got)
			}
			got := readTestRecord(t, home)
			if got.State != wake.StateClaimed || got.WaitID != "other-wait" {
				t.Fatalf("record = %s for %s, want the other wait's claim kept", got.State, got.WaitID)
			}
			entries, err := wake.ReadLog(home)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Event == wake.EventHeld {
					t.Fatalf("a held line was logged: %+v", e)
				}
			}
		})
	}
}

// A wait held while the switch was off is woken by the first run after the
// switch is turned on.
func TestWakeHeldThenSwitchOnDelivers(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	on := w.readSw
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	snap := wakeTestSnapshot(stoppedWithEntry)
	_ = w.preStop(ctx, snap)

	w2, _ := wakeTestRun(t)
	w2.home, w2.readSw = home, on
	if err := w2.preStop(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w2.preDeliver(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w2.postCommit(ctx, snap, retaskResult{Outcome: retaskDelivered}); err != nil {
		t.Fatal(err)
	}
	if got := readTestRecord(t, home).State; got != wake.StateDelivered {
		t.Fatalf("state = %q", got)
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"held:switch-off", "delivered:"}) {
		t.Fatalf("log = %v", got)
	}
}

// The switch going off between PreStop and PreDeliver holds the wake rather
// than claiming it.
func TestWakePreDeliverHoldsWhenTheSwitchWentOff(t *testing.T) {
	w, home := wakeTestRun(t)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	if got := hookReason(t, w.preDeliver(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonSwitchOff {
		t.Fatalf("reason = %q", got)
	}
	if got := readTestRecord(t, home).State; got != wake.StateHeld {
		t.Fatalf("state = %q", got)
	}
	if w.claimed {
		t.Fatal("the hold claimed the wait")
	}
}

// A claim found under the lock was left by a run that died before settling:
// it becomes spent, outcome-lost is logged once, and no later run wakes that
// wait.
func TestWakeDeadClaimIsSpent(t *testing.T) {
	ctx := context.Background()
	w, home := wakeTestRun(t)
	claimedAt := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateClaimed, Met: []string{"time"}, ClaimedAt: &claimedAt})
	snap := wakeTestSnapshot(stoppedWithEntry)
	if got := hookReason(t, w.preStop(ctx, snap)); got != wakeReasonOutcomeLost {
		t.Fatalf("reason = %q", got)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateSpent || rec.SettledAt == nil || !wake.Settled(rec.State) {
		t.Fatalf("record = %+v", rec)
	}
	if w.logged != wake.EventOutcomeLost {
		t.Fatalf("logged = %q", w.logged)
	}
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Event != wake.EventOutcomeLost || entries[0].WaitID != wakeTestWait || entries[0].SessionID != wakeTestSession {
		t.Fatalf("log = %+v", entries)
	}
	// The next run sends nothing for the wait, whatever the switch says.
	for _, off := range []bool{false, true} {
		w2, _ := wakeTestRun(t)
		w2.home = home
		if off {
			w2.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		}
		if got := hookReason(t, w2.preStop(ctx, snap)); got != wakeReasonAlreadyWoken {
			t.Fatalf("later run (switch off %v) reason = %q", off, got)
		}
	}
	if got := logEvents(t, home); len(got) != 1 {
		t.Fatalf("log = %v", got)
	}
}

// A dead claim for an earlier wait is spent too, whatever its wait id: the
// line names that wait, this pass sends nothing, and the next one goes on
// with the new wait.
func TestWakeClaimForAnotherWaitIsSpent(t *testing.T) {
	ctx := context.Background()
	const earlier = "w-000000000000"
	w, home := wakeTestRun(t)
	writeTestRecord(t, home, wake.Record{WaitID: earlier, State: wake.StateClaimed, Met: []string{"time"}})
	snap := wakeTestSnapshot(stoppedWithEntry)
	if got := hookReason(t, w.preStop(ctx, snap)); got != wakeReasonOutcomeLost {
		t.Fatalf("reason = %q", got)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateSpent || rec.WaitID != earlier {
		t.Fatalf("record = %s for %s, want spent for %s", rec.State, rec.WaitID, earlier)
	}
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Event != wake.EventOutcomeLost || entries[0].WaitID != earlier {
		t.Fatalf("log = %+v", entries)
	}
	w2, _ := wakeTestRun(t)
	w2.home = home
	if err := w2.preStop(ctx, snap); err != nil {
		t.Fatalf("next pass for the new wait: %v", err)
	}
}

// The same refusal after a claim, met again, is logged once.
func TestWakeRefusedAfterClaimIsLoggedOnce(t *testing.T) {
	ctx := context.Background()
	_, home := wakeTestRun(t)
	snap := wakeTestSnapshot(stoppedWithEntry)
	for i := 0; i < 2; i++ {
		w, _ := wakeTestRun(t)
		w.home = home
		if err := w.preDeliver(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
			t.Fatal(err)
		}
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"refused:" + retaskBusy}) {
		t.Fatalf("log = %v", got)
	}
}

// The wake's caller kind is accepted for a stopped worker, and for a live
// idle one only so its PreStop can refuse it, and for a live waiting one so
// it can clear a settled need's dialog; never for one busy.
func TestWakeDelivererAccepts(t *testing.T) {
	var d resumeWakeDeliverer
	for state, want := range map[workerState]bool{
		stoppedWithEntry: true, liveIdle: true, liveBusy: false, liveWaiting: true,
	} {
		if got := d.Accepts(state, retaskCallerWake); got != want {
			t.Errorf("Accepts(%v, wake) = %v, want %v", state, got, want)
		}
	}
}

func TestWakeRetaskKind(t *testing.T) {
	if !runsOptionChecks(retaskCallerWake, workerView{Record: &workspace.LaunchRecord{}}) {
		t.Error("the wake kind skips the launch option checks")
	}
	if got := retaskLockCommand(retaskCallerWake); got != "wake" {
		t.Errorf("lock holder = %q", got)
	}
}

// cliSources are the non-test Go files of this package and of the session
// listing's, by path. The listing reads wake records, so the rules on who
// writes them hold there too.
func cliSources(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range commandSources(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[f] = string(b)
	}
	return out
}

// Only the wake's retask hooks, which run under the instance lock retaskCore
// holds, may build the lock proof or write a wake record.
func TestWakeRecordWritesOnlyInTheHooks(t *testing.T) {
	writes := regexp.MustCompile(`wake\.(HeldInstanceLock|WriteRecord|RemoveRecord)\(`)
	for name, src := range cliSources(t) {
		if name == "wake_hooks.go" {
			continue
		}
		if m := writes.FindString(src); m != "" {
			t.Errorf("%s calls %s; wake records are written only by wake_hooks.go's hooks", name, m)
		}
	}
}

// Every wake is delivered through retaskCore, never around it: the wake files
// reach no deliverer, launch or wake function of their own, and the one send
// the pass makes is wakeRetaskCore, which is retaskCore.
func TestWakeDeliversOnlyThroughRetaskCore(t *testing.T) {
	if reflect.ValueOf(wakeRetaskCore).Pointer() != reflect.ValueOf(retaskCore).Pointer() {
		t.Fatal("wakeRetaskCore is not retaskCore")
	}
	around := regexp.MustCompile(`\b(retaskWakeFunc|realRetaskWake|defaultRetaskDeliverer|resumeWakeDeliverer|resumeWakeArgs|\.Deliver\(|exec\.Command|os/exec|syscall\.Exec)`)
	src := cliSources(t)
	for _, name := range []string{"wake.go", "wake_hooks.go", "../removalpass/answers_waits.go"} {
		body, ok := src[name]
		if !ok {
			t.Fatalf("%s is missing", name)
		}
		if m := around.FindString(body); m != "" {
			t.Errorf("%s names %s: a wake must be delivered through retaskCore", name, m)
		}
	}
	calls := regexp.MustCompile(`\bwakeRetaskCore\(|\bretaskCore\(`)
	if n := len(calls.FindAllString(src["wake.go"], -1)); n != 1 {
		t.Errorf("wake.go calls retaskCore %d times, want exactly 1", n)
	}
	if calls.MatchString(src["wake_hooks.go"]) {
		t.Error("wake_hooks.go calls retaskCore; its hooks run inside it")
	}
}
