package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/wake"
)

// After a stop the wake couldn't confirm, its turn may have arrived, or a
// trust refusal saved it for the session's next start, so no later pass
// sends that session the same wait again on its own. Only a person's niwa
// wake on lets a wake go to it again. The stops block stands whenever it
// can't be tied to the switch, and a block that can't be written halts the
// rest of the pass and is alerted.

// unconfirmedStop runs the first pass's hooks for a live idle session whose
// stop wasn't confirmed and returns the record they leave: held
// turn-unconfirmed when the run ended before its claim, sent-unconfirmed
// after the claim, and sent-unconfirmed with the turn saved after a trust
// refusal.
func unconfirmedStop(t *testing.T, kind string) wake.Record {
	t.Helper()
	ctx := context.Background()
	w, home := stopIdleRun(t)
	snap := idleSnapshot(true)
	if err := w.preStop(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.preStopFinal(ctx, snap); err != nil {
		t.Fatal(err)
	}
	stopped := wakeTestSnapshot(stoppedWithEntry)
	res := retaskResult{Outcome: retaskRefused, State: wakeReasonWaitChanged, Stopped: true}
	if kind != "before the claim" {
		if err := w.preDeliver(ctx, stopped); err != nil {
			t.Fatal(err)
		}
		res = retaskResult{Outcome: retaskUnconfirmed, State: retaskWakeUnconfirmed, Stopped: true, TurnSaved: kind == "turn saved"}
		if err := w.postCommit(ctx, stopped, res); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.stopUnconfirmed(stopped.View, res); err != nil {
		t.Fatal(err)
	}
	rec := readTestRecord(t, home)
	if !rec.StoppedLive {
		t.Fatalf("first pass record = %+v, want stopped live", rec)
	}
	if kind == "turn saved" && !rec.TurnSaved {
		t.Fatalf("first pass record = %+v, want the turn saved", rec)
	}
	return rec
}

// The second pass, through retaskCore with the wake's own hooks, sends
// nothing for the same wait, whether the session is stopped now or live and
// idle with nothing in flight.
func TestWakeNoSecondTurnAfterAnUnconfirmedStop(t *testing.T) {
	for _, kind := range []string{"before the claim", "no confirmation", "turn saved"} {
		for _, alive := range []bool{false, true} {
			name := kind + "/stopped"
			if alive {
				name = kind + "/live idle"
			}
			t.Run(name, func(t *testing.T) {
				first := unconfirmedStop(t, kind)
				withStopIdleAllowed(t, true, true)
				rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
					if !alive {
						s.Session = &claudestub.Session{Short: s.Session.Short, SessionID: s.Session.SessionID, Cwd: s.Session.Cwd}
					}
				})
				rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
				v := observeView(t, rf)
				rec := first
				rec.SessionID, rec.RunningSessionID, rec.Instance = resumeTestSessionID, "", v.InstancePath
				if err := wake.WriteRecord(rf.home, wake.HeldInstanceLock(v.InstancePath), rec); err != nil {
					t.Fatal(err)
				}
				w := newWakeRun(rf.home, wakeTarget{Root: rf.root, SessionID: resumeTestSessionID, DispatchID: "d-1", WaitID: rec.WaitID}, nil)
				w.readSw = func(string) (wake.Switch, error) {
					return wake.Switch{OnAt: stopIdleOnAt, Terms: wake.CurrentTerms, OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
				}
				w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(rec.WaitID) }
				noLimits(w)
				res, err := retaskCore(context.Background(), v, w.caller(metTimeAnswer(rec.WaitID)))
				var hr *retaskHookRefusal
				if !errors.As(err, &hr) || res.Outcome != retaskRefused || res.Stopped {
					t.Fatalf("second pass = %+v, %v; want a refusal with nothing stopped", res, err)
				}
				want := wakeReasonAlreadyWoken
				if first.State == wake.StateHeld {
					want = wakeReasonTurnUnconfirmed
				}
				if hr.Reason != want {
					t.Fatalf("second pass refused %q, want %q", hr.Reason, want)
				}
				rf.assertNoAction(t)
				if after, err := wake.ReadRecord(rf.home, resumeTestSessionID); err != nil || after.State != rec.State || after.Reason != rec.Reason || after.Wakes != rec.Wakes {
					t.Fatalf("record after the second pass = %+v, %v; want it as the first pass left it", after, err)
				}
			})
		}
	}
}

