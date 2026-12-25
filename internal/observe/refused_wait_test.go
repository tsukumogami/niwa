package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The tests in this file cover what an act refused before it stopped or woke
// anything leaves behind: which act goes out of the host's history, which
// don't, and how long the dialog or the owed wake waits.

// refusedWith is an acting function that refuses every act with a hook's
// reason word.
func refusedWith(reason DecisionReason) func(UnstickRequest) UnstickResult {
	return func(UnstickRequest) UnstickResult {
		return UnstickResult{State: string(reason), Reason: string(reason)}
	}
}

// newPassHarness is newActHarness on a clock the test moves, on a host that
// began one other act a minute before.
func newPassHarness(t *testing.T, answer func(UnstickRequest) UnstickResult) (*actHarness, *passClock) {
	t.Helper()
	h := newActHarness(t, answer, nil)
	clock := &passClock{t: armAt.Add(time.Minute)}
	h.w.cfg.Now = clock.now
	if err := WriteUnstickHost(h.home, UnstickHost{Acts: []time.Time{armAt}}, armAt); err != nil {
		t.Fatal(err)
	}
	return h, clock
}

// actAndSettle makes the pass that begins sessA's act and, passEvery later,
// the pass that settles it.
func (h *actHarness) actAndSettle(t *testing.T, clock *passClock) {
	t.Helper()
	pass(t, h.w)
	h.waitAct(t)
	clock.add(passEvery)
	pass(t, h.w)
}

// wantActs holds the host's history to the acts begun at want.
func (h *actHarness) wantActs(t *testing.T, want ...time.Time) {
	t.Helper()
	host, err := ReadUnstickHost(h.home)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(host.Acts); got != fmt.Sprint(want) {
		t.Fatalf("the host's history = %v, want %v", got, want)
	}
}

func (h *actHarness) wantRequests(t *testing.T, when string, want int) {
	t.Helper()
	if got := h.f.requests(); len(got) != want {
		t.Fatalf("%s: %d acts were tried, want %d: %+v", when, len(got), want, got)
	}
}

// TestARefusedActGivesItsEntryBackAndWaits goes through the ways an act can
// end with nothing stopped and nothing woken. Each leaves the other act alone
// in the host's history and one line, and the dialog is tried again after
// RefusedWait and not before.
func TestARefusedActGivesItsEntryBackAndWaits(t *testing.T) {
	results := []UnstickResult{
		{State: OutcomeHeldForPerson}, {State: OutcomeHoldUnreadable}, {State: OutcomeStateUnknown},
		{State: "open-elsewhere"}, {State: "concurrency"}, {State: "busy"},
	}
	for _, why := range []DecisionReason{
		WhyNoAuthority, WhyAuthorityUnreadable, WhyPersonActive, WhyInteractive, WhyModeUnreadable, WhyHoldUnreadable,
		WhyWorkspaceHeld, WhyAnswerFailed, WhyNeedsUnreadable, WhyBlockingNeed,
	} {
		results = append(results, UnstickResult{State: string(why), Reason: string(why)})
	}
	for _, res := range results {
		t.Run(res.State, func(t *testing.T) {
			h, clock := newPassHarness(t, func(UnstickRequest) UnstickResult { return res })
			h.actAndSettle(t, clock)
			h.wantActs(t, armAt)
			refused := clock.now()
			if got := h.state(t).RefusedAt; !got.Equal(refused) {
				t.Fatalf("refused_at = %v, want %v", got, refused)
			}
			for clock.add(passEvery); clock.now().Sub(refused) < RefusedWait; clock.add(passEvery) {
				pass(t, h.w)
			}
			h.wantRequests(t, "during the wait", 1)
			if got := decisionLines(t, h.home, sessA); len(got) != 1 {
				t.Fatalf("lines during the wait = %v, want the refusal's alone", lineWords(got))
			}
			pass(t, h.w)
			h.waitAct(t)
			h.wantRequests(t, "once the wait is over", 2)
		})
	}
}

