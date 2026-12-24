package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The wake's limits: once per wait, a session stopped on purpose, the wake
// limit, the quiet period and a unit marked over, and the order PreStop and
// PreDeliver read them in.

// wakeTestNow is the clock wakeTestRun sets.
var wakeTestNow = time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC)

// stopNoteSID is the session the stop-note cases read.
const stopNoteSID = "6f1d2c3b-4a5e-4f60-8a7b-9c0d1e2f3a4b"

func personAt(at time.Time) func(workerSnapshot, time.Time) activity.Activity {
	return func(workerSnapshot, time.Time) activity.Activity {
		return activity.Activity{State: activity.StateAt, At: at}
	}
}

// deliverOnce runs w's hooks for a stopped worker in retaskCore's order and
// reports whether the turn would have been sent.
func deliverOnce(t *testing.T, w *wakeRun) (bool, string) {
	t.Helper()
	ctx := context.Background()
	snap := wakeTestSnapshot(stoppedWithEntry)
	if err := w.preStop(ctx, snap); err != nil {
		return false, hookReason(t, err)
	}
	if err := w.preDeliver(ctx, snap); err != nil {
		return false, hookReason(t, err)
	}
	if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskDelivered}); err != nil {
		t.Fatal(err)
	}
	return true, ""
}

// Of two runs racing for one session under its instance lock, exactly one
// sends the turn; the other is refused already-woken.
func TestWakeTwoRacingRunsSendOneTurn(t *testing.T) {
	_, home := wakeTestRun(t)
	var lock sync.Mutex
	var mu sync.Mutex
	sent, refused := 0, []string{}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		w, _ := wakeTestRun(t)
		w.home = home
		wg.Add(1)
		go func() {
			defer wg.Done()
			lock.Lock()
			defer lock.Unlock()
			ok, why := deliverOnce(t, w)
			mu.Lock()
			defer mu.Unlock()
			if ok {
				sent++
			} else {
				refused = append(refused, why)
			}
		}()
	}
	wg.Wait()
	if sent != 1 || !reflect.DeepEqual(refused, []string{wakeReasonAlreadyWoken}) {
		t.Fatalf("sent %d, refused %v; want one turn and one already-woken", sent, refused)
	}
	// A claim the first run holds refuses the second in PreDeliver too.
	w1, home2 := wakeTestRun(t)
	if err := w1.preDeliver(context.Background(), wakeTestSnapshot(stoppedWithEntry)); err != nil {
		t.Fatal(err)
	}
	w2, _ := wakeTestRun(t)
	w2.home = home2
	if got := hookReason(t, w2.preDeliver(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
		t.Fatalf("second claim's reason = %q", got)
	}
}

// One turn per wait: a second met item of the same wait and a later pass
// send nothing; a newer wait id is a new wait, woken once in turn.
func TestWakeOncePerWait(t *testing.T) {
	w, home := wakeTestRun(t)
	if ok, why := deliverOnce(t, w); !ok {
		t.Fatalf("first wake refused %s", why)
	}
	both := wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{
		{Kind: "time", At: "2026-12-18T10:05:00Z", Met: true},
		{Kind: "time", At: "2026-12-18T10:06:00Z", Met: true},
	}}
	for name, answer := range map[string]wake.Answer{"a second met item": both, "a later pass": metTimeAnswer(wakeTestWait)} {
		w2, _ := wakeTestRun(t)
		w2.home = home
		w2.asks = func(observe.Marker) wake.Answer { return answer }
		if ok, why := deliverOnce(t, w2); ok || why != wakeReasonAlreadyWoken {
			t.Fatalf("%s: sent %v, reason %q; want already-woken", name, ok, why)
		}
	}
	const newer = "w-aaaaaaaaaaaa"
	w3 := newWakeRun(home, wakeTarget{Root: "/w", SessionID: wakeTestSession, DispatchID: "d-1", WaitID: newer}, nil)
	w3.now, w3.readSw = w.now, w.readSw
	noLimits(w3)
	w3.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(newer) }
	if ok, why := deliverOnce(t, w3); !ok {
		t.Fatalf("the newer wait was refused %s", why)
	}
	rec := readTestRecord(t, home)
	if rec.WaitID != newer || rec.State != wake.StateDelivered || rec.Wakes != 2 {
		t.Fatalf("record = %+v, want the newer wait delivered with the count carried to 2", rec)
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"delivered:", "delivered:"}) {
		t.Fatalf("log = %v", got)
	}
}

