package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The kept-up hold: a live session whose turn is over and that only a
// background shell or Monitor keeps up is held kept-up, never stopped, and
// marked kept-up-overdue once the hold has stood for the same wait for
// wakeRunningOverdue.

// keptUpRunAt runs settleKeptUp for a session refused busy against home at
// now, with the kept-up read answering keptUp, and returns the reason it held.
func keptUpRunAt(t *testing.T, home string, now time.Time, keptUp bool) string {
	t.Helper()
	w, _ := wakeTestRun(t)
	w.home = home
	w.now = func() time.Time { return now }
	stubKeptUp(t, keptUp)
	stubFreeLock(t)
	return w.settleKeptUp(context.Background(), wakeTestSnapshot(liveIdle).View, retaskBusy)
}

func stubKeptUp(t *testing.T, keptUp bool) {
	t.Helper()
	old := wakeKeptUpRead
	wakeKeptUpRead = func(context.Context, workerView) bool { return keptUp }
	t.Cleanup(func() { wakeKeptUpRead = old })
}

func stubFreeLock(t *testing.T) {
	t.Helper()
	old := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) { return func() {}, nil }
	t.Cleanup(func() { instancelock.TryFunc = old })
}

// A kept-up session with a met item is held kept-up with the wait and its
// met items; it is held from then, and overdue from six minutes on, keeping
// the time the hold began.
func TestWakeKeptUpHoldThenOverdue(t *testing.T) {
	_, home := wakeTestRun(t)
	start := time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC)
	if got := keptUpRunAt(t, home, start, true); got != wakeReasonKeptUp {
		t.Fatalf("reason = %q, want kept-up", got)
	}
	rec := readTestRecord(t, home)
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonKeptUp || rec.WaitID != wakeTestWait || len(rec.Met) != 1 || rec.HeldSince == nil {
		t.Fatalf("record = %+v, want held kept-up for the wait", rec)
	}
	if got := keptUpRunAt(t, home, start.Add(5*time.Minute), true); got != wakeReasonKeptUp {
		t.Fatalf("reason at five minutes = %q, want kept-up", got)
	}
	if got := keptUpRunAt(t, home, start.Add(7*time.Minute), true); got != wakeReasonKeptUpOverdue {
		t.Fatalf("reason at seven minutes = %q, want kept-up-overdue", got)
	}
	rec = readTestRecord(t, home)
	if rec.Reason != wakeReasonKeptUpOverdue || !rec.HeldSince.Equal(start) {
		t.Fatalf("record = %+v, want overdue since %s", rec, start)
	}
	if got := keptUpRunAt(t, home, start.Add(9*time.Minute), true); got != wakeReasonKeptUpOverdue {
		t.Fatalf("reason on a later pass = %q, want it to stay overdue", got)
	}
}

// A session the read doesn't find kept up, a refusal other than busy or
// state-unknown, a held lock or a wait no longer met holds nothing.
func TestWakeKeptUpHoldsOnlyWhatItShould(t *testing.T) {
	t.Run("not kept up", func(t *testing.T) {
		_, home := wakeTestRun(t)
		if got := keptUpRunAt(t, home, wakeTestNow, false); got != "" {
			t.Fatalf("reason = %q, want none", got)
		}
		assertNoRecord(t, home)
	})
	t.Run("another refusal", func(t *testing.T) {
		w, home := wakeTestRun(t)
		stubKeptUp(t, true)
		stubFreeLock(t)
		if got := w.settleKeptUp(context.Background(), wakeTestSnapshot(liveIdle).View, retaskConcurrency); got != "" {
			t.Fatalf("reason = %q, want none", got)
		}
		assertNoRecord(t, home)
	})
	t.Run("lock held", func(t *testing.T) {
		w, home := wakeTestRun(t)
		stubKeptUp(t, true)
		old := instancelock.TryFunc
		instancelock.TryFunc = func(string, string) (func(), error) { return nil, workspace.ErrLockHeld }
		t.Cleanup(func() { instancelock.TryFunc = old })
		if got := w.settleKeptUp(context.Background(), wakeTestSnapshot(liveIdle).View, retaskBusy); got != "" {
			t.Fatalf("reason = %q, want none", got)
		}
		assertNoRecord(t, home)
	})
	t.Run("a review", func(t *testing.T) {
		w, home := wakeTestRun(t)
		w.review = &reviewFollowup{}
		stubKeptUp(t, true)
		stubFreeLock(t)
		if got := w.settleKeptUp(context.Background(), wakeTestSnapshot(liveIdle).View, retaskBusy); got != "" {
			t.Fatalf("reason = %q, want none", got)
		}
		assertNoRecord(t, home)
	})
}