// A held turn-unconfirmed wake stands until niwa wake on is run after it
// was held, and a new wait in the session isn't held by it.
func TestWakeUnconfirmedStopReleasedOnlyByWakeOn(t *testing.T) {
	ctx := context.Background()
	first := unconfirmedStop(t, "before the claim")
	w, home := wakeTestRun(t)
	writeTestRecord(t, home, first)
	stopped := wakeTestSnapshot(stoppedWithEntry)
	if got := hookReason(t, w.preStop(ctx, stopped)); got != wakeReasonTurnUnconfirmed {
		t.Fatalf("before niwa wake on = %q, want %s", got, wakeReasonTurnUnconfirmed)
	}
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, errors.New("unreadable") }
	if got := hookReason(t, w.preStop(ctx, stopped)); got != wakeReasonTurnUnconfirmed {
		t.Fatalf("with the switch unreadable = %q, want %s", got, wakeReasonTurnUnconfirmed)
	}
	later := first.HeldSince.Add(time.Hour)
	w.readSw = func(string) (wake.Switch, error) {
		return wake.Switch{OnAt: later, Terms: wake.CurrentTerms, OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
	}
	if err := w.preStop(ctx, stopped); err != nil {
		t.Fatalf("after niwa wake on: %v", err)
	}

	w2, home2 := wakeTestRun(t)
	writeTestRecord(t, home2, first)
	w2.target.WaitID = "w-000000000002"
	w2.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-000000000002") }
	if err := w2.preStop(ctx, stopped); err != nil {
		t.Fatalf("a new wait: %v", err)
	}
}

// A block written when the switch couldn't be read carries no on_at; it
// stands under any switch, and the next live idle session isn't stopped.
func TestWakeZeroOnAtBlockStands(t *testing.T) {
	ctx := context.Background()
	w, home := stopIdleRun(t)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, errors.New("unreadable") }
	if err := w.stopUnconfirmed(wakeTestSnapshot(stoppedWithEntry).View, retaskResult{State: wakeReasonWaitChanged, Stopped: true}); err != nil {
		t.Fatal(err)
	}
	b, err := wake.ReadStopsBlock(home)
	if err != nil || !b.SwitchOnAt.IsZero() {
		t.Fatalf("block = %+v, %v; want one with no on_at", b, err)
	}
	sw := wake.Switch{OnAt: stopIdleOnAt, Terms: wake.CurrentTerms}
	if allowed, block := wake.StopsAllowed(home, sw); allowed || block == nil {
		t.Fatalf("StopsAllowed = %v, %+v; want the block to stand", allowed, block)
	}
	w2, _ := stopIdleRun(t)
	w2.home = home
	w2.target.WaitID = "w-000000000002"
	w2.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-000000000002") }
	if got := hookReason(t, w2.preStop(ctx, idleSnapshot(true))); got != wakeReasonStopsBlocked {
		t.Fatalf("next live idle session = %q, want stops-blocked", got)
	}
	if err := wake.ClearStopsBlock(home); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := wake.StopsAllowed(home, sw); !allowed {
		t.Fatal("stops aren't allowed once niwa wake on removed the block")
	}
}

// A block that can't be written halts stops for the rest of the pass: the
// next live idle session in the pass is held stops-blocked, and the record
// makes the block-unwritten alert due whatever the switch says.
func TestWakeUnwrittenBlockHaltsThePass(t *testing.T) {
	ctx := context.Background()
	saved := wakeBlockStops
	t.Cleanup(func() { wakeBlockStops = saved })
	wakeBlockStops = func(string, wake.StopsBlocked) error { return errors.New("the wake directory is read-only") }

	slots := &wakeSlots{left: wakeDeliveriesPerPass}
	w, home := stopIdleRun(t)
	w.slots = slots
	snap := idleSnapshot(true)
	if err := w.preStop(ctx, snap); err != nil {
		t.Fatal(err)
	}
	err := w.stopUnconfirmed(wakeTestSnapshot(stoppedWithEntry).View, retaskResult{State: wakeReasonWaitChanged, Stopped: true})
	if err == nil {
		t.Fatal("the failed block write wasn't returned")
	}
	if !slots.stopsHalted() {
		t.Fatal("the pass isn't halted")
	}
	rec := readTestRecord(t, home)
	if !rec.BlockFailed || rec.State != wake.StateHeld || rec.Reason != wakeReasonTurnUnconfirmed {
		t.Fatalf("record = %+v, want held turn-unconfirmed with the block failure", rec)
	}
	if kind, _, ok := wakeAlertFor(rec); !ok || kind != observe.WakeAlertBlockUnwritten || wakeAlertNeedsSwitch(kind) {
		t.Fatalf("alert = %q (%v), want block-unwritten sent whatever the switch says", kind, ok)
	}
	if a, ok := observe.WakeAlert(observe.WakeAlertBlockUnwritten, wakeTestSession, rec.WaitID, "h"); !ok || a.Title == "" {
		t.Fatalf("alert text = %+v, %v", a, ok)
	}

	w2, _ := stopIdleRun(t)
	w2.home, w2.slots = home, slots
	w2.target.SessionID, w2.target.WaitID = "s-other", "w-000000000002"
	w2.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-000000000002") }
	other := idleSnapshot(true)
	other.View.SessionID, other.View.InstancePath = "s-other", t.TempDir()
	if got := hookReason(t, w2.preStop(ctx, other)); got != wakeReasonStopsBlocked {
		t.Fatalf("next live idle session in the pass = %q, want stops-blocked", got)
	}
	if _, err := wake.ReadStopsBlock(home); err == nil {
		t.Fatal("a block was written")
	}
}