// TestAnActThatReachedTheSessionStillCounts holds the history to every act
// that stopped or woke the session, or may have.
func TestAnActThatReachedTheSessionStillCounts(t *testing.T) {
	for name, res := range map[string]UnstickResult{
		"delivered":                {State: OutcomeDelivered, Stopped: true, Sent: true},
		"a stop that failed":       {State: "stop-failed", Stopped: true},
		"stopped and not woken":    {State: string(WhyNoAuthority), Reason: string(WhyNoAuthority), Stopped: true, StoppedAt: armAt, TurnID: "turn-1"},
		"a wake not confirmed":     {State: "wake-unconfirmed", Sent: true},
		"stopped, then case moved": {State: string(WhyCaseChanged), Reason: string(WhyCaseChanged), Stopped: true, StoppedAt: armAt, TurnID: "turn-1"},
	} {
		t.Run(name, func(t *testing.T) {
			h, clock := newPassHarness(t, func(UnstickRequest) UnstickResult { return res })
			began := clock.now()
			h.actAndSettle(t, clock)
			h.wantActs(t, armAt, began)
			if st := h.state(t); !st.RefusedAt.IsZero() {
				t.Fatalf("the state notes a refusal: %+v", st)
			}
		})
	}
}

// TestALostActStillCounts restarts the watcher while an act runs: nobody
// knows what became of it, so it stays in the history.
func TestALostActStillCounts(t *testing.T) {
	release := make(chan struct{})
	h, clock := newPassHarness(t, func(UnstickRequest) UnstickResult {
		<-release
		return UnstickResult{State: string(WhyNoAuthority), Reason: string(WhyNoAuthority)}
	})
	t.Cleanup(func() { close(release) })
	began := clock.now()
	pass(t, h.w)

	h.restart(refusedWith(WhyNoAuthority), armAt)
	h.w.cfg.Now = clock.now
	h.w.cfg.Facts = func(Marker, time.Time) SessionFacts {
		f := readFacts()
		f.Mode.Value = "interactive"
		return f
	}
	clock.add(passEvery)
	pass(t, h.w)
	h.wantActs(t, armAt, began)
	if got := lineWords(decisionLines(t, h.home, sessA)); len(got) == 0 || got[0] != "cant-tell/outcome-lost" {
		t.Fatalf("lines = %v, want the lost outcome's first", got)
	}
}

// TestTheWaitOutlivesARestart restarts the watcher in the middle of a wait.
func TestTheWaitOutlivesARestart(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyNoAuthority))
	h.actAndSettle(t, clock)
	h.restart(refusedWith(WhyNoAuthority), armAt)
	h.w.cfg.Now = clock.now
	clock.add(RefusedWait - time.Second)
	pass(t, h.w)
	h.wantRequests(t, "a second before the wait is over", 0)
	clock.add(time.Second)
	pass(t, h.w)
	h.waitAct(t)
	h.wantRequests(t, "once the wait is over", 1)
}

// TestAnotherDialogInTheSessionDoesNotWait has the session go on to another
// call after a refusal. The wait was the first call's.
func TestAnotherDialogInTheSessionDoesNotWait(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyNoAuthority))
	h.r.listing = runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "permission prompt")}}
	call := func(id string) {
		t.Helper()
		body := `{"type":"user","uuid":"u-0","message":{}}` + "\n" +
			`{"type":"assistant","uuid":"turn-1","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{}}]}}` + "\n"
		if err := os.WriteFile(h.transcript, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	call("toolu_1")
	// The first pass has no earlier transcript size to compare with.
	pass(t, h.w)
	seen := armAt.Add(-time.Hour)
	if err := WriteUnstickState(h.home, sessA, UnstickState{Class: ClassPermissionPrompt, CallID: "toolu_1", FirstSeen: seen, Updated: seen}); err != nil {
		t.Fatal(err)
	}
	clock.add(passEvery)
	h.actAndSettle(t, clock)
	if st := h.state(t); st.CallID != "toolu_1" || st.RefusedAt.IsZero() {
		t.Fatalf("after the refusal the state = %+v", st)
	}
	clock.add(passEvery)
	pass(t, h.w)
	h.wantRequests(t, "on the same call", 1)

	call("toolu_2")
	clock.add(passEvery)
	pass(t, h.w)
	h.waitAct(t)
	h.wantRequests(t, "on the next call", 2)
	if got := h.f.requests()[1].CallID; got != "toolu_2" {
		t.Fatalf("the second act is for call %q", got)
	}
}

// TestANewDialogDropsTheRefusal covers the two other ways a dialog ends: one
// of another class takes its place, or the session leaves it.
func TestANewDialogDropsTheRefusal(t *testing.T) {
	st := UnstickState{Class: ClassPermissionPrompt, FirstSeen: armAt, CallID: "toolu_1", RefusedAt: armAt}
	if got := st.onDialog(ClassPermissionPrompt, "toolu_1", armAt); !got.RefusedAt.Equal(armAt) {
		t.Errorf("the same dialog lost its refusal: %+v", got)
	}
	if got := st.onDialog(ClassQuestionDialog, "toolu_1", armAt); !got.RefusedAt.IsZero() {
		t.Errorf("a dialog of another class keeps the refusal: %+v", got)
	}
	st.clearDialog()
	if !st.RefusedAt.IsZero() {
		t.Errorf("a session off its dialog keeps the refusal: %+v", st)
	}
}

// TestAChangedModeOrCaseIsDecidedAgainAtOnce holds a dialog's act refused for
// a fact the pass reads itself to no wait. It still counts, so the hourly
// limit bounds a session whose mode or case keeps changing.
func TestAChangedModeOrCaseIsDecidedAgainAtOnce(t *testing.T) {
	for _, why := range []DecisionReason{WhyModeChanged, WhyCaseChanged} {
		t.Run(string(why), func(t *testing.T) {
			h, clock := newPassHarness(t, refusedWith(why))
			first := clock.now()
			h.actAndSettle(t, clock)
			h.waitAct(t)
			h.wantRequests(t, "on the pass that settled it", 2)
			h.wantActs(t, armAt, first, clock.now())
			if st := h.state(t); !st.RefusedAt.IsZero() {
				t.Fatalf("the state notes a refusal: %+v", st)
			}
		})
	}
}

// TestADisarmedActStartsNoWait has an act refused because acting was off: it
// is given back like any other, and says nothing about the session's dialog.
func TestADisarmedActStartsNoWait(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyDisarmed))
	h.actAndSettle(t, clock)
	h.waitAct(t)
	h.wantRequests(t, "on the pass that settled it", 2)
	h.wantActs(t, armAt, clock.now())
}