// The pass holds a session refused busy that reads kept up, and with the
// switch on alerts a person once the hold is overdue.
func TestWakePassHoldsAKeptUpSession(t *testing.T) {
	f := newAlertPassFixture(t)
	f.refusal = errors.New("the session is busy")
	f.refusalState = retaskBusy
	f.keptUp = true
	f.run(t)
	if rec := f.record(t); rec.State != wake.StateHeld || rec.Reason != wakeReasonKeptUp {
		t.Fatalf("record = %+v, want held kept-up", rec)
	}
	if f.sent != 0 {
		t.Fatalf("%d turns sent", f.sent)
	}
}

// keptUpObserved requires a turn that is over and every in-flight kind a
// background shell or Monitor.
func TestKeptUpObserved(t *testing.T) {
	good := func() (workerObservation, sessionlist.JobState) {
		obs := workerObservation{Listed: true, ShortIDMatches: true, LiveProcess: true, JobStateKind: jobStateReadable}
		obs.Row.Status = "busy"
		obs.JobActivity.Readable = true
		obs.JobActivity.Tempo = "idle"
		js := sessionlist.JobState{InFlight: jobstate.InFlight{Tasks: 1, Kinds: []string{"local_bash"}, NothingQueued: true}}
		return obs, js
	}
	type ob = workerObservation
	type st = sessionlist.JobState
	cases := map[string]struct {
		edit func(*ob, *st)
		want bool
	}{
		"background shell":  {func(*ob, *st) {}, true},
		"monitor":           {func(_ *ob, js *st) { js.InFlight.Kinds = []string{"monitor"} }, true},
		"shell and monitor": {func(_ *ob, js *st) { js.InFlight.Tasks, js.InFlight.Kinds = 2, []string{"local_bash", "monitor"} }, true},
		"shell status":      {func(o *ob, _ *st) { o.Row.Status = "shell" }, true},
		"idle status":       {func(o *ob, _ *st) { o.Row.Status = "idle" }, false},
		"active tempo":      {func(o *ob, _ *st) { o.JobActivity.Tempo = "active" }, false},
		"a subagent too":    {func(_ *ob, js *st) { js.InFlight.Kinds = []string{"local_bash", "local_agent"} }, false},
		"no tasks":          {func(_ *ob, js *st) { js.InFlight.Tasks = 0 }, false},
		"no kinds":          {func(_ *ob, js *st) { js.InFlight.Kinds = nil }, false},
		"queued":            {func(_ *ob, js *st) { js.InFlight.NothingQueued = false }, false},
		"awaiting input":    {func(o *ob, _ *st) { o.JobActivity.AwaitingInput = true }, false},
		"asked":             {func(o *ob, _ *st) { o.JobActivity.Asked = true }, false},
		"job stopped":       {func(o *ob, _ *st) { o.JobStopped = true }, false},
		"job unreadable":    {func(o *ob, _ *st) { o.JobStateKind = jobStateUnreadable }, false},
		"no live process":   {func(o *ob, _ *st) { o.LiveProcess = false }, false},
		"shared short id":   {func(o *ob, _ *st) { o.SharedShortID = true }, false},
		"not listed":        {func(o *ob, _ *st) { o.Listed = false }, false},
		"short id mismatch": {func(o *ob, _ *st) { o.ShortIDMatches = false }, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obs, js := good()
			tc.edit(&obs, &js)
			if got := keptUpObserved(obs, js); got != tc.want {
				t.Fatalf("keptUpObserved = %v, want %v", got, tc.want)
			}
		})
	}
}
