package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The wake's stop of a live idle session: only under the current terms,
// with nothing in flight, no block, every limit passing, and the same read
// again right before the stop; a stop is always followed by the resume; a
// stop whose turn isn't confirmed blocks further stops and is alerted.

var stopIdleOnAt = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// stopIdleRun is a wake run whose switch is on under the current terms.
func stopIdleRun(t *testing.T) (*wakeRun, string) {
	t.Helper()
	w, home := wakeTestRun(t)
	w.readSw = func(string) (wake.Switch, error) {
		return wake.Switch{OnAt: stopIdleOnAt, Terms: wake.CurrentTerms, OnBy: wake.OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Person}}}, nil
	}
	return w, home
}

// idleSnapshot is a live idle session whose job state says nothing is in
// flight when empty is true.
func idleSnapshot(empty bool) workerSnapshot {
	s := wakeTestSnapshot(liveIdle)
	s.InFlight = jobstate.InFlight{Empty: empty, NothingQueued: empty}
	return s
}

func TestWakeStopIdlePreStop(t *testing.T) {
	ctx := context.Background()

	t.Run("current terms and nothing in flight go on to the stop", func(t *testing.T) {
		w, home := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStop = %v, want nil", err)
		}
		if !w.stopIdle {
			t.Fatal("stopIdle not set")
		}
		assertNoRecord(t, home)
	})

	t.Run("older terms hold it running", func(t *testing.T) {
		w, home := wakeTestRun(t)
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		if w.stopIdle {
			t.Fatal("stopIdle set under older terms")
		}
		if rec := readTestRecord(t, home); rec.Reason != wakeReasonRunning {
			t.Fatalf("record = %+v", rec)
		}
	})

	t.Run("counts that aren't both 0 hold it running", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(false))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
		if w.stopIdle {
			t.Fatal("stopIdle set with something in flight")
		}
	})

	t.Run("a block holds it stops-blocked", func(t *testing.T) {
		w, home := stopIdleRun(t)
		if err := wake.BlockStops(home, wake.StopsBlocked{SessionID: "other", Reason: "wake-unconfirmed", At: wakeTestNow, SwitchOnAt: stopIdleOnAt}); err != nil {
			t.Fatal(err)
		}
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonStopsBlocked {
			t.Fatalf("reason = %q", got)
		}
	})

	t.Run("a block from an earlier switch doesn't", func(t *testing.T) {
		w, home := stopIdleRun(t)
		if err := wake.BlockStops(home, wake.StopsBlocked{SessionID: "other", Reason: "wake-unconfirmed", At: wakeTestNow, SwitchOnAt: stopIdleOnAt.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStop = %v", err)
		}
	})

	t.Run("a person's turn in the quiet period holds it", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		w.person = personAt(wakeTestNow.Add(-5 * time.Minute))
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q, want quiet-period", got)
		}
		if w.stopIdle {
			t.Fatal("stopIdle set in the quiet period")
		}
	})

	t.Run("the switch off holds it running, not switch-off", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		if got := hookReason(t, w.preStop(ctx, idleSnapshot(true))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
	})
}