// refusedWake is an armed host's act that stops its session and can't wake
// it, and whose tries at the owed wake are then refused for why.
func refusedWake(why DecisionReason) func(UnstickRequest) UnstickResult {
	return func(req UnstickRequest) UnstickResult {
		if !req.Finish {
			return UnstickResult{State: OutcomeStateUnknown, Stopped: true, StoppedAt: armAt.Add(time.Minute), TurnID: "turn-1"}
		}
		return UnstickResult{State: string(why), Reason: string(why)}
	}
}

// TestAnOwedWakeRefusedForItsModeIsDecidedAgainAtOnce has a try at an owed
// wake refused because the mode turned auto later than the pass read. The
// pass asks for the mode itself, so the wake stays owed with no wait, and the
// try stays counted, so the hourly limit bounds a mode that keeps changing.
func TestAnOwedWakeRefusedForItsModeIsDecidedAgainAtOnce(t *testing.T) {
	h, clock := newPassHarness(t, refusedWake(WhyModeChanged))
	stopped := clock.now()
	pass(t, h.w)
	h.waitAct(t)
	h.stop()
	clock.add(passEvery)
	first := clock.now()
	h.actAndSettle(t, clock)
	h.waitAct(t)
	h.wantRequests(t, "on the pass that settled the refusal", 3)
	h.wantActs(t, armAt, stopped, first, clock.now())
	if pw := h.state(t).PendingWake; pw == nil || !pw.RefusedAt.IsZero() {
		t.Fatalf("pending wake = %+v, want it owed with no refusal noted", pw)
	}
}

// TestARefusedOwedWakeWaits has the wake a stopped session is owed refused,
// for case-changed too, since a pass reads no case for an owed wake. The wake
// stays owed, only the stop's act stays counted, and neither the wake nor the
// stop writes a line until the wake is tried again.
func TestARefusedOwedWakeWaits(t *testing.T) {
	for _, why := range []DecisionReason{WhyNoAuthority, WhyCaseChanged, "open-elsewhere"} {
		t.Run(string(why), func(t *testing.T) {
			h, clock := newPassHarness(t, refusedWake(why))
			stopped := clock.now()
			pass(t, h.w)
			h.waitAct(t)
			h.stop()
			clock.add(passEvery)
			h.actAndSettle(t, clock)

			h.wantActs(t, armAt, stopped)
			refused := clock.now()
			if pw := h.state(t).PendingWake; pw == nil || pw.TurnID != "turn-1" || !pw.RefusedAt.Equal(refused) {
				t.Fatalf("pending wake = %+v, want it owed and refused at %v", pw, refused)
			}
			lines := lineWords(decisionLines(t, h.home, sessA))
			if len(lines) != 2 || lines[1] != "cant-tell/"+string(why) {
				t.Fatalf("lines = %v, want the stop's and the refusal's", lines)
			}
			for clock.add(passEvery); clock.now().Sub(refused) < RefusedWait; clock.add(passEvery) {
				pass(t, h.w)
			}
			h.wantRequests(t, "during the wait", 2)
			if got := lineWords(decisionLines(t, h.home, sessA)); len(got) != 2 {
				t.Fatalf("lines during the wait = %v, want no more than %v", got, lines)
			}
			pass(t, h.w)
			h.waitAct(t)
			h.wantRequests(t, "once the wait is over", 3)
		})
	}
}