// stopNoteSession is a session on disk for the stop-note read: a workspace
// root, an instance, a transcript and, when by is set, a stop note niwa
// wrote at noteAt.
type stopNoteSession struct {
	// root, inst and transcript are the session's paths; its id is
	// stopNoteSID, a real session id, since the note's path is built from it.
	root, inst, transcript string
}

func newStopNoteSession(t *testing.T) stopNoteSession {
	t.Helper()
	base := canonicalTempDir(t)
	home := filepath.Join(base, "home")
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	s := stopNoteSession{root: filepath.Join(base, "ws"), inst: filepath.Join(base, "ws", "inst-1")}
	s.transcript = sessionattach.TranscriptPath(home, s.inst, stopNoteSID)
	return s
}

func (s stopNoteSession) snapshot() workerSnapshot {
	return workerSnapshot{View: workerView{SessionID: stopNoteSID, InstancePath: s.inst, Root: s.root}, State: stoppedWithEntry}
}

func (s stopNoteSession) note(t *testing.T, by string, at time.Time) {
	t.Helper()
	if err := workspace.WriteStopNote(s.root, workspace.StopNote{SessionID: stopNoteSID, PriorClass: "idle", By: by, WrittenAt: at}); err != nil {
		t.Fatal(err)
	}
}

func (s stopNoteSession) turns(t *testing.T, at ...time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(s.transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	body := ""
	for _, a := range at {
		body += transcriptTurn(a.Format(time.RFC3339Nano), "human", "go")
	}
	if err := os.WriteFile(s.transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A session is stopped on purpose only when niwa stop wrote its note after
// the transcript's last turn; a retask's note, an older niwa's and a
// person's turn after the note don't hold it. A note that fails its read
// can't tell; a transcript that can't be read beside a niwa stop note holds.
func TestWakeStoppedOnPurpose(t *testing.T) {
	turn := wakeTestNow.Add(-time.Hour)
	cases := []struct {
		name       string
		setup      func(t *testing.T, s stopNoteSession)
		wantReason string
	}{
		{"no note", func(t *testing.T, s stopNoteSession) { s.turns(t, turn) }, ""},
		{"niwa stop after the last turn", func(t *testing.T, s stopNoteSession) {
			s.turns(t, turn)
			s.note(t, workspace.StopNoteByNiwaStop, turn.Add(time.Minute))
		}, wakeReasonStoppedOnPurpose},
		{"niwa stop with no turn at all", func(t *testing.T, s stopNoteSession) {
			s.turns(t)
			s.note(t, workspace.StopNoteByNiwaStop, turn)
		}, wakeReasonStoppedOnPurpose},
		{"retask's own note", func(t *testing.T, s stopNoteSession) {
			s.turns(t, turn)
			s.note(t, retaskCallerCLI, turn.Add(time.Minute))
		}, ""},
		{"an older niwa's note", func(t *testing.T, s stopNoteSession) {
			s.turns(t, turn)
			s.note(t, "", turn.Add(time.Minute))
		}, ""},
		{"a person's turn after the note", func(t *testing.T, s stopNoteSession) {
			s.turns(t, turn, turn.Add(2*time.Minute))
			s.note(t, workspace.StopNoteByNiwaStop, turn.Add(time.Minute))
		}, ""},
		{"a note that fails its read", func(t *testing.T, s stopNoteSession) {
			s.turns(t, turn)
			s.note(t, workspace.StopNoteByNiwaStop, turn.Add(time.Minute))
			if err := os.Chmod(filepath.Join(workspace.StopNoteDir(s.root), stopNoteSID+".json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, wakeReasonStopNoteUnreadable},
		{"a transcript that can't be read", func(t *testing.T, s stopNoteSession) {
			s.note(t, workspace.StopNoteByNiwaStop, turn)
		}, wakeReasonReleaseUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStopNoteSession(t)
			tc.setup(t, s)
			w, home := wakeTestRun(t)
			w.standing = wakeStandingOf
			err := w.preStop(context.Background(), s.snapshot())
			if tc.wantReason == "" {
				if err != nil {
					t.Fatalf("preStop = %v, want it to pass", err)
				}
				assertNoRecord(t, home)
				return
			}
			if got := hookReason(t, err); got != tc.wantReason {
				t.Fatalf("reason = %q, want %q", got, tc.wantReason)
			}
			if tc.wantReason == wakeReasonStopNoteUnreadable {
				assertNoRecord(t, home)
				return
			}
			rec := readTestRecordAt(t, home)
			if rec.State != wake.StateHeld || rec.Reason != tc.wantReason {
				t.Fatalf("record = %+v", rec)
			}
		})
	}
}

// readTestRecordAt reads the test session's record whatever instance it
// names.
func readTestRecordAt(t *testing.T, home string) wake.Record {
	t.Helper()
	rec, err := wake.ReadRecord(home, wakeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// The count is carried across wait ids, adds one for each settled state,
// starts again at a person's turn, and holds the wake at ten in PreStop and
// again in PreDeliver. An activity read that can't tell leaves it.
func TestWakeLimitCount(t *testing.T) {
	since := wakeTestNow.Add(-2 * time.Hour)
	t.Run("carried across wait ids", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
		if ok, why := deliverOnce(t, w); !ok {
			t.Fatalf("refused %s", why)
		}
		rec := readTestRecord(t, home)
		if rec.Wakes != 4 || !rec.WakesSince.Equal(since) {
			t.Fatalf("record = %+v, want 4 wakes since %v", rec, since)
		}
	})
	t.Run("held carries the count", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
		_ = w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))
		if rec := readTestRecord(t, home); rec.State != wake.StateHeld || rec.Wakes != 3 || !rec.WakesSince.Equal(since) {
			t.Fatalf("record = %+v", rec)
		}
	})
	for _, tc := range []struct {
		name  string
		res   retaskResult
		state string
	}{
		{"delivered", retaskResult{Outcome: retaskDelivered}, wake.StateDelivered},
		{"sent-unconfirmed", retaskResult{Outcome: retaskUnconfirmed, State: retaskWakeUnconfirmed}, wake.StateSentUnconfirmed},
	} {
		t.Run("adds one when "+tc.name, func(t *testing.T) {
			w, home := wakeTestRun(t)
			snap := wakeTestSnapshot(stoppedWithEntry)
			if err := w.preDeliver(context.Background(), snap); err != nil {
				t.Fatal(err)
			}
			if err := w.postCommit(context.Background(), snap, tc.res); err != nil {
				t.Fatal(err)
			}
			rec := readTestRecord(t, home)
			if rec.State != tc.state || rec.Wakes != 1 || rec.WakesSince == nil || !rec.WakesSince.Equal(wakeTestNow) {
				t.Fatalf("record = %+v", rec)
			}
		})
	}
	t.Run("adds one when a dead claim is spent", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateClaimed, Wakes: 2, WakesSince: &since})
		_ = w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))
		if rec := readTestRecord(t, home); rec.State != wake.StateSpent || rec.Wakes != 3 {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("refused after the claim adds nothing", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 2, WakesSince: &since})
		snap := wakeTestSnapshot(stoppedWithEntry)
		if err := w.preDeliver(context.Background(), snap); err != nil {
			t.Fatal(err)
		}
		if err := w.postCommit(context.Background(), snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
			t.Fatal(err)
		}
		if rec := readTestRecord(t, home); rec.Wakes != 2 || rec.WaitID != "w-000000000000" {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("held at ten in PreStop", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonWakeLimit {
			t.Fatalf("reason = %q", got)
		}
		rec := readTestRecord(t, home)
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonWakeLimit || rec.Wakes != wakeLimit {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("nine passes", func(t *testing.T) {
		w, home := wakeTestRun(t)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit - 1, WakesSince: &since})
		if ok, why := deliverOnce(t, w); !ok {
			t.Fatalf("refused %s", why)
		}
		if rec := readTestRecord(t, home); rec.Wakes != wakeLimit {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("held at ten in PreDeliver", func(t *testing.T) {
		w, home := wakeTestRun(t)
		snap := wakeTestSnapshot(stoppedWithEntry)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit - 1, WakesSince: &since})
		if err := w.preStop(context.Background(), snap); err != nil {
			t.Fatal(err)
		}
		// Another run's wake lands the tenth between the two reads.
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if got := hookReason(t, w.preDeliver(context.Background(), snap)); got != wakeReasonWakeLimit {
			t.Fatalf("reason = %q", got)
		}
		if w.claimed {
			t.Fatal("the run claimed past the limit")
		}
	})
	t.Run("a person's turn starts it again", func(t *testing.T) {
		w, home := wakeTestRun(t)
		typed := wakeTestNow.Add(-time.Hour)
		w.person = personAt(typed)
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if ok, why := deliverOnce(t, w); !ok {
			t.Fatalf("refused %s", why)
		}
		rec := readTestRecord(t, home)
		if rec.Wakes != 1 || !rec.WakesSince.Equal(typed) {
			t.Fatalf("record = %+v, want 1 wake since the person's turn %v", rec, typed)
		}
	})
	t.Run("a turn older than the count leaves it", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.person = personAt(since.Add(-time.Hour))
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonWakeLimit {
			t.Fatalf("reason = %q", got)
		}
	})
	t.Run("can't tell leaves the count", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.person = func(workerSnapshot, time.Time) activity.Activity {
			return activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonBeyondRead}
		}
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonWakeLimit {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.Wakes != wakeLimit || !rec.WakesSince.Equal(since) {
			t.Fatalf("record = %+v", rec)
		}
	})
}

// A person's turn 14 minutes ago holds the wake until the period ends, in
// PreStop and in PreDeliver; 16 minutes ago sends it; an activity that can't
// tell refuses cant-tell and records nothing.
func TestWakeQuietPeriod(t *testing.T) {
	t.Run("14 minutes", func(t *testing.T) {
		w, home := wakeTestRun(t)
		typed := wakeTestNow.Add(-14 * time.Minute)
		w.person = personAt(typed)
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q", got)
		}
		rec := readTestRecord(t, home)
		if rec.State != wake.StateHeld || rec.Reason != wakeReasonQuietPeriod || rec.QuietUntil == nil || !rec.QuietUntil.Equal(typed.Add(wakeQuietPeriod)) {
			t.Fatalf("record = %+v", rec)
		}
	})
	t.Run("16 minutes", func(t *testing.T) {
		w, _ := wakeTestRun(t)
		w.person = personAt(wakeTestNow.Add(-16 * time.Minute))
		if ok, why := deliverOnce(t, w); !ok {
			t.Fatalf("refused %s", why)
		}
	})
	t.Run("14 minutes at PreDeliver", func(t *testing.T) {
		w, home := wakeTestRun(t)
		snap := wakeTestSnapshot(stoppedWithEntry)
		if err := w.preStop(context.Background(), snap); err != nil {
			t.Fatal(err)
		}
		w.person = personAt(wakeTestNow.Add(-14 * time.Minute))
		if got := hookReason(t, w.preDeliver(context.Background(), snap)); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q", got)
		}
		if w.claimed || readTestRecord(t, home).State != wake.StateHeld {
			t.Fatal("the run claimed inside the quiet period")
		}
	})
	t.Run("can't tell", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.person = func(workerSnapshot, time.Time) activity.Activity {
			return activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
		}
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonCantTell {
			t.Fatalf("reason = %q", got)
		}
		assertNoRecord(t, home)
	})
}