// The last read right before the stop holds what PreStop would: a person's
// turn that arrived after PreStop starts a quiet period, and nothing is
// stopped.
func TestWakeStopIdleFinalRead(t *testing.T) {
	ctx := context.Background()
	t.Run("all still holds and takes no slot outside a pass", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatal(err)
		}
		if err := w.preStopFinal(ctx, idleSnapshot(true)); err != nil {
			t.Fatalf("preStopFinal = %v", err)
		}
	})
	t.Run("a person's turn since holds quiet-period", func(t *testing.T) {
		w, home := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatal(err)
		}
		w.person = personAt(wakeTestNow.Add(-time.Minute))
		if got := hookReason(t, w.preStopFinal(ctx, idleSnapshot(true))); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.Reason != wakeReasonQuietPeriod {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("a task since holds running", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatal(err)
		}
		if got := hookReason(t, w.preStopFinal(ctx, idleSnapshot(false))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
	})
	t.Run("the switch off since holds", func(t *testing.T) {
		w, _ := stopIdleRun(t)
		if err := w.preStop(ctx, idleSnapshot(true)); err != nil {
			t.Fatal(err)
		}
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		if got := hookReason(t, w.preStopFinal(ctx, idleSnapshot(true))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
	})
}

// Once the session is stopped, it is resumed whatever the limits and the
// switch read now: a message that reached it after the stop doesn't leave it
// stopped. The record says it was stopped live, and cut short when it was.
func TestWakeStopIdleAlwaysResumes(t *testing.T) {
	ctx := context.Background()
	w, home := stopIdleRun(t)
	snap := idleSnapshot(true)
	if err := w.preStop(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := w.preStopFinal(ctx, snap); err != nil {
		t.Fatal(err)
	}
	// After the stop: a message landed, and the switch went off.
	w.person = personAt(wakeTestNow.Add(-time.Minute))
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	stopped := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preDeliver(ctx, stopped); err != nil {
		t.Fatalf("preDeliver after the stop = %v, want the resume to go on", err)
	}
	if err := w.postCommit(ctx, stopped, retaskResult{Outcome: retaskDelivered, Stopped: true, CutShort: true}); err != nil {
		t.Fatal(err)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateDelivered || !rec.StoppedLive || !rec.CutShort {
		t.Fatalf("record = %+v, want delivered, stopped live and cut short", rec)
	}
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	last := entries[len(entries)-1]
	if last.Event != wake.EventDelivered || !last.StoppedLive || !last.CutShort {
		t.Fatalf("log line = %+v", last)
	}
}

// A stopped session's resume that isn't confirmed is settled
// sent-unconfirmed and stopped live, and blocks further stops; a trust
// refusal after the stop says the turn is saved.
func TestWakeStopIdleUnconfirmed(t *testing.T) {
	ctx := context.Background()
	for _, saved := range []bool{false, true} {
		name := "unconfirmed"
		if saved {
			name = "turn saved"
		}
		t.Run(name, func(t *testing.T) {
			w, home := stopIdleRun(t)
			snap := idleSnapshot(true)
			if err := w.preStop(ctx, snap); err != nil {
				t.Fatal(err)
			}
			if err := w.preStopFinal(ctx, snap); err != nil {
				t.Fatal(err)
			}
			stopped := wakeTestSnapshot(stoppedWithEntry)
			if err := w.preDeliver(ctx, stopped); err != nil {
				t.Fatal(err)
			}
			res := retaskResult{Outcome: retaskUnconfirmed, State: retaskWakeUnconfirmed, Stopped: true, TurnSaved: saved}
			if err := w.postCommit(ctx, stopped, res); err != nil {
				t.Fatal(err)
			}
			if err := w.stopUnconfirmed(stopped.View, res); err != nil {
				t.Fatal(err)
			}
			rec := readTestRecord(t, home)
			wantReason := retaskWakeUnconfirmed
			wantKind := observe.WakeAlertTurnUnconfirmed
			if saved {
				wantReason, wantKind = retaskDirNotTrusted, observe.WakeAlertTurnSaved
			}
			if rec.State != wake.StateSentUnconfirmed || !rec.StoppedLive || rec.Reason != wantReason {
				t.Fatalf("record = %+v", rec)
			}
			if kind, _, ok := wakeAlertFor(rec); !ok || kind != wantKind {
				t.Fatalf("alert = %q (%v), want %q", kind, ok, wantKind)
			}
			b, err := wake.ReadStopsBlock(home)
			if err != nil {
				t.Fatal(err)
			}
			if b.SessionID != wakeTestSession || b.TurnSaved != saved || !b.SwitchOnAt.Equal(stopIdleOnAt) {
				t.Fatalf("block = %+v", b)
			}
			// The next live idle session is held stops-blocked.
			w2, _ := stopIdleRun(t)
			w2.home = home
			w2.target.WaitID = "w-000000000002"
			w2.asks = func(observe.Marker) wake.Answer { return metTimeAnswer("w-000000000002") }
			if got := hookReason(t, w2.preStop(ctx, idleSnapshot(true))); got != wakeReasonStopsBlocked {
				t.Fatalf("next session = %q, want stops-blocked", got)
			}
		})
	}
}

// A stop whose run ended before anything was claimed or settled is held
// turn-unconfirmed, stopped live, alerted, and blocks stops.
func TestWakeStopIdleUnconfirmedBeforeTheClaim(t *testing.T) {
	ctx := context.Background()
	w, home := stopIdleRun(t)
	snap := idleSnapshot(true)
	if err := w.preStop(ctx, snap); err != nil {
		t.Fatal(err)
	}
	res := retaskResult{Outcome: retaskRefused, State: wakeReasonWaitChanged, Stopped: true}
	if err := w.stopUnconfirmed(snap.View, res); err != nil {
		t.Fatal(err)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonTurnUnconfirmed || !rec.StoppedLive {
		t.Fatalf("record = %+v", rec)
	}
	if kind, _, ok := wakeAlertFor(rec); !ok || kind != observe.WakeAlertTurnUnconfirmed {
		t.Fatalf("alert = %q (%v)", kind, ok)
	}
	if wakeAlertNeedsSwitch(observe.WakeAlertTurnUnconfirmed) {
		t.Fatal("a turn-unconfirmed alert waits on the switch")
	}
	if _, err := wake.ReadStopsBlock(home); err != nil {
		t.Fatalf("no block: %v", err)
	}
}

// retaskCore's own check: the guard no hook can loosen.
func TestWakeStopIdleGuard(t *testing.T) {
	old := wakeStopIdleAllowed
	t.Cleanup(func() { wakeStopIdleAllowed = old })
	block := &wake.StopsBlocked{SessionID: "other"}
	cases := map[string]struct {
		on, allowed bool
		block       *wake.StopsBlocked
		review      bool
		empty       bool
		want        string
	}{
		"allowed":         {on: true, allowed: true, empty: true},
		"review":          {on: true, allowed: true, empty: true, review: true, want: wakeReasonRunning},
		"switch off":      {empty: true, want: wakeReasonRunning},
		"older terms":     {on: true, empty: true, want: wakeReasonRunning},
		"blocked":         {on: true, block: block, empty: true, want: wakeReasonStopsBlocked},
		"something to do": {on: true, allowed: true, want: wakeReasonRunning},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wakeStopIdleAllowed = func(string) (wake.Switch, bool, bool, *wake.StopsBlocked) {
				return wake.Switch{}, tc.on, tc.allowed, tc.block
			}
			snap := idleSnapshot(tc.empty)
			if tc.review {
				snap.View.Staged = &watch.StagedRecord{}
			}
			got := wakeStopIdleRefusal(snap.View, snap)
			switch {
			case tc.want == "" && got != nil:
				t.Fatalf("refused %+v, want none", got)
			case tc.want != "" && (got == nil || got.Reason != tc.want):
				t.Fatalf("refusal = %+v, want %q", got, tc.want)
			}
		})
	}
}

// A refusal retaskCore makes before any stop that no later pass clears is
// held with its own word, and alerted while the switch is on.
func TestWakeStuckRefusalsHold(t *testing.T) {
	for _, reason := range []string{retaskTranscriptDirGone, retaskHooksMissing, retaskDirNotTrusted} {
		t.Run(reason, func(t *testing.T) {
			w, home := stopIdleRun(t)
			v := wakeTestSnapshot(stoppedWithEntry).View
			if got := w.settleStuck(v, reason, retaskResult{Outcome: retaskRefused, State: reason}); got != reason {
				t.Fatalf("settleStuck = %q", got)
			}
			rec := readTestRecord(t, home)
			if rec.State != wake.StateHeld || rec.Reason != reason {
				t.Fatalf("record = %+v", rec)
			}
			kind, _, ok := wakeAlertFor(rec)
			if !ok || kind != reason {
				t.Fatalf("alert = %q (%v), want %q", kind, ok, reason)
			}
			if !wakeAlertNeedsSwitch(kind) {
				t.Fatalf("%s alerts with the switch off", kind)
			}
			// After the stop, nothing is held as stuck.
			w2, home2 := stopIdleRun(t)
			if got := w2.settleStuck(v, reason, retaskResult{Outcome: retaskRefused, State: reason, Stopped: true}); got != "" {
				t.Fatalf("settleStuck after a stop = %q", got)
			}
			assertNoRecord(t, home2)
		})
	}
}

// niwa wake status says what older terms still do and names a block.
func TestWakeStatusTermsAndBlock(t *testing.T) {
	f := newWakePassFixture(t)
	by := wake.OnBy{User: "pat", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "test"}}
	if _, err := wake.TurnOn(f.home, by, nil, stopIdleOnAt); err != nil {
		t.Fatal(err)
	}
	status := statusOf(t, f, wake.Record{})
	if strings.Contains(status, "older terms") || strings.Contains(status, "stops: blocked") {
		t.Fatalf("status under the current terms = %q", status)
	}
	sw, err := wake.ReadSwitch(f.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := wake.BlockStops(f.home, wake.StopsBlocked{SessionID: answerTestSession, Reason: retaskWakeUnconfirmed, TurnSaved: true, At: stopIdleOnAt.Add(time.Hour), SwitchOnAt: sw.OnAt}); err != nil {
		t.Fatal(err)
	}
	status = statusOf(t, f, wake.Record{})
	if !strings.Contains(status, "stops: blocked since") || !strings.Contains(status, "its turn is saved") || !strings.Contains(status, "ended sessions are still woken") {
		t.Fatalf("status with a block = %q", status)
	}

	// A marker written under the first terms.
	f2 := newWakePassFixture(t)
	writeOldTermsSwitch(t, f2.home)
	status = statusOf(t, f2, wake.Record{})
	if !strings.Contains(status, "on under older terms") || !strings.Contains(status, "ended sessions are still woken") || !strings.Contains(status, "run niwa wake on again") {
		t.Fatalf("status under older terms = %q", status)
	}
}

// writeOldTermsSwitch writes a switch file with no terms, as a niwa before
// the stop of an idle session wrote it.
func writeOldTermsSwitch(t *testing.T, home string) {
	t.Helper()
	by := wake.OnBy{User: "pat", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "test"}}
	if _, err := wake.TurnOn(home, by, nil, stopIdleOnAt); err != nil {
		t.Fatal(err)
	}
	path := hostdir.WakeOnPath(home)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "terms")
	if data, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if sw, err := wake.ReadSwitch(home); err != nil || sw.StopsIdle() {
		t.Fatalf("the old-terms switch reads %+v, %v", sw, err)
	}
}

