package observe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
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

// An act a workspace answer refused records the answer's question, command
// and reason on its line, with every answer its hooks consulted.
func TestAnActAWorkspaceAnswerRefusedNamesTheAnswer(t *testing.T) {
	for _, c := range []struct {
		reason   DecisionReason
		decision Decision
	}{
		{WhyWorkspaceHeld, DecisionLeave},
		{WhyAnswerFailed, DecisionCantTell},
		{WhyNeedsUnreadable, DecisionCantTell},
		{WhyCaseChanged, DecisionCantTell},
		{WhyBlockingNeed, DecisionLeave},
		{WhyHoldUnreadable, DecisionCantTell},
		{WhyAnswerUnreadable, DecisionCantTell},
	} {
		t.Run(string(c.reason), func(t *testing.T) {
			res := UnstickResult{State: string(c.reason), Reason: string(c.reason), Question: QuestionLeaveStanding, Command: "./hold.sh",
				Detail: "engine says wait", Answers: []string{"leave-standing=go", "leave-standing=leave"}}
			h := newActHarness(t, func(UnstickRequest) UnstickResult { return res }, nil)
			pass(t, h.w)
			h.waitAct(t)
			pass(t, h.w)
			l := lineWithOutcome(t, h.home)
			if l["decision"] != string(c.decision) || l["reason"] != string(c.reason) || l["question"] != QuestionLeaveStanding ||
				l["command"] != "./hold.sh" || l["detail"] != "engine says wait" || fmt.Sprint(l["answers"]) != "[leave-standing=go leave-standing=leave]" {
				t.Fatalf("outcome line = %v", l)
			}
			if st := h.state(t); st.Attempts != 0 || st.AnswerHold != nil {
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

// A wake the session is owed stays owed while another program has the session
// open: the refusal neither spends nor drops it, and a later pass sends it
// once the program closed the session.
func TestAnOwedWakeIsKeptWhileTheSessionIsOpenElsewhere(t *testing.T) {
	stoppedAt := armAt.Add(90 * time.Second)
	var closed atomic.Bool
	h := newActHarness(t, func(req UnstickRequest) UnstickResult {
		switch {
		case !req.Finish:
			return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: stoppedAt, TurnID: "turn-1"}
		case !closed.Load():
			return UnstickResult{State: "open-elsewhere"}
		}
		return UnstickResult{State: OutcomeDelivered, Sent: true}
	}, nil)
	pass(t, h.w)
	h.waitAct(t)
	h.stop()

	pass(t, h.w)
	h.waitAct(t)
	closed.Store(true)
	pass(t, h.w)
	st := h.state(t)
	if st.PendingWake == nil || st.PendingWake.TurnID != "turn-1" || !st.PendingWake.StoppedAt.Equal(stoppedAt) || len(st.Wakes) != 0 {
		t.Fatalf("after the refusal the state = %+v, want the same wake owed and none counted", st)
	}
	var refused int
	for _, l := range decisionLines(t, h.home, sessA) {
		if l["reason"] == "open-elsewhere" && l["decision"] == string(DecisionCantTell) {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d cant-tell lines carry open-elsewhere, want 1: %v", refused, decisionLines(t, h.home, sessA))
	}

	// The refused wake waits RefusedWait before it is tried again.
	h.w.cfg.Now = (&fakeClock{t: armAt.Add(time.Hour)}).now
	pass(t, h.w)
	h.waitAct(t)
	pass(t, h.w)
	if st := h.state(t); st.PendingWake != nil || len(st.Wakes) != 1 {
		t.Fatalf("once the session was closed the state = %+v, want the wake sent", st)
	}
	if reqs := h.f.requests(); len(reqs) != 3 || !reqs[1].Finish || !reqs[2].Finish {
		t.Fatalf("requests = %+v, want the act and two tries at the wake it owed", reqs)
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

// A wake owed after a stop runs the table again before it is sent: an
// unattributed turn in the last 30 minutes leaves the session, and one whose
// time can't be read is cant-tell. Either way no wake is sent and the owed
// wake is kept for a later pass.
func TestAPendingWakeWaitsOnAnUnattributedTurn(t *testing.T) {
	for name, c := range map[string]struct {
		edit     func(f *SessionFacts, now time.Time)
		decision Decision
		reason   DecisionReason
	}{
		"recent": {func(f *SessionFacts, now time.Time) { f.LastUnattributedActivity.Value = now.Add(-time.Minute) },
			DecisionLeave, WhyUnattributedActive},
		"unreadable": {func(f *SessionFacts, _ time.Time) { f.LastUnattributedActivity.OK = false },
			DecisionCantTell, WhyUnattributedUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			h.w.cfg.Facts = func(_ Marker, now time.Time) SessionFacts {
				f := readFacts()
				c.edit(&f, now)
				return f
			}
			pw := PendingWake{StoppedAt: armAt.Add(-time.Minute), TurnID: "turn-1", Class: ClassPermissionPrompt}
			if err := WriteUnstickState(h.home, sessA, UnstickState{PendingWake: &pw, Updated: armAt}); err != nil {
				t.Fatal(err)
			}
			h.stop()
			pass(t, h.w)
			if reqs := h.f.requests(); len(reqs) != 0 {
				t.Fatalf("requests = %+v, want no wake sent", reqs)
			}
			lines := decisionLines(t, h.home, sessA)
			if len(lines) != 1 || lines[0]["decision"] != string(c.decision) || lines[0]["reason"] != string(c.reason) {
				t.Fatalf("decision lines = %v, want one %s %s", lines, c.decision, c.reason)
			}
			if st := h.state(t); st.PendingWake == nil || st.PendingWake.TurnID != "turn-1" {
				t.Fatalf("state = %+v, want the owed wake kept", st)
			}
		})
	}
}

// A stop can be the last thing that wrote a session's transcript, and so move
// the latest time an entry niwa can't place may be from. The wake is then
// refused as somebody's possible turn: it stays owed, is asked for again only
// once PersonWindow is over, and is sent once.
func TestAWakeRefusedForTheStopsOwnWriteGoesOutOnce(t *testing.T) {
	var clock *fakeClock
	var stoppedAt time.Time
	var finished []time.Time
	h := newActHarness(t, func(req UnstickRequest) UnstickResult {
		now := clock.now()
		if req.Finish {
			finished = append(finished, now)
			return UnstickResult{State: OutcomeDelivered, Sent: true}
		}
		stoppedAt = now
		why := string(WhyUnattributedActive)
		return UnstickResult{State: why, Reason: why, Stopped: true, StoppedAt: now, TurnID: "turn-1"}
	}, nil)
	clock = &fakeClock{t: armAt}
	h.w.cfg.Now = clock.now
	h.w.cfg.Facts = func(Marker, time.Time) SessionFacts {
		f := readFacts()
		f.LastUnattributedActivity.Value = stoppedAt
		return f
	}
	pass(t, h.w)
	h.waitAct(t)
	h.stop()
	pass(t, h.w)
	if st := h.state(t); st.PendingWake == nil || st.PendingWake.TurnID != "turn-1" {
		t.Fatalf("after the stop the state = %+v, want its wake owed", st)
	}
	for clock.t.Before(stoppedAt.Add(PersonWindow + 2*RefusedWait)) {
		pass(t, h.w)
		if !h.state(t).InFlight.IsZero() {
			h.waitAct(t)
		}
	}
	if len(finished) != 1 {
		t.Fatalf("the wake was asked for %d times, want once: %v", len(finished), finished)
	}
	if after := finished[0].Sub(stoppedAt); after < PersonWindow || after > PersonWindow+5*time.Minute {
		t.Fatalf("the wake went out %v after the stop, want about %v", after, PersonWindow)
	}
	if st := h.state(t); st.PendingWake != nil || st.Attempts != 1 || len(st.Wakes) != 1 {
		t.Fatalf("state = %+v, want one attempt and one wake", st)
	}
	for _, l := range decisionLines(t, h.home, sessA) {
		if l["reason"] == string(WhyWakeStale) {
			t.Fatalf("the wake went stale: %v", l)
		}
	}
}

// A finishing wake keeps the held rule even where a needs read is configured,
// the same rule the act's re-check before the wake and retask's hold check
// apply: a held session on a question dialog the stop ended is left held and
// sent no wake, and one not held is woken.
func TestAFinishingWakeKeepsTheHeldRuleWithNeedsConnected(t *testing.T) {
	for name, c := range map[string]struct {
		held     bool
		decision Decision
		reason   DecisionReason
		wakes    int
	}{
		"held":     {true, DecisionLeave, WhyHeld, 0},
		"not held": {false, "", "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			h.w.cfg.NeedsConnected = func(Marker) bool { return true }
			h.w.cfg.Facts = func(Marker, time.Time) SessionFacts {
				f := readFacts()
				f.Wait = Fact[bool]{Value: c.held, OK: true}
				return f
			}
			pw := PendingWake{StoppedAt: armAt.Add(-time.Minute), TurnID: "turn-1", Class: ClassQuestionDialog}
			if err := WriteUnstickState(h.home, sessA, UnstickState{PendingWake: &pw, Updated: armAt}); err != nil {
				t.Fatal(err)
			}
			h.stop()
			pass(t, h.w)
			if c.wakes == 1 {
				h.waitAct(t)
			}
			reqs := h.f.requests()
			if len(reqs) != c.wakes {
				t.Fatalf("requests = %+v, want %d", reqs, c.wakes)
			}
			if c.wakes == 1 {
				if !reqs[0].Finish || reqs[0].Case != "" {
					t.Errorf("request = %+v, want a finishing wake with no case", reqs[0])
				}
				return
			}
			lines := decisionLines(t, h.home, sessA)
			if len(lines) != 1 || lines[0]["decision"] != string(c.decision) || lines[0]["reason"] != string(c.reason) {
				t.Fatalf("decision lines = %v, want one %s %s", lines, c.decision, c.reason)
			}
			if _, ok := lines[0]["case"]; ok {
				t.Errorf("a finishing wake's line carries a case: %v", lines[0])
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

// A marker written before niwa recorded who armed the host as a person, with
// a user and a principal but no attribution, leaves the host unarmed: the
// pass records would-act, never calls the acting function, and says why.
// A person's arming again turns acting on.
func TestAMarkerFromBeforeTheAttributionDoesntArm(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	a, err := ReadArmed(h.home)
	if err != nil {
		t.Fatal(err)
	}
	old, err := json.Marshal(map[string]any{
		"schema":    ArmedSchema,
		"armed_at":  a.ArmedAt,
		"summary":   a.Summary,
		"guard_ack": true,
		"armed_by":  map[string]any{"user": testArmedBy.User, "principal": testArmedBy.Principal},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ArmedPath(h.home), old, 0o600); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	h.w.cfg.Log = &log
	pass(t, h.w)
	if h.w.actor != nil || len(h.f.requests()) != 0 {
		t.Fatal("a host armed before the attribution acted")
	}
	if l := decisionLines(t, h.home, sessA); len(l) != 1 || l[0]["decision"] != string(DecisionWouldAct) {
		t.Fatalf("decision lines = %v", l)
	}
	if !strings.Contains(log.String(), "armed_by.attribution") {
		t.Errorf("the watcher didn't say why acting is off: %q", log.String())
	}
	if _, err := Arm(h.home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadArmed(h.home); err != nil {
		t.Fatalf("a person's arming again doesn't read as armed: %v", err)
	}
}

// failDisarm makes the watcher's removal of the marker fail until the
// returned function is called.
func failDisarm(t *testing.T) (allow func()) {
	t.Helper()
	failing := true
	disarmHost = func(home string) error {
		if failing {
			return errors.New("the marker can't be removed")
		}
		return Disarm(home)
	}
	t.Cleanup(func() { disarmHost = Disarm })
	return func() { failing = false }
}

// restart is a new watcher process on the harness's home, with a fresh acting
// function answering answer and the same ledger read, its first pass at at.
func (h *actHarness) restart(answer func(UnstickRequest) UnstickResult, at time.Time) {
	h.f = &fakeUnstick{answer: answer}
	cfg := h.w.cfg
	cfg.PID++
	cfg.Now = (&fakeClock{t: at}).now
	cfg.Unstick = h.f.unstick
	h.w = NewWatcher(cfg, "v")
}

// A ledger-missing disarm that can't remove the marker keeps acting off,
// pass after pass, and removes the marker once it can.
func TestALedgerMissingDisarmThatFailsKeepsActingOff(t *testing.T) {
	h := newActHarness(t, delivered, func(Marker, time.Time, time.Time) (bool, bool) { return false, true })
	pass(t, h.w)
	h.waitAct(t)
	allow := failDisarm(t)
	pass(t, h.w)
	if !isArmed(h.home) || len(disarmedLines(t, h.home)) != 0 {
		t.Fatal("the marker was removed though its removal failed")
	}
	if h.w.stillArmed() {
		t.Fatal("an act may go ahead after a ledger-missing wake")
	}
	if _, err := os.Lstat(LedgerLatchPath(h.home)); err != nil {
		t.Fatalf("no ledger latch beside the marker: %v", err)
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
	allow()
	pass(t, h.w)
	if got := disarmedLines(t, h.home); isArmed(h.home) || len(got) != 1 || got[0]["condition"] != ConditionLedgerMissing {
		t.Fatalf("after the marker can be removed: armed=%v, disarmed lines %v", isArmed(h.home), got)
	}
	if _, err := os.Lstat(LedgerLatchPath(h.home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the ledger latch outlived the marker: %v", err)
	}
}

// The latch outlives the watcher that set it (#742): a watcher that restarts
// with the ledger still unreadable and the marker still there, because the
// disarm couldn't remove it, makes no act, and turns acting off once it can.
func TestALedgerLatchOutlivesARestart(t *testing.T) {
	unreadable := func(Marker, time.Time, time.Time) (bool, bool) { return false, false }
	h := newActHarness(t, delivered, unreadable)
	pass(t, h.w)
	h.waitAct(t)
	allow := failDisarm(t)
	pass(t, h.w)
	if !isArmed(h.home) {
		t.Fatal("the marker was removed though its removal failed")
	}

	// A new watcher, on a session standing on a new dialog the table would
	// act on.
	h.restart(delivered, armAt.Add(time.Hour))
	if err := RemoveUnstickState(h.home, sessA); err != nil {
		t.Fatal(err)
	}
	seedDialog(t, h.home, armAt, nil)
	pass(t, h.w)
	if reqs := h.f.requests(); len(reqs) != 0 || h.w.actor != nil {
		t.Fatalf("the restarted watcher acted: %+v", reqs)
	}
	if h.w.stillArmed() {
		t.Fatal("the restarted watcher may act while the latch stands")
	}
	lines := decisionLines(t, h.home, sessA)
	if l := lines[len(lines)-1]; l["decision"] != string(DecisionWouldAct) {
		t.Fatalf("the restarted watcher decided %v, want would-act", l)
	}

	allow()
	pass(t, h.w)
	if got := disarmedLines(t, h.home); isArmed(h.home) || len(got) != 1 || got[0]["condition"] != ConditionLedgerMissing {
		t.Fatalf("after the marker can be removed: armed=%v, disarmed lines %v", isArmed(h.home), got)
	}
	if len(h.f.requests()) != 0 {
		t.Fatal("the restarted watcher acted")
	}
}

// A latch file that can't be told apart from a set one keeps acting off: one
// a watcher can't look at, here because its name holds a directory, counts as
// set.
func TestALedgerLatchThereButOddKeepsActingOff(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	failDisarm(t)
	if err := os.Mkdir(LedgerLatchPath(h.home), 0o700); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if len(h.f.requests()) != 0 || h.w.stillArmed() {
		t.Fatal("acted with a latch file standing")
	}
}

// A latch left behind once its marker was gone (a watcher that died between
// removing the marker and the latch) doesn't turn a later arming off: Arm
// removes it, and the next pass acts.
func TestArmingAgainClearsALeftoverLedgerLatch(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	if err := Disarm(h.home); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerLatch(h.home, armAt); err != nil {
		t.Fatal(err)
	}
	if _, err := Arm(h.home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(LedgerLatchPath(h.home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the leftover latch outlived the arming: %v", err)
	}
	pass(t, h.w)
	h.waitAct(t)
	if !isArmed(h.home) || len(disarmedLines(t, h.home)) != 0 || len(h.f.requests()) != 1 {
		t.Fatalf("after arming again: armed=%v, disarmed lines %v, requests %d", isArmed(h.home), disarmedLines(t, h.home), len(h.f.requests()))
	}
}

// Turning acting off clears the cached flag before the marker goes (#743): at
// the moment the marker is removed an act still queued reads acting as off,
// and is refused.
func TestADisarmClearsTheCachedFlagBeforeTheMarker(t *testing.T) {
	h := newActHarness(t, delivered, func(Marker, time.Time, time.Time) (bool, bool) { return false, true })
	pass(t, h.w)
	h.waitAct(t)
	queued := h.f.requests()[0]
	var cachedAtRemoval, queuedArmedAtRemoval *bool
	disarmHost = func(home string) error {
		c, q := h.w.canActNow.Load(), queued.Armed()
		cachedAtRemoval, queuedArmedAtRemoval = &c, &q
		return Disarm(home)
	}
	t.Cleanup(func() { disarmHost = Disarm })
	pass(t, h.w)
	if cachedAtRemoval == nil {
		t.Fatal("the pass never turned acting off")
	}
	if *cachedAtRemoval || *queuedArmedAtRemoval {
		t.Fatalf("as the marker went the cached flag read %v and a queued act read armed=%v; want both off", *cachedAtRemoval, *queuedArmedAtRemoval)
	}

	// An act queued with the watcher's check and run after the disarm never
	// reaches the acting function.
	called := false
	a := startActor(context.Background(), func(context.Context, Marker, UnstickRequest) UnstickResult {
		called = true
		return UnstickResult{State: OutcomeDelivered, Sent: true}
	}, time.Now)
	a.enqueue(Marker{SessionID: sessA}, UnstickRequest{Class: ClassPermissionPrompt, StillArmed: h.w.stillArmed}, armAt)
	select {
	case <-a.readyChan():
	case <-time.After(5 * time.Second):
		t.Fatal("the act never finished")
	}
	if out := a.drain(); called || len(out) != 1 || out[0].res.Reason != string(WhyDisarmed) {
		t.Fatalf("called=%v outcomes=%+v, want one disarmed refusal", called, out)
	}
}

// The daily re-check clears the cached flag before it removes the marker too.
func TestTheDailyRecheckClearsTheCachedFlagFirst(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	pass(t, h.w)
	h.waitAct(t)
	if !h.w.canActNow.Load() {
		t.Fatal("an armed host's pass left the cached flag off")
	}
	regress(t, h.home, armAt.Add(time.Minute))
	var cachedAtRemoval *bool
	disarmHost = func(home string) error {
		c := h.w.canActNow.Load()
		cachedAtRemoval = &c
		return Disarm(home)
	}
	t.Cleanup(func() { disarmHost = Disarm })
	h.restart(delivered, armAt.Add(ArmCheckInterval+time.Hour))
	h.w.canActNow.Store(true)
	pass(t, h.w)
	if cachedAtRemoval == nil || *cachedAtRemoval {
		t.Fatalf("the daily re-check removed the marker with the cached flag at %v", cachedAtRemoval)
	}
}

// Every act names who takes it: the request and the decision line of its
// outcome carry the watcher's host, pid and start, and who armed the host.
func TestAnActNamesItsActor(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	h.w.cfg.Host = "host-1"
	pass(t, h.w)
	h.waitAct(t)
	if h.w.started.IsZero() {
		t.Fatal("the watcher has no start time after its first pass")
	}
	want := Actor{Host: "host-1", PID: 77, Started: h.w.started, ArmedBy: testArmedBy}
	if reqs := h.f.requests(); len(reqs) != 1 || reqs[0].Actor != want {
		t.Fatalf("requests = %+v, want one naming %+v", reqs, want)
	}
	pass(t, h.w)
	l := lineWithOutcome(t, h.home)
	actor, _ := l["actor"].(map[string]any)
	by, _ := actor["armed_by"].(map[string]any)
	if actor["host"] != "host-1" || actor["pid"] != float64(77) || actor["started"] != h.w.started.Format(time.RFC3339) ||
		by["user"] != testArmedBy.User || by["principal"] != testArmedBy.Principal {
		t.Fatalf("the act's line names %v", l)
	}
	if got := want.Watcher(); got != "niwa observe run 77 on host-1 started "+h.w.started.Format(time.RFC3339) {
		t.Errorf("Watcher() = %q", got)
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
