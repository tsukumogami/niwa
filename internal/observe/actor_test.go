package observe

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// fakeUnstick stands in for package cli's acting function: it records each
// request and answers with answer.
type fakeUnstick struct {
	mu     sync.Mutex
	reqs   []UnstickRequest
	answer func(UnstickRequest) UnstickResult
}

func (f *fakeUnstick) unstick(_ context.Context, m Marker, req UnstickRequest) UnstickResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	return f.answer(req)
}

func (f *fakeUnstick) requests() []UnstickRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]UnstickRequest(nil), f.reqs...)
}

// actHarness is an armed host watching sessA, on a sandbox request since an
// hour before the first pass, with a transcript whose last turn is turn and
// a daemon log that says the session was killed, for when its row stops.
type actHarness struct {
	home       string
	w          *Watcher
	r          *fakeReader
	f          *fakeUnstick
	transcript string
}

func newActHarness(t *testing.T, answer func(UnstickRequest) UnstickResult, ledger func(Marker, time.Time, time.Time) (bool, bool)) *actHarness {
	t.Helper()
	home := testHome(t, sessA)
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, armAt); err != nil {
		t.Fatal(err)
	}
	seedDialog(t, home, armAt, nil)
	dir := t.TempDir()
	transcript := filepath.Join(dir, "t.jsonl")
	writeTurn(t, transcript, "turn-1")
	log := filepath.Join(dir, "daemon.log")
	if err := os.WriteFile(log, []byte("[2026-12-07T12:00:00.000Z] [bg] bg settled aaaaaaaa (killed)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &actHarness{home: home, transcript: transcript, f: &fakeUnstick{answer: answer}}
	h.r = &fakeReader{listing: runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}}
	if ledger == nil {
		ledger = func(Marker, time.Time, time.Time) (bool, bool) { return true, true }
	}
	h.w = NewWatcher(Config{
		Home: home, Reader: h.r, PID: 77, Now: (&fakeClock{t: armAt}).now,
		Facts:      func(Marker, time.Time) SessionFacts { return readFacts() },
		Transcript: func(Marker) string { return transcript },
		DaemonLog:  log,
		Trees: func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet}}
		},
		Unstick:      h.f.unstick,
		WakeLedgered: ledger,
	}, "v")
	return h
}