// The terms niwa wake on shows say it is for this host only, that nothing
// else needs it, what happens to an idle session, and that one with a
// terminal attached isn't stopped.
func TestWakeOnTerms(t *testing.T) {
	for _, want := range []string{
		"for this host only",
		"nothing else needs it turned on",
		"stopped and resumed",
		"terminal attached is never stopped",
		"last 15 minutes",
		"Ended sessions are still woken",
		"niwa wake off turns all of this off",
	} {
		if !strings.Contains(wakeOnTerms, want) {
			t.Errorf("the terms don't say %q", want)
		}
	}
	if i, j := strings.Index(wakeOnTerms, "for this host only"), strings.Index(wakeOnTerms, "Turning the wake pass on"); i < 0 || i > j {
		t.Error("the host-only line isn't at the top")
	}
}

// niwa wake on --help says what the terms say about an attached terminal.
func TestWakeOnHelpSaysAnAttachedTerminalIsNeverStopped(t *testing.T) {
	long := strings.Join(strings.Fields(wakeOnCmd.Long), " ")
	if !strings.Contains(long, "A session with a terminal attached is never stopped: niwa holds its turn until the terminal is gone.") {
		t.Errorf("niwa wake on --help doesn't say an attached terminal is never stopped: %q", long)
	}
}