// TestOneActGoesBackOutOfTwoBegunTogether begins two sessions' acts in one
// pass, so they share their time in the history, and refuses one.
func TestOneActGoesBackOutOfTwoBegunTogether(t *testing.T) {
	h, clock := newPassHarness(t, delivered)
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), testMarker(sessB)); err != nil {
		t.Fatal(err)
	}
	seen := armAt.Add(-time.Hour)
	if err := WriteUnstickState(h.home, sessB, UnstickState{Class: ClassPermissionPrompt, FirstSeen: seen, Updated: seen}); err != nil {
		t.Fatal(err)
	}
	h.r.listing = runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request"), waitingRowFor(sessB, "sandbox request")}}
	h.w.cfg.Unstick = func(_ context.Context, m Marker, req UnstickRequest) UnstickResult {
		if m.SessionID == sessA {
			return refusedWith(WhyNoAuthority)(req)
		}
		return delivered(req)
	}
	began := clock.now()
	pass(t, h.w)
	h.wantActs(t, armAt, began, began)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		h.w.actor.mu.Lock()
		done := len(h.w.actor.outcomes)
		h.w.actor.mu.Unlock()
		if done == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d acts ended, want 2", done)
		}
	}
	clock.add(passEvery)
	pass(t, h.w)
	h.wantActs(t, armAt, began)
}

// TestTheRefusedActsOwnEntryGoesBack has another act begin before the refused
// one is settled. The entry that goes is the refused act's, not the newest.
func TestTheRefusedActsOwnEntryGoesBack(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyNoAuthority))
	began := clock.now()
	pass(t, h.w)
	h.waitAct(t)
	newer := began.Add(time.Minute)
	if err := WriteUnstickHost(h.home, UnstickHost{Acts: []time.Time{armAt, began, newer}}, newer); err != nil {
		t.Fatal(err)
	}
	clock.add(passEvery)
	pass(t, h.w)
	h.wantActs(t, armAt, newer)
}

// TestAnUnreadableHistoryKeepsTheEntry makes the host's history unusable
// between an act's start and its refusal: nothing is written over it, so the
// act stays counted.
func TestAnUnreadableHistoryKeepsTheEntry(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyNoAuthority))
	began := clock.now()
	pass(t, h.w)
	h.waitAct(t)
	path := UnstickDir(h.home) + "/" + unstickHostName + ".json"
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	clock.add(passEvery)
	pass(t, h.w)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	h.wantActs(t, armAt, began)
}

// TestAnUnwrittenRefusalLeavesTheHistoryAlone settles a refusal whose state
// can't be written: the session's id leaves room for its file's name and none
// for the temporary one it is written under. A state like that still shows the
// act in flight, so the history isn't touched.
func TestAnUnwrittenRefusalLeavesTheHistoryAlone(t *testing.T) {
	h, clock := newPassHarness(t, delivered)
	var log bytes.Buffer
	h.w.cfg.Log = &log
	o := actOutcome{m: testMarker(strings.Repeat("a", 245)), started: armAt, at: armAt}
	o.res = UnstickResult{State: string(WhyNoAuthority), Reason: string(WhyNoAuthority)}
	if _, _, ok := h.w.settleAct(o, clock.now()); !ok {
		t.Fatalf("the refusal wasn't settled: %s", log.String())
	}
	if !strings.Contains(log.String(), "writing the unstick state") {
		t.Fatalf("log = %q, want the state's write to fail", log.String())
	}
	h.wantActs(t, armAt)
}

// TestARefusalInTheFutureStartsNoWait covers a clock set back since the
// refusal: the session is tried rather than held for longer than the wait.
func TestARefusalInTheFutureStartsNoWait(t *testing.T) {
	h, clock := newPassHarness(t, refusedWith(WhyNoAuthority))
	st := h.state(t)
	st.RefusedAt = clock.now().Add(time.Hour)
	if err := WriteUnstickState(h.home, sessA, st); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	h.waitAct(t)
	h.wantRequests(t, "with a refusal an hour ahead", 1)
}