// writeTurn writes a transcript whose last main-chain turn has uuid id.
func writeTurn(t *testing.T, path, id string) {
	t.Helper()
	body := `{"type":"user","uuid":"u-0","message":{}}` + "\n" + `{"type":"assistant","uuid":"` + id + `","message":{"stop_reason":"tool_use"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stop turns sessA's row into a stopped one.
func (h *actHarness) stop() {
	h.r.listing = runner.Listing{Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, State: "stopped"}}}
}

// waitAct waits for the actor to have an outcome ready.
func (h *actHarness) waitAct(t *testing.T) {
	t.Helper()
	select {
	case <-h.w.actor.readyChan():
	case <-time.After(5 * time.Second):
		t.Fatal("the act never finished")
	}
}

func (h *actHarness) state(t *testing.T) UnstickState {
	t.Helper()
	st, err := ReadUnstickState(h.home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// lineWithOutcome is the decision line carrying an act's outcome.
func lineWithOutcome(t *testing.T, home string) map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range decisionLines(t, home, sessA) {
		if _, ok := l["outcome"]; ok {
			out = append(out, l)
		}
	}
	if len(out) != 1 {
		t.Fatalf("decision lines with an outcome = %v, want one", out)
	}
	return out[0]
}

func delivered(UnstickRequest) UnstickResult {
	return UnstickResult{State: OutcomeDelivered, Stopped: true, Sent: true}
}

func TestAnArmedHostActsAndRecordsTheOutcome(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	pass(t, h.w)
	if got := decisionLines(t, h.home, sessA); len(got) != 0 {
		t.Fatalf("a started act wrote a line: %v", got)
	}
	if st := h.state(t); st.InFlight.IsZero() {
		t.Fatalf("a started act left no in_flight: %+v", st)
	}
	h.waitAct(t)
	pass(t, h.w)

	reqs := h.f.requests()
	if len(reqs) != 1 || reqs[0].Class != ClassPermissionPrompt || reqs[0].Finish {
		t.Fatalf("requests = %+v", reqs)
	}
	l := lineWithOutcome(t, h.home)
	if l["decision"] != string(DecisionAct) || l["reason"] != string(WhyNobodyThere) || l["outcome"] != OutcomeDelivered || l["attempts"] != 1.0 {
		t.Fatalf("outcome line = %v", l)
	}
	st := h.state(t)
	if st.Attempts != 1 || len(st.Wakes) != 1 || !st.InFlight.IsZero() || st.PendingWake != nil || st.LastAttempt.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	if !isArmed(h.home) {
		t.Fatal("a ledgered wake disarmed the host")
	}
}

func TestARefusedActIsRecordedWithItsWord(t *testing.T) {
	for _, c := range []struct {
		res      UnstickResult
		decision Decision
		reason   DecisionReason
	}{
		{UnstickResult{State: string(WhyPersonActive), Reason: string(WhyPersonActive)}, DecisionLeave, WhyPersonActive},
		{UnstickResult{State: string(WhyInteractive), Reason: string(WhyInteractive)}, DecisionLeave, WhyInteractive},
		{UnstickResult{State: string(WhyModeUnreadable), Reason: string(WhyModeUnreadable)}, DecisionCantTell, WhyModeUnreadable},
		{UnstickResult{State: OutcomeHeldForPerson}, DecisionLeave, WhyHeld},
		{UnstickResult{State: "stop-failed"}, DecisionCantTell, "stop-failed"},
	} {
		t.Run(string(c.reason), func(t *testing.T) {
			h := newActHarness(t, func(UnstickRequest) UnstickResult { return c.res }, nil)
			pass(t, h.w)
			h.waitAct(t)
			pass(t, h.w)
			l := lineWithOutcome(t, h.home)
			if l["decision"] != string(c.decision) || l["reason"] != string(c.reason) || l["attempts"] != 0.0 {
				t.Fatalf("outcome line = %v", l)
			}
			if st := h.state(t); st.Attempts != 0 || len(st.Wakes) != 0 || st.PendingWake != nil {
				t.Fatalf("a refused act moved the state: %+v", st)
			}
		})
	}
}

func TestAStopWithoutAWakeOwesOneAndALaterPassFinishesIt(t *testing.T) {
	stoppedAt := armAt.Add(90 * time.Second)
	h := newActHarness(t, func(req UnstickRequest) UnstickResult {
		if req.Finish {
			return UnstickResult{State: OutcomeDelivered, Sent: true}
		}
		return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: stoppedAt, TurnID: "turn-1"}
	}, nil)
	pass(t, h.w)
	h.waitAct(t)
	h.stop()
	pass(t, h.w)
	if st := h.state(t); st.PendingWake == nil || st.InFlight.IsZero() {
		t.Fatalf("while the wake runs the state = %+v", st)
	}
	h.waitAct(t)

	reqs := h.f.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v, want the act and the wake it owed", reqs)
	}
	if r := reqs[1]; !r.Finish || r.TurnID != "turn-1" || !r.StoppedAt.Equal(stoppedAt) || r.Class != ClassPermissionPrompt {
		t.Fatalf("finishing request = %+v", r)
	}
	pass(t, h.w)
	st := h.state(t)
	if st.PendingWake != nil || st.Attempts != 1 || len(st.Wakes) != 1 {
		t.Fatalf("after the wake the state = %+v", st)
	}
}

func TestAWakeSentButUnconfirmedOwesNoOther(t *testing.T) {
	h := newActHarness(t, func(UnstickRequest) UnstickResult {
		return UnstickResult{State: "wake-unconfirmed", Stopped: true, StoppedAt: armAt, TurnID: "turn-1", Sent: true}
	}, nil)
	pass(t, h.w)
	h.waitAct(t)
	h.stop()
	pass(t, h.w)
	if reqs := h.f.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %+v, want no second wake", reqs)
	}
	l := lineWithOutcome(t, h.home)
	if l["decision"] != string(DecisionCantTell) || l["reason"] != "wake-unconfirmed" {
		t.Fatalf("outcome line = %v", l)
	}
	if st := h.state(t); st.PendingWake != nil || len(st.Wakes) != 1 {
		t.Fatalf("state = %+v", st)
	}
}

func TestAPendingWakeIsDroppedOnceStale(t *testing.T) {
	for name, c := range map[string]struct {
		pw      PendingWake
		stopped bool
	}{
		"running again": {PendingWake{StoppedAt: armAt, TurnID: "turn-1", Class: ClassPermissionPrompt}, false},
		"no turn id":    {PendingWake{StoppedAt: armAt, Class: ClassPermissionPrompt}, true},
		"a day old":     {PendingWake{StoppedAt: armAt.Add(-PendingWakeMaxAge), TurnID: "turn-1", Class: ClassPermissionPrompt}, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			pw := c.pw
			if err := WriteUnstickState(h.home, sessA, UnstickState{Class: ClassPermissionPrompt, FirstSeen: armAt.Add(-time.Hour), PendingWake: &pw, Updated: armAt}); err != nil {
				t.Fatal(err)
			}
			if c.stopped {
				h.stop()
			}
			pass(t, h.w)
			var stale int
			for _, l := range decisionLines(t, h.home, sessA) {
				if l["reason"] == string(WhyWakeStale) && l["decision"] == string(DecisionCantTell) {
					stale++
				}
			}
			if stale != 1 {
				t.Fatalf("decision lines = %v, want one wake-stale", decisionLines(t, h.home, sessA))
			}
			for _, r := range h.f.requests() {
				if r.Finish {
					t.Fatalf("a stale wake was finished: %+v", r)
				}
			}
			if st, err := ReadUnstickState(h.home, sessA); err == nil && st.PendingWake != nil {
				t.Fatalf("the stale wake was kept: %+v", st)
			}
		})
	}
}

func TestARestartFindsTheActItLost(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		h := newActHarness(t, delivered, nil)
		if err := WriteUnstickState(h.home, sessA, UnstickState{Class: ClassPermissionPrompt, FirstSeen: armAt.Add(-time.Hour), InFlight: armAt, Updated: armAt}); err != nil {
			t.Fatal(err)
		}
		pass(t, h.w)
		lines := decisionLines(t, h.home, sessA)
		if len(lines) == 0 || lines[0]["decision"] != string(DecisionCantTell) || lines[0]["reason"] != string(WhyOutcomeLost) {
			t.Fatalf("decision lines = %v", lines)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		h := newActHarness(t, delivered, nil)
		if err := WriteUnstickState(h.home, sessA, UnstickState{Class: ClassPermissionPrompt, FirstSeen: armAt.Add(-time.Hour), InFlight: armAt, Updated: armAt}); err != nil {
			t.Fatal(err)
		}
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		reqs := h.f.requests()
		if len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "turn-1" || !reqs[0].StoppedAt.Equal(armAt) {
			t.Fatalf("requests = %+v, want the owed wake finished", reqs)
		}
	})
}

func TestADeliveredWakeTheLedgerDoesntShowDisarms(t *testing.T) {
	var asked [2]time.Time
	h := newActHarness(t, delivered, func(_ Marker, from, to time.Time) (bool, bool) {
		asked = [2]time.Time{from, to}
		return false, true
	})
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	if asked[0].IsZero() || asked[1].Before(asked[0]) {
		t.Fatalf("the ledger was asked about %v", asked)
	}
	got := disarmedLines(t, h.home)
	if len(got) != 1 || got[0]["condition"] != ConditionLedgerMissing {
		t.Fatalf("disarmed lines = %v", got)
	}
	if isArmed(h.home) {
		t.Fatal("the host is still armed")
	}
	// The next dialog the host would act on gets would-act.
	if err := RemoveUnstickState(h.home, sessA); err != nil {
		t.Fatal(err)
	}
	seedDialog(t, h.home, armAt, nil)
	pass(t, h.w)
	lines := decisionLines(t, h.home, sessA)
	if l := lines[len(lines)-1]; l["decision"] != string(DecisionWouldAct) {
		t.Fatalf("after the disarm: %v", l)
	}
	if reqs := h.f.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %+v, want no act after the disarm", reqs)
	}
}

func TestADisarmedHostNeverCallsTheActingFunction(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	if err := Disarm(h.home); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if h.w.actor != nil || len(h.f.requests()) != 0 {
		t.Fatal("a disarmed host acted")
	}
	if l := decisionLines(t, h.home, sessA); len(l) != 1 || l[0]["decision"] != string(DecisionWouldAct) {
		t.Fatalf("decision lines = %v", l)
	}
}

// A ledger-missing disarm that can't remove the marker keeps acting off,
// pass after pass, and removes the marker once it can.
func TestALedgerMissingDisarmThatFailsKeepsActingOff(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes the marker whatever the directory's mode")
	}
	h := newActHarness(t, delivered, func(Marker, time.Time, time.Time) (bool, bool) { return false, true })
	pass(t, h.w)
	h.waitAct(t)
	dir := filepath.Dir(ArmedPath(h.home))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	pass(t, h.w)
	if !isArmed(h.home) || len(disarmedLines(t, h.home)) != 0 {
		t.Fatal("the marker was removed through a read-only directory")
	}
	if h.w.stillArmed() {
		t.Fatal("an act may go ahead after a ledger-missing wake")
	}
	// A new dialog on the still-armed marker isn't acted on.
	if err := RemoveUnstickState(h.home, sessA); err != nil {
		t.Fatal(err)
	}
	seedDialog(t, h.home, armAt, nil)
	pass(t, h.w)
	lines := decisionLines(t, h.home, sessA)
	if l := lines[len(lines)-1]; l["decision"] != string(DecisionWouldAct) {
		t.Fatalf("while the disarm is owed: %v", l)
	}
	if reqs := h.f.requests(); len(reqs) != 1 {
		t.Fatalf("requests = %+v, want no act while the disarm is owed", reqs)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if got := disarmedLines(t, h.home); isArmed(h.home) || len(got) != 1 || got[0]["condition"] != ConditionLedgerMissing {
		t.Fatalf("after the directory is writable again: armed=%v, disarmed lines %v", isArmed(h.home), got)
	}
}

// An act queued while the host was armed and taken after it was disarmed
// never reaches the acting function: it ends as a disarmed refusal.
func TestAQueuedActOnADisarmedHostNeverRuns(t *testing.T) {
	called := false
	a := startActor(context.Background(), func(context.Context, Marker, UnstickRequest) UnstickResult {
		called = true
		return UnstickResult{State: OutcomeDelivered, Sent: true}
	}, time.Now)
	for _, req := range []UnstickRequest{
		{Class: ClassPermissionPrompt, StillArmed: func() bool { return false }},
		{Class: ClassPermissionPrompt},
	} {
		a.enqueue(Marker{SessionID: sessA}, req, armAt)
		select {
		case <-a.readyChan():
		case <-time.After(5 * time.Second):
			t.Fatal("the act never finished")
		}
		out := a.drain()
		if called || len(out) != 1 || out[0].res.Reason != string(WhyDisarmed) || out[0].res.Stopped || out[0].res.Sent {
			t.Fatalf("called=%v outcomes=%+v, want one disarmed refusal and no call", called, out)
		}
	}
}

// The check an act carries follows the host: on while the last pass could
// act and the marker reads armed, off once the marker is gone.
func TestStillArmedFollowsTheMarker(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	if h.w.stillArmed() {
		t.Fatal("armed before any pass decided the host could act")
	}
	pass(t, h.w)
	h.waitAct(t)
	if !h.w.stillArmed() {
		t.Fatal("not armed on an armed host")
	}
	if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Armed() {
		t.Fatalf("the act's request carries no armed check: %+v", reqs)
	}
	if err := Disarm(h.home); err != nil {
		t.Fatal(err)
	}
	if h.w.stillArmed() {
		t.Fatal("still armed after niwa observe disarm")
	}
}