// A wake's own turn isn't a person's, though the SessionStart hook's
// outside-resume entry pairs with the wake's retask entry and the turn reads
// unattributed: ten minutes later it starts no quiet period and the wake
// count goes on from where it was. The same turn with no ledger entry is a
// person's, and holds the wake.
func TestWakeTurnIsNoPersonsTurn(t *testing.T) {
	since := wakeTestNow.Add(-2 * time.Hour)
	woken := wakeTestNow.Add(-10 * time.Minute)
	setup := func(t *testing.T) (stopNoteSession, *wakeRun, string) {
		s := newStopNoteSession(t)
		s.turns(t, wakeTestNow.Add(-3*time.Hour), woken)
		w, home := wakeTestRun(t)
		w.person = wakePersonTurnOf
		writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 3, WakesSince: &since})
		return s, w, home
	}
	t.Run("claimed by the wake", func(t *testing.T) {
		s, w, home := setup(t)
		if err := workspace.AppendSessionLedger(t.Context(), s.root, stopNoteSID, "test", workspace.LedgerKindRetask, woken.Add(-4*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := workspace.AppendOutsideResume(t.Context(), s.root, stopNoteSID, "test", woken.Add(-2*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		c := sessionlist.NewCandidate(s.root, s.snapshot().View.Mapping, s.snapshot().View.Record)
		c.SessionID, c.InstancePath = stopNoteSID, s.inst
		if _, unattributed := sessionlist.LastPersonTurn(c, wakeTestNow); unattributed.State != activity.StateAt || !unattributed.At.Equal(woken) {
			t.Fatalf("unattributed turn = %+v, want the woken one at %v", unattributed, woken)
		}
		if err := w.preStop(t.Context(), s.snapshot()); err != nil {
			t.Fatalf("preStop = %v, want it to pass", err)
		}
		if err := w.preDeliver(t.Context(), s.snapshot()); err != nil {
			t.Fatalf("preDeliver = %v, want it to pass", err)
		}
		if err := w.postCommit(t.Context(), s.snapshot(), retaskResult{Outcome: retaskDelivered}); err != nil {
			t.Fatal(err)
		}
		if rec := readTestRecordAt(t, home); rec.Wakes != 4 || !rec.WakesSince.Equal(since) {
			t.Fatalf("record = %+v, want 4 wakes since %v", rec, since)
		}
	})
	t.Run("in no ledger", func(t *testing.T) {
		s, w, _ := setup(t)
		if got := hookReason(t, w.preStop(t.Context(), s.snapshot())); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q, want %q", got, wakeReasonQuietPeriod)
		}
	})
}

// A valid over mark holds the session unit-over; a mark that doesn't count
// is no mark.
func TestWakeUnitOver(t *testing.T) {
	f := newOverFixture(t)
	snap := workerSnapshot{View: workerView{SessionID: wakeTestSession, InstancePath: f.inst, Root: f.root}, State: stoppedWithEntry}
	now := time.Now()
	if wakeUnitOverOf(snap, now) {
		t.Fatal("an instance with no mark reads over")
	}
	if err := os.MkdirAll(filepath.Join(f.inst, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.markPath(), []byte(`{"schema":"not a mark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if wakeUnitOverOf(snap, now) {
		t.Fatal("a mark that doesn't count reads over")
	}
	if err := os.Remove(f.markPath()); err != nil {
		t.Fatal(err)
	}
	m, err := removal.NewMark(f.inst, removal.WriterOver, "test", []string{wakeTestSession}, nil, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := removal.WriteMark(f.ledger, f.inst, m); err != nil {
		t.Fatal(err)
	}
	if !wakeUnitOverOf(snap, now) {
		t.Fatalf("a valid mark doesn't read over: %+v", removal.ReadMark(f.ledger, f.inst, now, nil))
	}

	w, home := wakeTestRun(t)
	w.unitOver = wakeUnitOverOf
	w.now = func() time.Time { return now }
	w.target.Root = f.root
	if got := hookReason(t, w.preStop(context.Background(), snap)); got != wakeReasonUnitOver {
		t.Fatalf("reason = %q", got)
	}
	if rec := readTestRecordAt(t, home); rec.State != wake.StateHeld || rec.Reason != wakeReasonUnitOver {
		t.Fatalf("record = %+v", rec)
	}
}

// PreStop reads the record, the state, the wait, then unit-over,
// stopped-on-purpose, wake-limit and quiet-period, and the switch last: each
// limit is named beside the switch off, and an earlier limit before a later
// one.
func TestWakeCheckOrder(t *testing.T) {
	// The count began after the quiet-period case's turn, so that turn
	// doesn't start it again and both limits apply.
	since := wakeTestNow.Add(-30 * time.Second)
	type limits struct{ over, purpose, limit, quiet, off bool }
	set := func(t *testing.T, w *wakeRun, home string, l limits) {
		t.Helper()
		if l.over {
			w.unitOver = func(workerSnapshot, time.Time) bool { return true }
		}
		if l.purpose {
			w.standing = func(workerSnapshot, time.Time) standingStop { return standingStop{Word: retaskStoppedOnPurpose} }
		}
		if l.limit {
			writeTestRecord(t, home, wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		}
		if l.quiet {
			w.person = personAt(wakeTestNow.Add(-time.Minute))
		}
		if l.off {
			w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		}
	}
	cases := []struct {
		name string
		l    limits
		want string
	}{
		{"unit-over beside the switch off", limits{over: true, off: true}, wakeReasonUnitOver},
		{"stopped-on-purpose beside the switch off", limits{purpose: true, off: true}, wakeReasonStoppedOnPurpose},
		{"wake-limit beside the switch off", limits{limit: true, off: true}, wakeReasonWakeLimit},
		{"quiet-period beside the switch off", limits{quiet: true, off: true}, wakeReasonQuietPeriod},
		{"the switch off alone", limits{off: true}, wakeReasonSwitchOff},
		{"unit-over before stopped-on-purpose", limits{over: true, purpose: true}, wakeReasonUnitOver},
		{"stopped-on-purpose before wake-limit", limits{purpose: true, limit: true}, wakeReasonStoppedOnPurpose},
		{"wake-limit before quiet-period", limits{limit: true, quiet: true}, wakeReasonWakeLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, home := wakeTestRun(t)
			set(t, w, home, tc.l)
			if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
			if rec := readTestRecord(t, home); rec.State != wake.StateHeld || rec.Reason != tc.want {
				t.Fatalf("record = %+v, want held %s", rec, tc.want)
			}
		})
	}
	all := limits{over: true, purpose: true, limit: true, quiet: true, off: true}
	t.Run("running before every limit", func(t *testing.T) {
		w, home := wakeTestRun(t)
		set(t, w, home, all)
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(liveIdle))); got != wakeReasonRunning {
			t.Fatalf("reason = %q", got)
		}
	})
	t.Run("not-met before every limit", func(t *testing.T) {
		w, home := wakeTestRun(t)
		set(t, w, home, all)
		w.asks = func(observe.Marker) wake.Answer {
			return wake.Answer{Kind: wake.InEffect, WaitID: wakeTestWait, Items: []wake.Item{{Kind: "time", At: "2027-01-01T00:00:00Z"}}}
		}
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonNotMet {
			t.Fatalf("reason = %q", got)
		}
	})
	t.Run("already-woken before every limit", func(t *testing.T) {
		w, home := wakeTestRun(t)
		set(t, w, home, all)
		writeTestRecord(t, home, wake.Record{WaitID: wakeTestWait, State: wake.StateDelivered, Wakes: wakeLimit, WakesSince: &since})
		if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != wakeReasonAlreadyWoken {
			t.Fatalf("reason = %q", got)
		}
		if rec := readTestRecord(t, home); rec.State != wake.StateDelivered {
			t.Fatalf("record = %+v", rec)
		}
	})
}

// A new reason for the same wait replaces the held one and restarts
// held_since; the same reason keeps it. The held line is logged once per
// change.
func TestWakeHoldReasonChange(t *testing.T) {
	ctx := context.Background()
	snap := wakeTestSnapshot(stoppedWithEntry)
	w, home := wakeTestRun(t)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
	_ = w.preStop(ctx, snap)
	first := readTestRecord(t, home)

	later := wakeTestNow.Add(time.Hour)
	w2, _ := wakeTestRun(t)
	w2.home, w2.readSw = home, w.readSw
	w2.now = func() time.Time { return later }
	w2.person = personAt(later.Add(-time.Minute))
	if got := hookReason(t, w2.preStop(ctx, snap)); got != wakeReasonQuietPeriod {
		t.Fatalf("reason = %q", got)
	}
	second := readTestRecord(t, home)
	if second.Reason != wakeReasonQuietPeriod || second.HeldSince.Equal(*first.HeldSince) || !second.HeldSince.Equal(later) {
		t.Fatalf("held since %v (was %v), reason %s; want it restarted at %v", second.HeldSince, first.HeldSince, second.Reason, later)
	}
	w3, _ := wakeTestRun(t)
	w3.home, w3.readSw, w3.person = home, w.readSw, w2.person
	w3.now = func() time.Time { return later.Add(time.Minute) }
	_ = w3.preStop(ctx, snap)
	if third := readTestRecord(t, home); !third.HeldSince.Equal(later) {
		t.Fatalf("the same reason moved held_since to %v", third.HeldSince)
	}
	if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"held:switch-off", "held:quiet-period"}) {
		t.Fatalf("log = %v", got)
	}
}

// Every record the hooks write carries the count started again at a
// person's turn newer than its start: the unit-over and stopped-on-purpose
// holds, read before the turn limits, and the record put back after a wake
// that sent nothing, as much as the held and claimed records.
func TestWakeEveryRecordRestartsTheCountAtAPersonsTurn(t *testing.T) {
	since := wakeTestNow.Add(-2 * time.Hour)
	typed := wakeTestNow.Add(-time.Hour)
	old := wake.Record{WaitID: "w-000000000000", State: wake.StateDelivered, Wakes: 5, WakesSince: &since}
	restarted := func(t *testing.T, rec wake.Record) {
		t.Helper()
		if rec.Wakes != 0 || rec.WakesSince == nil || !rec.WakesSince.Equal(typed) {
			t.Fatalf("record = %+v, want the count started again at the person's turn %v", rec, typed)
		}
	}
	for _, tc := range []struct {
		name   string
		set    func(w *wakeRun)
		reason string
	}{
		{"unit-over", func(w *wakeRun) { w.unitOver = func(workerSnapshot, time.Time) bool { return true } }, wakeReasonUnitOver},
		{"stopped-on-purpose", func(w *wakeRun) {
			w.standing = func(workerSnapshot, time.Time) standingStop { return standingStop{Word: retaskStoppedOnPurpose} }
		}, wakeReasonStoppedOnPurpose},
		{"switch-off", func(w *wakeRun) {
			w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, os.ErrNotExist }
		}, wakeReasonSwitchOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, home := wakeTestRun(t)
			w.person = personAt(typed)
			tc.set(w)
			writeTestRecord(t, home, old)
			if got := hookReason(t, w.preStop(context.Background(), wakeTestSnapshot(stoppedWithEntry))); got != tc.reason {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
			restarted(t, readTestRecord(t, home))
		})
	}
	t.Run("put back after nothing was sent", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.person = personAt(typed)
		writeTestRecord(t, home, old)
		snap := wakeTestSnapshot(stoppedWithEntry)
		if err := w.preDeliver(context.Background(), snap); err != nil {
			t.Fatal(err)
		}
		if err := w.postCommit(context.Background(), snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
			t.Fatal(err)
		}
		rec := readTestRecord(t, home)
		if rec.WaitID != old.WaitID || rec.State != wake.StateDelivered {
			t.Fatalf("record = %+v, want the prior record back", rec)
		}
		restarted(t, rec)
	})
}

// A send slot is taken at the end of PreDeliver, without waiting: a run that
// finds none left claims nothing, logs one deferred pass-full line and is
// refused pass-full; a run that finds an earlier wake unsettled is refused
// inside the pass, writing no record and no log line and leaving its place
// unresolved; a forced run takes out of order; a held run takes none; a run
// that sends nothing hands its slot back.
func TestWakeSendSlots(t *testing.T) {
	ctx := context.Background()
	snap := wakeTestSnapshot(stoppedWithEntry)
	t.Run("none left", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.slots = &wakeSlots{}
		if got := hookReason(t, w.preDeliver(ctx, snap)); got != wakeReasonPassFull {
			t.Fatalf("reason = %q", got)
		}
		if w.claimed {
			t.Fatal("the run claimed with no slot")
		}
		assertNoRecord(t, home)
		_ = w.preDeliver(ctx, snap)
		if got := logEvents(t, home); !reflect.DeepEqual(got, []string{"deferred:pass-full"}) {
			t.Fatalf("log = %v", got)
		}
	})
	t.Run("an earlier wake unsettled", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.slots, w.slotIndex = &wakeSlots{left: 1}, 1
		start := time.Now()
		err := w.preDeliver(ctx, snap)
		if !errors.Is(err, errWakeSlotNotYet) || !w.slotNotYet {
			t.Fatalf("err = %v, not yet %v; want the slot refusal", err, w.slotNotYet)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("PreDeliver waited %v under the lock", d)
		}
		var hr *retaskHookRefusal
		if errors.As(err, &hr) {
			t.Fatalf("the slot refusal carries reason word %q", hr.Reason)
		}
		if w.claimed || w.slots.left != 1 {
			t.Fatalf("claimed %v with %d slots left; want nothing taken", w.claimed, w.slots.left)
		}
		assertNoRecord(t, home)
		if got := logEvents(t, home); len(got) != 0 {
			t.Fatalf("log = %v, want nothing", got)
		}
		if got := w.slots.tryTake(0, false); got != slotGot {
			t.Fatalf("index 0 after the refusal: %v; want index 1's place left unresolved, so 0 takes", got)
		}
	})
	t.Run("forced takes out of order", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.slots, w.slotIndex, w.slotForce = &wakeSlots{left: 1}, 1, true
		if err := w.preDeliver(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if !w.claimed || w.slots.left != 0 {
			t.Fatalf("claimed %v with %d slots left; want the slot taken", w.claimed, w.slots.left)
		}
		if rec := readTestRecord(t, home); rec.State != wake.StateClaimed {
			t.Fatalf("record = %+v, want claimed", rec)
		}
	})
	t.Run("a hold takes none", func(t *testing.T) {
		w, _ := wakeTestRun(t)
		w.slots = &wakeSlots{left: 1}
		w.person = personAt(wakeTestNow.Add(-time.Minute))
		if got := hookReason(t, w.preDeliver(ctx, snap)); got != wakeReasonQuietPeriod {
			t.Fatalf("reason = %q", got)
		}
		if w.slots.left != 1 {
			t.Fatalf("%d slots left, want the one", w.slots.left)
		}
	})
	t.Run("nothing sent hands it back", func(t *testing.T) {
		w, _ := wakeTestRun(t)
		w.slots = &wakeSlots{left: 1}
		if err := w.preDeliver(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if w.slots.left != 0 {
			t.Fatalf("%d slots left after the claim, want 0", w.slots.left)
		}
		if err := w.postCommit(ctx, snap, retaskResult{Outcome: retaskRefused, State: retaskBusy}); err != nil {
			t.Fatal(err)
		}
		if w.slots.left != 1 {
			t.Fatalf("%d slots left after nothing was sent, want 1", w.slots.left)
		}
	})
}