// TestTheWaitMovesWithTheSessionsID has the runner bring the session back
// under another id during a wait, on its dialog and stopped with a wake owed.
func TestTheWaitMovesWithTheSessionsID(t *testing.T) {
	for name, c := range map[string]struct {
		row  runner.Row
		keep func(at time.Time) UnstickState
		at   func(UnstickState) time.Time
	}{
		"on a dialog": {
			waitingRowFor(sessB, "sandbox request"),
			func(at time.Time) UnstickState {
				return UnstickState{Class: ClassPermissionPrompt, FirstSeen: at.Add(-time.Hour), RefusedAt: at, Updated: at}
			},
			func(st UnstickState) time.Time { return st.RefusedAt },
		},
		"owed a wake": {
			runner.Row{SessionID: sessB, State: "stopped"},
			func(at time.Time) UnstickState {
				return UnstickState{PendingWake: &PendingWake{StoppedAt: at, TurnID: "turn-1", Class: ClassPermissionPrompt, RefusedAt: at}, Updated: at}
			},
			func(st UnstickState) time.Time {
				if st.PendingWake == nil {
					return time.Time{}
				}
				return st.PendingWake.RefusedAt
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			r.pass()
			at := r.clock.now()
			r.keep(sessA, c.keep(at))
			r.ids[sessA] = resumed
			c.row.ID = sessA[:8]
			r.reader.set(runner.Listing{Rows: []runner.Row{c.row}}, nil)
			r.pass()
			r.wantMoved(0)
			if got := c.at(dialogState(t, r.home, sessB)); !got.Equal(at) {
				t.Fatalf("refused_at under the new id = %v, want %v", got, at)
			}
		})
	}
}

// TestAnOlderReaderTakesAStateWithARefusal reads a state that holds both
// refusal times the way a niwa from before them does, into a type without
// them, and reads back what that niwa writes: the times are gone, so the next
// pass tries again, and the other fields this state sets haven't changed.
func TestAnOlderReaderTakesAStateWithARefusal(t *testing.T) {
	type olderWake struct {
		StoppedAt time.Time `json:"stopped_at"`
		TurnID    string    `json:"turn_id"`
		Class     Class     `json:"class,omitempty"`
	}
	type olderState struct {
		Schema      string      `json:"schema"`
		Class       Class       `json:"class,omitempty"`
		FirstSeen   time.Time   `json:"first_seen,omitzero"`
		LastDialog  time.Time   `json:"last_dialog,omitzero"`
		Attempts    int         `json:"attempts"`
		LastAttempt time.Time   `json:"last_attempt,omitzero"`
		Wakes       []time.Time `json:"wakes,omitempty"`
		InFlight    time.Time   `json:"in_flight,omitzero"`
		PendingWake *olderWake  `json:"pending_wake,omitempty"`
		Updated     time.Time   `json:"updated"`
		CallID      string      `json:"call_id,omitempty"`
	}
	home := testHome(t, sessA)
	at := armAt
	want := UnstickState{
		Schema: UnstickSchema, Class: ClassPermissionPrompt, CallID: "toolu_1",
		FirstSeen: at.Add(-time.Hour), LastDialog: at, Attempts: 1, LastAttempt: at.Add(-2 * time.Hour),
		Wakes:       []time.Time{at.Add(-2 * time.Hour)},
		PendingWake: &PendingWake{StoppedAt: at.Add(-time.Hour), TurnID: "turn-1", Class: ClassPermissionPrompt},
		Updated:     at,
	}
	kept, pw := want, *want.PendingWake
	kept.RefusedAt, pw.RefusedAt = at, at
	kept.PendingWake = &pw
	if err := WriteUnstickState(home, sessA, kept); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(home), sessA+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"refused_at"`); n != 2 {
		t.Fatalf("the state holds %d refusal times, want 2:\n%s", n, data)
	}
	var older olderState
	if err := json.Unmarshal(data, &older); err != nil {
		t.Fatalf("an older reader can't read the state: %v", err)
	}
	if older.Schema != "niwa.observe.unstick/v1" {
		t.Fatalf("schema = %q, which an older reader refuses", older.Schema)
	}
	if data, err = json.Marshal(older); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadUnstickState(home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after an older niwa wrote it the state is\n%+v\nwant\n%+v", got, want)
	}
}
