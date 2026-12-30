package observe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// newMarkHarness is an act harness whose session's instance is a real folder,
// which a session's mark is kept for.
func newMarkHarness(t *testing.T, answer func(UnstickRequest) UnstickResult) (h *actHarness, instance string) {
	t.Helper()
	h = newActHarness(t, answer, nil)
	instance = filepath.Join(t.TempDir(), "inst-1")
	if err := os.Mkdir(instance, 0o700); err != nil {
		t.Fatal(err)
	}
	m := testMarker(sessA)
	m.Instance = instance
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), m); err != nil {
		t.Fatal(err)
	}
	return h, instance
}

// statePath is where sessA's state file is.
func statePath(h *actHarness) string { return filepath.Join(UnstickDir(h.home), sessA+".json") }

// owed is the wake these tests start from: sessA was stopped on turn-1.
func owed() *PendingWake {
	return &PendingWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", Class: ClassPermissionPrompt}
}

func (h *actHarness) seed(t *testing.T, st UnstickState) {
	t.Helper()
	st.Updated = armAt
	if err := WriteUnstickState(h.home, sessA, st); err != nil {
		t.Fatal(err)
	}
}

// run turns sessA's row into a working one.
func (h *actHarness) run() {
	h.r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
}

// finish turns sessA's row into a finished one, on the turn it was stopped on.
func (h *actHarness) finish() {
	h.write(h.transcript(sessA), `{"type":"user","uuid":"u-0","message":{"content":"go"}}`+"\n"+
		`{"type":"assistant","uuid":"turn-1","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`+"\n")
	h.r.set(runner.Listing{Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, State: "done"}}}, nil)
}

// goAway takes sessA's row away, with removal's word that it is gone.
func (h *actHarness) goAway() {
	h.r.set(runner.Listing{}, nil)
	h.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		return map[string]TreeReading{sessA: {Tree: TreeQuiet, Liveness: LivenessGone}}
	}
}

// add writes lines to the end of sessA's transcript.
func (h *actHarness) add(t *testing.T, lines ...string) {
	t.Helper()
	data, err := os.ReadFile(h.transcript(sessA))
	if err != nil {
		t.Fatal(err)
	}
	h.write(h.transcript(sessA), string(data)+strings.Join(lines, "\n")+"\n")
}

// A turn somebody started after the stop, and a line that starts none.
var (
	laterTurn = []string{
		fmt.Sprintf(`{"type":"user","uuid":"u-2","turnOrigin":"human","timestamp":%q,"message":{"role":"user","content":"go on"}}`, armAt.Add(48*time.Hour).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"type":"assistant","uuid":"turn-2","timestamp":%q,"message":{"role":"assistant","model":"a-model","content":[{"type":"text","text":"done"}]}}`, armAt.Add(49*time.Hour).Format(time.RFC3339Nano)),
	}
	harnessNote = fmt.Sprintf(`{"type":"user","uuid":"u-3","isMeta":true,"timestamp":%q,"message":{"role":"user","content":"a note"}}`, armAt.Add(47*time.Hour).Format(time.RFC3339Nano))
)

// wantMark holds sessA's state to a mark about the stop at stopped on turnID,
// dropped for why, with no wake owed beside it.
func (h *actHarness) wantMark(t *testing.T, why string, stopped time.Time, turnID string, unconfirmed bool) {
	t.Helper()
	st := h.state(t)
	d := st.DroppedWake
	if d == nil || st.PendingWake != nil {
		t.Fatalf("state = %+v, want a mark and no wake owed", st)
	}
	if d.Why != why || !d.StoppedAt.Equal(stopped) || d.TurnID != turnID || d.UnconfirmedStop != unconfirmed || d.DroppedAt.Before(armAt) {
		t.Fatalf("mark = %+v, want %s about %v on %q, unconfirmed %v", *d, why, stopped, turnID, unconfirmed)
	}
}

func (h *actHarness) wantNoMark(t *testing.T) {
	t.Helper()
	if st := h.state(t); st.DroppedWake != nil || st.PendingWake != nil {
		t.Fatalf("mark = %+v, owed = %+v, want neither", st.DroppedWake, st.PendingWake)
	}
}

// Each way a pass gives up on an owed wake by itself leaves a mark that names
// the stop and why, and a turn since the stop leaves none.
func TestAWakeAPassDropsLeavesAMark(t *testing.T) {
	old := *owed()
	old.StoppedAt = armAt.Add(-PendingWakeMaxAge)
	unknown := *owed()
	unknown.TurnID = ""
	for name, c := range map[string]struct {
		pw  PendingWake
		set func(*actHarness)
		why string
	}{
		"too old":                 {old, (*actHarness).stop, DropTooOld},
		"no turn id":              {unknown, (*actHarness).stop, DropTurnUnknown},
		"running":                 {*owed(), (*actHarness).run, DropNotStopped},
		"gone":                    {*owed(), (*actHarness).goAway, DropEntryGone},
		"finished":                {*owed(), (*actHarness).finish, DropFinished},
		"stopped on purpose":      {*owed(), func(h *actHarness) { h.stop(); h.standing(WhyStoppedOnPurpose) }, string(WhyStoppedOnPurpose)},
		"release unknown":         {*owed(), func(h *actHarness) { h.stop(); h.standing(WhyReleaseUnknown) }, string(WhyReleaseUnknown)},
		"stop note unreadable":    {*owed(), func(h *actHarness) { h.stop(); h.standing(WhyStopNoteUnreadable) }, string(WhyStopNoteUnreadable)},
		"on purpose, and running": {*owed(), func(h *actHarness) { h.run(); h.standing(WhyStoppedOnPurpose) }, string(WhyStoppedOnPurpose)},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			pw := c.pw
			h.seed(t, UnstickState{PendingWake: &pw})
			c.set(h)
			pass(t, h.w)
			h.wantMark(t, c.why, pw.StoppedAt, pw.TurnID, false)
			if reqs := h.f.requests(); len(reqs) != 0 {
				t.Fatalf("requests = %+v, want none", reqs)
			}
		})
	}
	t.Run("a turn since", func(t *testing.T) {
		h, _ := newMarkHarness(t, delivered)
		h.seed(t, UnstickState{PendingWake: owed()})
		h.add(t, laterTurn...)
		h.run()
		pass(t, h.w)
		h.wantNoMark(t)
	})
}

// A try at an owed wake that ends it without waking the session, or without
// anything to show that it did, leaves a mark about the stop it was owed for.
func TestAWakeAnActDropsLeavesAMark(t *testing.T) {
	stale := func(why string) UnstickResult {
		return UnstickResult{State: string(WhyWakeStale), Reason: string(WhyWakeStale), Stale: why}
	}
	refused := func(why DecisionReason) UnstickResult {
		return UnstickResult{State: string(why), Reason: string(why)}
	}
	sent := func(state string) UnstickResult { return UnstickResult{State: state, Sent: true} }
	for name, c := range map[string]struct {
		res UnstickResult
		why string
	}{
		"not stopped":            {stale(DropNotStopped), DropNotStopped},
		"entry gone":             {stale(DropEntryGone), DropEntryGone},
		"transcript unreadable":  {stale(DropTranscriptUnreadable), DropTranscriptUnreadable},
		"another last line":      {stale(DropTurnUnproven), DropTurnUnproven},
		"stale with no word":     {stale(""), DropTurnUnproven},
		"stopped on purpose":     {refused(WhyStoppedOnPurpose), string(WhyStoppedOnPurpose)},
		"release unknown":        {refused(WhyReleaseUnknown), string(WhyReleaseUnknown)},
		"stop note unreadable":   {refused(WhyStopNoteUnreadable), string(WhyStopNoteUnreadable)},
		"a copy, removed":        {sent("copy-started"), DropWakeUnconfirmed},
		"a copy, left":           {sent("copy-left"), DropWakeUnconfirmed},
		"a copy, kept":           {sent("copy-kept"), DropWakeUnconfirmed},
		"sent, not seen to take": {sent("wake-unconfirmed"), DropWakeUnconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult { return c.res })
			h.seed(t, UnstickState{PendingWake: owed()})
			h.stop()
			pass(t, h.w)
			h.waitAct(t)
			pass(t, h.w)
			h.wantMark(t, c.why, owed().StoppedAt, "turn-1", false)
		})
	}
	t.Run("delivered", func(t *testing.T) {
		h, _ := newMarkHarness(t, delivered)
		h.seed(t, UnstickState{PendingWake: owed()})
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		pass(t, h.w)
		h.wantNoMark(t)
	})
	t.Run("not stopped, with a turn since", func(t *testing.T) {
		h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult { return stale(DropNotStopped) })
		h.seed(t, UnstickState{PendingWake: owed()})
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		h.add(t, laterTurn...)
		h.run()
		pass(t, h.w)
		h.wantNoMark(t)
	})
}

// An act whose own stop is followed by no wake, and by none owed, leaves a
// mark about that stop. One that stopped nothing leaves none.
func TestAnActsOwnStopLeavesAMark(t *testing.T) {
	at := armAt.Add(90 * time.Second)
	for name, c := range map[string]struct {
		res UnstickResult
		why string
	}{
		"wake stale":         {UnstickResult{State: string(WhyWakeStale), Reason: string(WhyWakeStale), Stale: DropNotStopped, Stopped: true, StoppedAt: at, TurnID: "turn-1"}, DropNotStopped},
		"stopped on purpose": {UnstickResult{State: string(WhyStoppedOnPurpose), Reason: string(WhyStoppedOnPurpose), Stopped: true, StoppedAt: at, TurnID: "turn-1"}, string(WhyStoppedOnPurpose)},
		"wake unconfirmed":   {UnstickResult{State: "wake-unconfirmed", Sent: true, Stopped: true, StoppedAt: at, TurnID: "turn-1"}, DropWakeUnconfirmed},
		"nothing stopped":    {UnstickResult{State: string(WhyStoppedOnPurpose), Reason: string(WhyStoppedOnPurpose)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult { return c.res })
			pass(t, h.w)
			h.waitAct(t)
			h.stop()
			pass(t, h.w)
			if c.why == "" {
				h.wantNoMark(t)
				return
			}
			h.wantMark(t, c.why, at, "turn-1", false)
		})
	}
}

// A stop that didn't settle owes a wake marked unconfirmed. A pass that sees
// the session running drops both; one that sees it stopped takes the stop as
// made.
func TestAnUnconfirmedStop(t *testing.T) {
	unsettled := func(req UnstickRequest) UnstickResult {
		if req.Finish {
			return UnstickResult{State: string(WhyWakeStale), Reason: string(WhyWakeStale), Stale: DropTurnUnproven}
		}
		return UnstickResult{State: "settle-timeout", Stopped: true}
	}
	t.Run("running", func(t *testing.T) {
		h, _ := newMarkHarness(t, unsettled)
		pass(t, h.w)
		h.waitAct(t)
		h.run()
		pass(t, h.w)
		h.wantNoMark(t)
	})
	t.Run("stopped", func(t *testing.T) {
		h, _ := newMarkHarness(t, unsettled)
		pass(t, h.w)
		began := h.state(t).InFlight
		h.waitAct(t)
		h.stop()
		pass(t, h.w)
		if p := h.state(t).PendingWake; p == nil || p.UnconfirmedStop || p.TurnID != "turn-1" || !p.StoppedAt.Equal(began) {
			t.Fatalf("owed = %+v, want the act's start on turn-1, confirmed", p)
		}
		h.waitAct(t)
		h.run()
		pass(t, h.w)
		h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
	})
	t.Run("nobody has looked", func(t *testing.T) {
		h, _ := newMarkHarness(t, unsettled)
		pass(t, h.w)
		h.waitAct(t)
		h.r.set(runner.Listing{}, os.ErrPermission)
		pass(t, h.w)
		if p := h.state(t).PendingWake; p == nil || !p.UnconfirmedStop {
			t.Fatalf("owed = %+v, want one with its stop unconfirmed", p)
		}
	})
}

// A stop command that failed may have stopped the session all the same, or a
// person did since: niwa can't tell. The session is owed no wake and keeps a
// mark, which goes when a pass sees it running.
func TestAFailedStopOwesNoWake(t *testing.T) {
	failed := func(UnstickRequest) UnstickResult {
		return UnstickResult{State: OutcomeStopFailed, Stopped: true}
	}
	begin := func(t *testing.T) (h *actHarness, clock *passClock, began time.Time) {
		h, _ = newMarkHarness(t, failed)
		clock = &passClock{t: armAt.Add(time.Minute)}
		h.w.cfg.Now = clock.now
		pass(t, h.w)
		began = h.state(t).InFlight
		h.waitAct(t)
		clock.add(passEvery)
		return h, clock, began
	}
	t.Run("stopped", func(t *testing.T) {
		h, clock, began := begin(t)
		h.stop()
		for range 2 {
			pass(t, h.w)
			h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
			clock.add(passEvery)
		}
		clock.add(RefusedWait)
		pass(t, h.w)
		h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
		h.wantRequests(t, "on a stopped session", 1)
	})
	t.Run("running", func(t *testing.T) {
		h, _, _ := begin(t)
		h.run()
		pass(t, h.w)
		h.wantNoMark(t)
	})
	t.Run("still on its dialog", func(t *testing.T) {
		h, clock, _ := begin(t)
		pass(t, h.w)
		h.wantNoMark(t)
		h.wantRequests(t, "right after the act", 1)
		clock.add(10 * time.Minute)
		pass(t, h.w)
		h.waitAct(t)
		h.wantRequests(t, "ten minutes on the dialog later", 2)
	})
	t.Run("nobody has looked", func(t *testing.T) {
		h, _, began := begin(t)
		h.r.set(runner.Listing{}, os.ErrPermission)
		pass(t, h.w)
		h.wantMark(t, DropTurnUnproven, began, "turn-1", true)
	})
	t.Run("finishing an owed wake", func(t *testing.T) {
		h, _ := newMarkHarness(t, failed)
		h.seed(t, UnstickState{PendingWake: owed()})
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		pass(t, h.w)
		st := h.state(t)
		if p := st.PendingWake; p == nil || p.TurnID != "turn-1" || !p.StoppedAt.Equal(owed().StoppedAt) || st.DroppedWake != nil {
			t.Fatalf("state = %+v, want the owed wake and no mark", st)
		}
	})
}

// A wake that arrived on changed options leaves a mark about the second stop
// alone. While that stop wasn't seen to settle, a session seen running loses
// the mark and one seen stopped keeps it, as any other.
func TestAWakeThatDriftedLeavesAMarkAboutTheSecondStop(t *testing.T) {
	second := armAt.Add(5 * time.Minute)
	const turn3 = `{"type":"assistant","uuid":"turn-3","message":{"role":"assistant","model":"a-model","content":[{"type":"text","text":"on it"}]}}`
	for name, c := range map[string]struct {
		stop *SecondStop
		look func(*actHarness)
		want bool
		own  bool // the act made the first stop too
		mark bool // the session had a mark before the act
	}{
		"settled, stopped":                    {&SecondStop{At: second, TurnID: "turn-3", Settled: true}, (*actHarness).stop, true, false, false},
		"its own first stop":                  {&SecondStop{At: second, TurnID: "turn-3", Settled: true}, (*actHarness).stop, true, true, false},
		"settled, marked before":              {&SecondStop{At: second, TurnID: "turn-3", Settled: true}, (*actHarness).stop, true, true, true},
		"not settled, marked before, stopped": {&SecondStop{At: second, TurnID: "turn-3"}, (*actHarness).stop, true, true, true},
		"not settled, marked before, running": {&SecondStop{At: second, TurnID: "turn-3"}, (*actHarness).run, false, true, true},
		"settled, running since":              {&SecondStop{At: second, TurnID: "turn-3", Settled: true}, (*actHarness).run, true, false, false},
		"not settled, stopped":                {&SecondStop{At: second, TurnID: "turn-3"}, (*actHarness).stop, true, false, false},
		"not settled, running":                {&SecondStop{At: second, TurnID: "turn-3"}, (*actHarness).run, false, false, false},
		"no second stop":                      {nil, (*actHarness).run, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
				res := UnstickResult{State: "woke-with-drift", Stopped: c.own, Sent: true, Drifted: true, SecondStop: c.stop}
				if c.own {
					res.StoppedAt, res.TurnID = armAt, "turn-1"
				}
				return res
			})
			if c.mark {
				st := h.state(t)
				st.DroppedWake = olderMark()
				h.seed(t, st)
			}
			if !c.own {
				h.seed(t, UnstickState{PendingWake: owed()})
				h.stop()
			}
			pass(t, h.w)
			h.waitAct(t)
			if c.stop != nil {
				h.add(t, laterTurn...)
				h.add(t, turn3)
			}
			c.look(h)
			pass(t, h.w)
			if !c.want {
				h.wantNoMark(t)
				return
			}
			h.wantMark(t, DropWokeWithDrift, second, "turn-3", false)
			h.run()
			pass(t, h.w)
			h.wantMark(t, DropWokeWithDrift, second, "turn-3", false)
		})
	}
}

// With no turn known to compare, a mark goes by the time the stop was noticed:
// a turn from before it, which the act's start alone wouldn't rule out, ends
// nothing.
func TestAStopWithNoTurnIsDatedAtItsEnd(t *testing.T) {
	noTurn := func(h *actHarness) { h.write(h.transcript(sessA), `{"type":"summary"}`+"\n") }
	t.Run("a stop that wasn't timed", func(t *testing.T) {
		h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
			return UnstickResult{State: string(WhyWakeStale), Reason: string(WhyWakeStale), Stale: DropTurnUnknown, Stopped: true}
		})
		pass(t, h.w)
		began := h.state(t).InFlight
		h.waitAct(t)
		noTurn(h)
		h.stop()
		pass(t, h.w)
		if d := h.state(t).DroppedWake; d == nil || d.TurnID != "" || !d.StoppedAt.After(began) {
			t.Fatalf("mark = %+v, want one with no turn, later than the act's start %v", d, began)
		}
	})
	t.Run("an act a restart lost", func(t *testing.T) {
		h, _ := newMarkHarness(t, delivered)
		h.noted(ownNote(armAt.Add(-time.Hour)))
		h.seed(t, UnstickState{InFlight: armAt.Add(-time.Hour)})
		noTurn(h)
		h.stop()
		pass(t, h.w)
		d := h.state(t).DroppedWake
		if d == nil || d.Why != DropTurnUnknown || d.StoppedAt.Before(armAt) {
			t.Fatalf("mark = %+v, want %s, dated at the recovery", d, DropTurnUnknown)
		}
	})
}

// A mark stays as long as nothing shows a later turn, over days and restarts,
// and goes once something does. The transcript is read again only when it has
// changed.
func TestAMarkStaysUntilATurnRan(t *testing.T) {
	var reads int
	keep := readTurnAfter
	readTurnAfter = func(path, id string, at time.Time) (sources.TurnAfter, error) {
		reads++
		return keep(path, id, at)
	}
	t.Cleanup(func() { readTurnAfter = keep })

	h, _ := newMarkHarness(t, delivered)
	mark := DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt, Why: "a-word-from-later"}
	h.seed(t, UnstickState{DroppedWake: &mark})
	h.stop()
	for range 3 {
		pass(t, h.w)
	}
	h.wantMark(t, mark.Why, mark.StoppedAt, "turn-1", false)
	if reads != 1 {
		t.Fatalf("an unchanged transcript was read %d times in one run, want once", reads)
	}
	lines := len(recordLines(t, h.home))
	h.restart(delivered, armAt.Add(72*time.Hour))
	h.run()
	h.add(t, harnessNote)
	pass(t, h.w)
	h.wantMark(t, mark.Why, mark.StoppedAt, "turn-1", false)
	if len(recordLines(t, h.home)) == lines {
		t.Fatal("the pass after the restart recorded nothing")
	}
	h.write(h.transcript(sessA), "")
	h.open(sessA, "toolu_1 Bash")
	h.add(t, laterTurn...)
	pass(t, h.w)
	h.wantNoMark(t)
	if reqs := h.f.requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v, want no act because of a mark", reqs)
	}
}

// A stop after the mark's owes a wake of its own, which takes the mark's place.
func TestANewOwedWakeReplacesTheMark(t *testing.T) {
	mark := func() *DroppedWake {
		return &DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt.Add(-time.Minute), Why: DropTooOld}
	}
	at := armAt.Add(90 * time.Second)
	t.Run("an act's", func(t *testing.T) {
		h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
			return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: at, TurnID: "turn-1"}
		})
		st := h.state(t)
		st.DroppedWake = mark()
		h.seed(t, st)
		pass(t, h.w)
		h.waitAct(t)
		h.stop()
		pass(t, h.w)
		if st := h.state(t); st.DroppedWake != nil || st.PendingWake == nil || !st.PendingWake.StoppedAt.Equal(at) {
			t.Fatalf("mark = %+v, owed = %+v, want the new stop's wake alone", st.DroppedWake, st.PendingWake)
		}
	})
	t.Run("a lost act's", func(t *testing.T) {
		h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult { return UnstickResult{State: "open-elsewhere"} })
		h.noted(ownNote(armAt))
		h.seed(t, UnstickState{DroppedWake: mark(), InFlight: armAt})
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		pass(t, h.w)
		if st := h.state(t); st.DroppedWake != nil || st.PendingWake == nil || !st.PendingWake.StoppedAt.Equal(armAt) {
			t.Fatalf("mark = %+v, owed = %+v, want the new stop's wake alone", st.DroppedWake, st.PendingWake)
		}
	})
}

// A finished or gone session is watched on, and the watcher with it, while its
// state says its work was cut and its instance is there. Nothing is written
// about it again until then.
func TestAMarkedSessionIsWatchedWhileItsInstanceIsThere(t *testing.T) {
	mark := UnstickState{DroppedWake: &DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}}
	unreadable := func(t *testing.T, h *actHarness) { seedFile(t, h.home, sessA+".json", "{") }
	seeded := func(st UnstickState) func(*testing.T, *actHarness) {
		return func(t *testing.T, h *actHarness) { h.seed(t, st) }
	}
	ends := map[string]func(*actHarness){"finished": (*actHarness).finish, "gone": (*actHarness).goAway}
	for name, c := range map[string]struct {
		state func(*testing.T, *actHarness)
		kept  bool
	}{
		"a mark":                   {seeded(mark), true},
		"a state nobody can read":  {unreadable, true},
		"a state with neither":     {seeded(UnstickState{Attempts: 1}), false},
		"no state":                 {func(t *testing.T, h *actHarness) { _ = RemoveUnstickState(h.home, sessA) }, false},
		"an owed wake, dropped so": {seeded(UnstickState{PendingWake: owed()}), true},
	} {
		for end, set := range ends {
			t.Run(name+", "+end, func(t *testing.T) {
				h, instance := newMarkHarness(t, delivered)
				c.state(t, h)
				set(h)
				pass(t, h.w)
				if got := len(watchedIDs(t, h.home)) == 1 && exists(statePath(h)); got != c.kept {
					t.Fatalf("kept %v, want %v", got, c.kept)
				}
				if !c.kept {
					return
				}
				lines := func() (n int) {
					for _, l := range recordLines(t, h.home) {
						if l["session"] == sessA {
							n++
						}
					}
					return n
				}
				before := lines()
				pass(t, h.w)
				pass(t, h.w)
				if got := lines(); got != before {
					t.Fatalf("later passes wrote %d lines about it, want none", got-before)
				}
				if len(watchedIDs(t, h.home)) != 1 || !exists(statePath(h)) {
					t.Fatal("a later pass let the session go")
				}
				if err := os.Remove(instance); err != nil {
					t.Fatal(err)
				}
				pass(t, h.w)
				if len(watchedIDs(t, h.home)) != 0 || exists(statePath(h)) {
					t.Fatal("the instance is gone, and its marker or state is still there")
				}
			})
		}
	}
	// A pass drops the wake of a session it reads finished, so one is still
	// owed here only when the pass couldn't write that down.
	t.Run("a wake still owed", func(t *testing.T) {
		h, instance := newMarkHarness(t, delivered)
		h.seed(t, UnstickState{PendingWake: owed()})
		if !h.w.keepsWatching(Marker{SessionID: sessA, Instance: instance}) {
			t.Fatal("the session would be let go")
		}
	})
	t.Run("an instance that can't be looked at", func(t *testing.T) {
		h, instance := newMarkHarness(t, delivered)
		h.seed(t, mark)
		h.finish()
		parent := filepath.Dir(instance)
		if err := os.Chmod(parent, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
		if _, err := os.Lstat(instance); err == nil {
			t.Skip("this user can look into a folder of mode 0")
		}
		pass(t, h.w)
		if len(watchedIDs(t, h.home)) != 1 || !exists(statePath(h)) {
			t.Fatal("the session was let go on a look that failed")
		}
	})
	t.Run("an act not settled", func(t *testing.T) {
		release := make(chan struct{})
		h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
			<-release
			return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
		})
		pass(t, h.w)
		h.finish()
		pass(t, h.w)
		if len(watchedIDs(t, h.home)) != 1 || h.state(t).InFlight.IsZero() {
			t.Fatal("a session with an act under way was let go")
		}
		close(release)
		h.waitAct(t)
		pass(t, h.w)
		h.wantMark(t, DropFinished, armAt, "turn-1", false)
	})
}

// Another dispatch's instance at the session's path isn't its own, and nothing
// is kept for that. One the watcher can't be sure about is.
func TestAMarkedSessionGoesWhenItsInstanceIsRetaken(t *testing.T) {
	for _, retaken := range []bool{true, false} {
		t.Run(fmt.Sprint(retaken), func(t *testing.T) {
			h, instance := newMarkHarness(t, delivered)
			var asked []Marker
			h.w.cfg.InstanceRetaken = func(m Marker) bool {
				asked = append(asked, m)
				return retaken
			}
			h.seed(t, UnstickState{DroppedWake: &DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}})
			h.stop()
			pass(t, h.w)
			if len(asked) != 0 || len(watchedIDs(t, h.home)) != 1 {
				t.Fatalf("a session still listed was let go or asked about: %v", asked)
			}
			h.finish()
			pass(t, h.w)
			if kept := len(watchedIDs(t, h.home)) == 1 && exists(statePath(h)); kept == retaken {
				t.Fatalf("kept %v with the instance retaken %v", kept, retaken)
			}
			if len(asked) != 1 || asked[0].SessionID != sessA || asked[0].Instance != instance {
				t.Fatalf("asked about %+v, want sessA once", asked)
			}
		})
	}
}

// With the marker's own instance gone or retaken, another one of the session's
// decides, and one nobody can tell about counts as there. It is asked about
// only when the state holds something open or can't be read. A state that can't
// be read is reported only when the session is kept.
func TestAnotherInstanceKeepsTheSession(t *testing.T) {
	const unreadState, untold = "the unstick state of session", "couldn't look at it"
	for name, c := range map[string]struct {
		retaken bool
		state   string
		there   bool
		err     error
		kept    bool
		logs    []string
	}{
		"gone, another there":                      {there: true, kept: true},
		"retaken, another there":                   {retaken: true, there: true, kept: true},
		"gone, no other":                           {},
		"retaken, no other":                        {retaken: true},
		"gone, nobody can tell":                    {err: errors.New(untold), kept: true, logs: []string{untold}},
		"an unreadable state, another there":       {state: "{", there: true, kept: true, logs: []string{unreadState}},
		"an unreadable state, no other":            {state: "{"},
		"an unreadable state, and nobody can tell": {state: "{", err: errors.New(untold), kept: true, logs: []string{untold, unreadState}},
	} {
		t.Run(name, func(t *testing.T) {
			h, instance := newMarkHarness(t, delivered)
			var log strings.Builder
			asked := 0
			h.w.cfg.Log = &log
			h.w.cfg.InstanceRetaken = func(Marker) bool { return c.retaken }
			h.w.cfg.OtherInstance = func(Marker) (bool, error) { asked++; return c.there, c.err }
			m := Marker{SessionID: sessA, Instance: instance}
			if !c.retaken {
				if err := os.Remove(instance); err != nil {
					t.Fatal(err)
				}
			}
			h.seed(t, UnstickState{Attempts: 1})
			if h.w.keepsWatching(m) || asked != 0 {
				t.Fatalf("a session with nothing open was kept or asked about (%d times)", asked)
			}
			h.seed(t, UnstickState{PendingWake: owed()})
			if c.state != "" {
				seedFile(t, h.home, sessA+".json", c.state)
			}
			for range 2 {
				if got := h.w.keepsWatching(m); got != c.kept {
					t.Fatalf("kept %v, want %v", got, c.kept)
				}
			}
			if got := strings.Count(log.String(), "\n"); got != len(c.logs) {
				t.Errorf("%d log lines, want %d: %q", got, len(c.logs), log.String())
			}
			for _, want := range c.logs {
				if !strings.Contains(log.String(), want) {
					t.Errorf("log = %q, want %q in it", log.String(), want)
				}
			}
		})
	}
}

// An act whose outcome isn't settled keeps the session although no act is under
// way, as when the pass that would have settled it couldn't write the state.
func TestAnUnsettledActKeepsTheSession(t *testing.T) {
	h, _ := newMarkHarness(t, delivered)
	marker := func() Marker {
		ms, errs := ReadMarkers(hostdir.ObserverWatchedDir(h.home))
		if len(ms) != 1 || len(errs) != 0 {
			t.Fatalf("markers %v, %v", ms, errs)
		}
		return ms[0]
	}
	h.seed(t, UnstickState{InFlight: armAt})
	if !h.w.keepsWatching(marker()) {
		t.Fatal("a session with an unsettled act was let go")
	}
	h.seed(t, UnstickState{})
	if h.w.keepsWatching(marker()) {
		t.Fatal("a session with nothing owed was kept")
	}
}

// An act still under way when the instance goes writes its outcome first, so no
// state is left behind with no marker.
func TestAnActUnderWayLeavesNoStateBehind(t *testing.T) {
	release := make(chan struct{})
	h, instance := newMarkHarness(t, func(UnstickRequest) UnstickResult {
		<-release
		return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
	})
	pass(t, h.w)
	h.finish()
	if err := os.Remove(instance); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if len(watchedIDs(t, h.home)) != 1 {
		t.Fatal("the session was let go with an act under way")
	}
	close(release)
	h.waitAct(t)
	pass(t, h.w)
	pass(t, h.w)
	if ids := watchedIDs(t, h.home); len(ids) != 0 || exists(statePath(h)) {
		t.Fatalf("left behind: markers %v, a state %v", ids, exists(statePath(h)))
	}
}

// An act a restart lost is owed nothing once a turn that began after it has
// ended by itself. Anything less leaves it possible that a stop cut the session
// off: the act's own, or a second one after its wake.
func TestALostActOwesNothingAfterATurnEnded(t *testing.T) {
	turn := []string{laterTurn[0], strings.Replace(laterTurn[1], `"content"`, `"stop_reason":"end_turn","content"`, 1)}
	seeded := func(t *testing.T) *actHarness {
		h, _ := newMarkHarness(t, delivered)
		h.noted(ownNote(armAt.Add(-time.Hour)))
		h.seed(t, UnstickState{Class: ClassPermissionPrompt, InFlight: armAt.Add(-time.Hour)})
		h.finish()
		return h
	}
	lost := func(t *testing.T, h *actHarness) bool {
		lines := decisionLines(t, h.home, sessA)
		return len(lines) > 0 && lines[0]["reason"] == string(WhyOutcomeLost)
	}
	t.Run("a turn, finished", func(t *testing.T) {
		h := seeded(t)
		h.add(t, turn...)
		pass(t, h.w)
		if ids := watchedIDs(t, h.home); len(ids) != 0 || exists(statePath(h)) || !lost(t, h) {
			t.Fatalf("markers %v, a state %v, an outcome-lost line %v", ids, exists(statePath(h)), lost(t, h))
		}
	})
	t.Run("a turn that ended, stopped", func(t *testing.T) {
		h := seeded(t)
		h.add(t, turn...)
		h.stop()
		pass(t, h.w)
		h.wantNoMark(t)
		if reqs := h.f.requests(); len(reqs) != 0 || !lost(t, h) {
			t.Fatalf("requests = %+v, an outcome-lost line %v", reqs, lost(t, h))
		}
	})
	t.Run("a turn cut off, stopped", func(t *testing.T) {
		h := seeded(t)
		h.add(t, laterTurn...)
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "turn-2" {
			t.Fatalf("requests = %+v, want the owed wake of the turn cut off", reqs)
		}
	})
	t.Run("no turn, finished", func(t *testing.T) {
		h := seeded(t)
		h.add(t, harnessNote, turn[1])
		pass(t, h.w)
		h.wantMark(t, DropFinished, armAt.Add(-time.Hour), "turn-2", false)
		if lost(t, h) {
			t.Fatal("the outcome was called lost with no turn shown")
		}
	})
}

// A lost act that was finishing an owed wake may have delivered it and stopped
// the session again. The wake is then owed for the turn that second stop cut,
// and in every other case it stays the one it was.
func TestALostFinishingActOwesTheTurnItCut(t *testing.T) {
	ended := strings.Replace(laterTurn[1], `"content"`, `"stop_reason":"end_turn","content"`, 1)
	for name, c := range map[string]struct {
		lines []string
		turn  string
		at    time.Time
	}{
		"nothing since":        {nil, "turn-1", owed().StoppedAt},
		"an unanswered prompt": {laterTurn[:1], "turn-1", owed().StoppedAt},
		"a turn that ended":    {[]string{laterTurn[0], ended}, "turn-1", owed().StoppedAt},
		"a turn cut off":       {laterTurn, "turn-2", armAt.Add(-time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			h.stop()
			h.add(t, c.lines...)
			pw := owed()
			pw.RefusedAt, pw.Class = armAt, ClassQuestionDialog
			st := UnstickState{InFlight: armAt.Add(-time.Minute), PendingWake: pw}
			h.noted(ownNote(st.InFlight))
			lines := h.w.recoverLostAct(testMarker(sessA), ClassFinished, &st, armAt)
			got := st.PendingWake
			if got == nil || got.TurnID != c.turn || !got.StoppedAt.Equal(c.at) || got.Class != pw.Class || len(lines) != 0 {
				t.Fatalf("owed %+v, lines %v; want turn %s stopped at %v", got, lines, c.turn, c.at)
			}
			if kept := !got.RefusedAt.IsZero(); kept != (c.turn == "turn-1") {
				t.Fatalf("the refusal of the earlier wake kept: %v", kept)
			}
		})
	}
}

// What a state holds about a stop, against what the transcript shows since,
// through whole passes on a host that doesn't act. Unless the session is running,
// no turn a lost act may have cut off goes without an owed wake, a mark or its
// in_flight. The turn cut off in the rows with no in_flight wasn't cut by an
// act, and it ends the older stop's mark. The rows are for a session whose stop
// note is the lost act's own. With no note, a mark that says turn-unproven takes
// the place of every new wake and every other new mark.
func TestWhatIsKeptOfACutSession(t *testing.T) {
	ended := strings.Replace(laterTurn[1], `"content"`, `"stop_reason":"end_turn","content"`, 1)
	began := armAt.Add(-time.Minute)
	since := []struct {
		name  string
		lines []string
	}{
		{"no turn", nil},
		{"a turn that ended", []string{laterTurn[0], ended}},
		{"a turn cut off", laterTurn},
		{"can't tell", []string{harnessNote, ended}},
	}
	mark := func() *DroppedWake {
		return &DroppedWake{StoppedAt: owed().StoppedAt, TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}
	}
	// when names a stop: the older one, or the lost act's.
	when := func(at time.Time) string {
		switch {
		case at.Equal(owed().StoppedAt):
			return "old"
		case at.Equal(began):
			return "new"
		}
		return at.String()
	}
	// say names what is kept.
	say := func(t *testing.T, h *actHarness) string {
		if len(watchedIDs(t, h.home)) == 0 && !exists(statePath(h)) {
			return "let go"
		}
		st, out := h.state(t), []string{}
		if !st.InFlight.IsZero() {
			out = append(out, "in_flight")
		}
		if p := st.PendingWake; p != nil {
			out = append(out, "owed "+p.TurnID+" "+when(p.StoppedAt))
		}
		if d := st.DroppedWake; d != nil {
			out = append(out, "mark "+d.TurnID+" "+when(d.StoppedAt)+" "+d.Why)
		}
		if len(out) == 0 {
			return "nothing"
		}
		return strings.Join(out, ", ")
	}
	// The columns: stopped, stopped and first seen three days later, finished, gone,
	// running. A finished row whose last turn was cut off can't be told, and
	// everything stays.
	for _, c := range []struct {
		name  string
		state func() UnstickState
		want  [4][5]string
	}{
		{"in_flight", func() UnstickState { return UnstickState{InFlight: began} }, [4][5]string{
			{"owed turn-1 new", "mark turn-1 new too-old", "mark turn-1 new finished", "mark turn-1 new entry-gone", "nothing"},
			{"nothing", "nothing", "let go", "let go", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "in_flight", "mark turn-2 new entry-gone", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "mark turn-2 new finished", "mark turn-2 new entry-gone", "nothing"},
		}},
		{"in_flight and a wake owed", func() UnstickState { return UnstickState{InFlight: began, PendingWake: owed()} }, [4][5]string{
			{"owed turn-1 old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
			{"owed turn-1 old", "nothing", "let go", "let go", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "in_flight, owed turn-1 old", "mark turn-2 new entry-gone", "nothing"},
			{"owed turn-1 old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
		}},
		{"in_flight and a mark", func() UnstickState { return UnstickState{InFlight: began, DroppedWake: mark()} }, [4][5]string{
			{"owed turn-1 new", "mark turn-1 new too-old", "mark turn-1 new finished", "mark turn-1 new entry-gone", "mark turn-1 old too-old"},
			{"nothing", "nothing", "let go", "let go", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "in_flight, mark turn-1 old too-old", "mark turn-2 new entry-gone", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "mark turn-2 new finished", "mark turn-2 new entry-gone", "mark turn-1 old too-old"},
		}},
		{"in_flight, a wake owed and a mark", func() UnstickState {
			return UnstickState{InFlight: began, PendingWake: owed(), DroppedWake: mark()}
		}, [4][5]string{
			{"owed turn-1 old, mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
			{"owed turn-1 old", "nothing", "let go", "let go", "nothing"},
			{"owed turn-2 new", "mark turn-2 new too-old", "in_flight, owed turn-1 old, mark turn-1 old too-old", "mark turn-2 new entry-gone", "nothing"},
			{"owed turn-1 old, mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
		}},
		{"a wake owed", func() UnstickState { return UnstickState{PendingWake: owed()} }, [4][5]string{
			{"owed turn-1 old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
			{"owed turn-1 old", "nothing", "let go", "let go", "nothing"},
			{"owed turn-1 old", "nothing", "owed turn-1 old", "let go", "nothing"},
			{"owed turn-1 old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
		}},
		{"a mark", func() UnstickState { return UnstickState{DroppedWake: mark()} }, [4][5]string{
			{"mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old"},
			{"nothing", "nothing", "let go", "let go", "nothing"},
			{"nothing", "nothing", "mark turn-1 old too-old", "let go", "nothing"},
			{"mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old too-old"},
		}},
		{"a wake owed and a mark", func() UnstickState { return UnstickState{PendingWake: owed(), DroppedWake: mark()} }, [4][5]string{
			{"owed turn-1 old, mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
			{"owed turn-1 old", "nothing", "let go", "let go", "nothing"},
			{"owed turn-1 old", "nothing", "owed turn-1 old, mark turn-1 old too-old", "let go", "nothing"},
			{"owed turn-1 old, mark turn-1 old too-old", "mark turn-1 old too-old", "mark turn-1 old finished", "mark turn-1 old entry-gone", "mark turn-1 old not-stopped"},
		}},
		{"none of them", func() UnstickState { return UnstickState{Attempts: 1} }, [4][5]string{
			{"nothing", "nothing", "let go", "let go", "nothing"},
			{"nothing", "nothing", "let go", "let go", "nothing"},
			{"nothing", "nothing", "nothing", "let go", "nothing"},
			{"nothing", "nothing", "let go", "let go", "nothing"},
		}},
	} {
		for i, s := range since {
			for j, end := range []struct {
				name string
				set  func(*actHarness)
			}{
				{"stopped", (*actHarness).stop}, {"stopped, days later", (*actHarness).stop},
				{"finished", (*actHarness).finish}, {"gone", (*actHarness).goAway}, {"running", (*actHarness).run},
			} {
				row := func(t *testing.T, note StopFacts, want string) {
					h, _ := newMarkHarness(t, delivered)
					if err := Disarm(h.home); err != nil {
						t.Fatal(err)
					}
					h.seed(t, c.state())
					end.set(h)
					if len(s.lines) > 0 {
						h.add(t, s.lines...)
					}
					if j == 1 {
						h.restart(delivered, armAt.Add(72*time.Hour))
					}
					h.noted(note)
					for n := range 2 {
						pass(t, h.w)
						if got := say(t, h); got != want {
							t.Fatalf("after pass %d: %s; want %s", n+1, got, want)
						}
					}
				}
				want := c.want[i][j]
				t.Run(c.name+"/"+s.name+"/"+end.name, func(t *testing.T) { row(t, ownNote(began), want) })
				unproven := want
				if f := strings.Fields(want); len(f) > 2 && f[2] == "new" {
					unproven = "mark " + f[1] + " new " + DropTurnUnproven
				}
				t.Run(c.name+"/"+s.name+"/"+end.name+", no note", func(t *testing.T) {
					row(t, StopFacts{StopNote: NoteFact{Kind: NoteNone}}, unproven)
				})
			}
		}
	}
}

// A lost act may have cut a turn, a second one when it was finishing an owed
// wake, and a transcript that can't be read doesn't rule that out. What is kept
// then doesn't end on that turn once it can be read, only on one after it.
func TestALostActWithNoTranscriptToRead(t *testing.T) {
	began := armAt.Add(-time.Minute)
	finishing := UnstickState{InFlight: began, PendingWake: owed()}
	seeded := func(t *testing.T, st UnstickState) *actHarness {
		h, _ := newMarkHarness(t, delivered)
		h.seed(t, st)
		at := func(d time.Duration, line string) string {
			for _, old := range []time.Duration{48 * time.Hour, 49 * time.Hour} {
				line = strings.Replace(line, armAt.Add(old).Format(time.RFC3339Nano), armAt.Add(d).Format(time.RFC3339Nano), 1)
			}
			return line
		}
		h.add(t, at(-50*time.Second, laterTurn[0]), at(-40*time.Second, laterTurn[1]))
		h.goAway()
		return h
	}
	later := []string{laterTurn[0], strings.NewReplacer("turn-2", "turn-3", `"content"`, `"stop_reason":"end_turn","content"`).Replace(laterTurn[1])}
	// died turns sessA's row into one whose process crashed.
	died := func(t *testing.T, h *actHarness) {
		t.Helper()
		h.stop()
		h.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet}}
		}
		h.write(h.w.cfg.DaemonLog, "[2026-12-07T12:00:00.000Z] [bg] bg settled aaaaaaaa (crashed)\n")
	}
	stays := func(t *testing.T, h *actHarness, turn, why string) {
		t.Helper()
		for range 2 {
			pass(t, h.w)
			if d := h.state(t).DroppedWake; d == nil || d.TurnID != turn || d.Why != why || len(watchedIDs(t, h.home)) != 1 {
				t.Fatalf("mark = %+v, want %s on %q", d, why, turn)
			}
		}
		h.add(t, later...)
		pass(t, h.w)
		if exists(statePath(h)) && h.state(t).DroppedWake != nil {
			t.Fatalf("mark = %+v after a turn ran", h.state(t).DroppedWake)
		}
	}
	unreadable := func(t *testing.T, h *actHarness) {
		t.Helper()
		path := h.transcript(sessA)
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if _, err := os.ReadFile(path); err == nil {
			t.Skip("this user can read a file of mode 0")
		}
		pass(t, h.w)
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		stays(t, h, "", DropTurnUnproven)
	}
	for name, st := range map[string]UnstickState{
		"a wake owed":  finishing,
		"nothing else": {InFlight: began},
		"a mark":       {InFlight: began, DroppedWake: &DroppedWake{StoppedAt: owed().StoppedAt, TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}},
	} {
		t.Run("in the whole pass, gone, "+name, func(t *testing.T) {
			h := seeded(t, st)
			unreadable(t, h)
			if ids := watchedIDs(t, h.home); len(ids) != 0 {
				t.Fatalf("still watching %v after a turn ran", ids)
			}
		})
		t.Run("in the whole pass, its process died, "+name, func(t *testing.T) {
			h := seeded(t, st)
			died(t, h)
			unreadable(t, h)
			if l := lastReading(t, h.home, sessA); l["class"] != string(ClassProcessDied) {
				t.Fatalf("reading = %v, want %s", l, ClassProcessDied)
			}
			if n := len(h.f.requests()); n != 0 {
				t.Fatalf("%d acts, want none", n)
			}
		})
	}
	t.Run("in the one look for a turn", func(t *testing.T) {
		h := seeded(t, finishing)
		keep := readTurnAfter
		readTurnAfter = func(string, string, time.Time) (sources.TurnAfter, error) {
			return sources.TurnAfterUnknown, os.ErrPermission
		}
		t.Cleanup(func() { readTurnAfter = keep })
		pass(t, h.w)
		readTurnAfter = keep
		stays(t, h, "turn-2", DropTurnUnproven)
		if ids := watchedIDs(t, h.home); len(ids) != 0 {
			t.Fatalf("still watching %v after a turn ran", ids)
		}
	})
}

// A lost act that was finishing an owed wake cut the turn that wake started, and
// the transcript's dates don't show the turn: its prompt has none, or the clock
// was set back during the act. The turn id the owed wake holds shows it, and
// would end that wake later. What cut the turn isn't known then, so a mark on the
// last turn takes the wake's place. That the last one ended by itself doesn't
// change it: one before it may have been cut off.
func TestALostFinishingActWithDatesThatMislead(t *testing.T) {
	began := armAt.Add(-time.Minute)
	stamp := func(d time.Duration) string {
		return fmt.Sprintf(`"timestamp":%q,`, armAt.Add(d).Format(time.RFC3339Nano))
	}
	undated := []string{strings.Replace(laterTurn[0], stamp(48*time.Hour), "", 1), strings.Replace(laterTurn[1], stamp(49*time.Hour), stamp(-40*time.Second), 1)}
	setBack := []string{strings.Replace(laterTurn[0], stamp(48*time.Hour), stamp(-30*time.Minute), 1), strings.Replace(laterTurn[1], stamp(49*time.Hour), stamp(-29*time.Minute), 1)}
	ended := func(lines []string) []string {
		return []string{lines[0], strings.Replace(lines[1], `"content"`, `"stop_reason":"end_turn","content"`, 1)}
	}
	seeded := func(t *testing.T, lines []string) *actHarness {
		h, _ := newMarkHarness(t, delivered)
		if err := Disarm(h.home); err != nil {
			t.Fatal(err)
		}
		h.noted(ownNote(began))
		h.seed(t, UnstickState{InFlight: began, PendingWake: owed()})
		h.add(t, lines...)
		return h
	}
	for name, lines := range map[string][]string{"no date": undated, "the clock set back": setBack} {
		if lines[0] == laterTurn[0] || lines[1] == laterTurn[1] {
			t.Fatalf("%s: the dates weren't changed", name)
		}
		t.Run(name+", stopped", func(t *testing.T) {
			h := seeded(t, lines)
			h.stop()
			for range 2 {
				pass(t, h.w)
				h.wantMark(t, DropTurnUnproven, began, "turn-2", false)
			}
		})
		t.Run(name+", gone", func(t *testing.T) {
			h := seeded(t, lines)
			h.goAway()
			for range 2 {
				pass(t, h.w)
				h.wantMark(t, DropTurnUnproven, began, "turn-2", false)
			}
		})
		t.Run(name+", ended by itself", func(t *testing.T) {
			h := seeded(t, ended(lines))
			h.goAway()
			for range 2 {
				pass(t, h.w)
				h.wantMark(t, DropTurnUnproven, began, "turn-2", false)
			}
		})
	}
	t.Run("the clock set back, a clean turn after the cut", func(t *testing.T) {
		h := seeded(t, append(setBack[:2:2], cutPrompt(-28*time.Minute, "u-3", "scheduled"), cutAnswer(-27*time.Minute, "turn-3", "end_turn")))
		h.goAway()
		for range 2 {
			pass(t, h.w)
			h.wantMark(t, DropTurnUnproven, began, "turn-3", false)
		}
	})
	t.Run("the look by turn id fails", func(t *testing.T) {
		h := seeded(t, undated)
		h.goAway()
		keep := readTurnAfter
		readTurnAfter = func(path, id string, at time.Time) (sources.TurnAfter, error) {
			if id == "turn-1" {
				return sources.TurnAfterUnknown, os.ErrPermission
			}
			return keep(path, id, at)
		}
		t.Cleanup(func() { readTurnAfter = keep })
		pass(t, h.w)
		readTurnAfter = keep
		for range 2 {
			pass(t, h.w)
			h.wantMark(t, DropEntryGone, began, "turn-2", false)
		}
	})
}

// What the watcher remembers of a look at the transcript is for that mark and
// that answer: a look that failed is made again, and so is one for a later mark.
func TestALookAtAMarkIsRemembered(t *testing.T) {
	var reads int
	fail := true
	keep := readTurnAfter
	readTurnAfter = func(path, id string, at time.Time) (sources.TurnAfter, error) {
		reads++
		if fail {
			return sources.TurnAfterUnknown, os.ErrPermission
		}
		return keep(path, id, at)
	}
	t.Cleanup(func() { readTurnAfter = keep })
	h, _ := newMarkHarness(t, delivered)
	st := UnstickState{DroppedWake: &DroppedWake{StoppedAt: armAt, TurnID: "turn-1"}}
	m := testMarker(sessA)
	look := func(want int, what string) {
		t.Helper()
		h.w.lookAtMark(m, &st)
		if reads != want {
			t.Fatalf("%s: %d reads, want %d", what, reads, want)
		}
	}
	look(1, "the first look")
	look(2, "after a failed look")
	fail = false
	look(3, "after another")
	look(3, "nothing changed")
	st.DroppedWake.TurnID = "turn-0"
	look(4, "another turn")
	st.DroppedWake.StoppedAt = armAt.Add(time.Minute)
	look(5, "another stop")
}

// A session that finished keeps its mark on a transcript that can't tell, and
// loses it, with its marker, once a turn is shown.
func TestAFinishedSessionsMarkEndsOnATurn(t *testing.T) {
	h, _ := newMarkHarness(t, delivered)
	h.seed(t, UnstickState{PendingWake: owed()})
	h.finish()
	h.add(t, harnessNote, strings.Replace(laterTurn[1], `"content"`, `"stop_reason":"end_turn","content"`, 1))
	pass(t, h.w)
	pass(t, h.w)
	h.wantMark(t, DropFinished, owed().StoppedAt, "turn-1", false)
	h.add(t, laterTurn[0], strings.Replace(laterTurn[1], `"content"`, `"stop_reason":"end_turn","content"`, 1))
	pass(t, h.w)
	if ids := watchedIDs(t, h.home); len(ids) != 0 {
		t.Fatalf("still watching %v after a turn ran", ids)
	}
}

// A move to a new id carries the mark and the owed wake along, and what the new
// id's own state holds isn't lost under it: where both hold something, the side
// with the later confirmed stop wins, with all it holds.
func TestAMoveKeepsTheLaterStopsMark(t *testing.T) {
	early, late, last := armAt.Add(-3*time.Hour), armAt.Add(-2*time.Hour), armAt.Add(-time.Hour)
	mark := func(at time.Time) *DroppedWake {
		return &DroppedWake{StoppedAt: at, TurnID: "turn-1", DroppedAt: at, Why: DropTooOld}
	}
	owe := func(at time.Time) *PendingWake {
		return &PendingWake{StoppedAt: at, TurnID: "turn-1", Class: ClassPermissionPrompt}
	}
	unsure := func(p *PendingWake) *PendingWake { p.UnconfirmedStop = true; return p }
	for name, c := range map[string]struct {
		moved, there UnstickState
		mark, owed   time.Time
	}{
		"only the moved one":                          {UnstickState{DroppedWake: mark(early)}, UnstickState{}, early, time.Time{}},
		"only the one there":                          {UnstickState{}, UnstickState{DroppedWake: mark(early)}, early, time.Time{}},
		"an owed wake there":                          {UnstickState{}, UnstickState{PendingWake: owe(early)}, time.Time{}, early},
		"both, the moved one later":                   {UnstickState{DroppedWake: mark(late)}, UnstickState{PendingWake: owe(early)}, late, time.Time{}},
		"both, the one there later":                   {UnstickState{DroppedWake: mark(early)}, UnstickState{PendingWake: owe(late)}, time.Time{}, late},
		"both at once, the moved one":                 {UnstickState{DroppedWake: mark(late)}, UnstickState{PendingWake: owe(late)}, late, time.Time{}},
		"both states hold both, the moved ones later": {UnstickState{DroppedWake: mark(late), PendingWake: owe(last)}, UnstickState{DroppedWake: mark(early), PendingWake: owe(late)}, late, last},
		"both states hold both, those there later":    {UnstickState{DroppedWake: mark(early), PendingWake: owe(late)}, UnstickState{DroppedWake: mark(late), PendingWake: owe(last)}, late, last},
		"both entries moved, none there":              {UnstickState{DroppedWake: mark(early), PendingWake: unsure(owe(late))}, UnstickState{}, early, late},
		"both entries there, none moved":              {UnstickState{}, UnstickState{DroppedWake: mark(early), PendingWake: unsure(owe(late))}, early, late},
		"the later confirmed stop there":              {UnstickState{DroppedWake: mark(early), PendingWake: unsure(owe(last))}, UnstickState{PendingWake: owe(late)}, time.Time{}, late},
		"the later confirmed stop moved":              {UnstickState{PendingWake: owe(late)}, UnstickState{DroppedWake: mark(early), PendingWake: unsure(owe(last))}, time.Time{}, late},
		"an unconfirmed later one there":              {UnstickState{DroppedWake: mark(early)}, UnstickState{PendingWake: unsure(owe(late))}, early, time.Time{}},
		"an unconfirmed later one moved":              {UnstickState{PendingWake: unsure(owe(late))}, UnstickState{DroppedWake: mark(early)}, early, time.Time{}},
		"a mark beside an unconfirmed wake, moved":    {UnstickState{DroppedWake: mark(late), PendingWake: unsure(owe(last))}, UnstickState{PendingWake: owe(early)}, late, last},
		"a mark beside an unconfirmed wake, there":    {UnstickState{PendingWake: owe(early)}, UnstickState{DroppedWake: mark(late), PendingWake: unsure(owe(last))}, late, last},
		"neither confirmed, the later there":          {UnstickState{PendingWake: unsure(owe(early))}, UnstickState{PendingWake: unsure(owe(late))}, time.Time{}, late},
		"neither confirmed, the later moved":          {UnstickState{PendingWake: unsure(owe(late))}, UnstickState{PendingWake: unsure(owe(early))}, time.Time{}, late},
		"neither":                                     {UnstickState{}, UnstickState{}, time.Time{}, time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			c.moved.Attempts, c.there.Attempts = 2, 7
			for id, st := range map[string]UnstickState{sessA: c.moved, sessB: c.there} {
				st.Updated = armAt
				if err := WriteUnstickState(home, id, st); err != nil {
					t.Fatal(err)
				}
			}
			if err := moveUnstickState(home, sessA, sessB); err != nil {
				t.Fatal(err)
			}
			st := dialogState(t, home, sessB)
			var gotMark, gotOwed time.Time
			if st.DroppedWake != nil {
				gotMark = st.DroppedWake.StoppedAt
			}
			if st.PendingWake != nil {
				gotOwed = st.PendingWake.StoppedAt
			}
			if !gotMark.Equal(c.mark) || !gotOwed.Equal(c.owed) || st.Attempts != 2 {
				t.Fatalf("mark %v, owed %v, attempts %d; want %v, %v and the moved state's 2", gotMark, gotOwed, st.Attempts, c.mark, c.owed)
			}
			if exists(filepath.Join(UnstickDir(home), sessA+".json")) {
				t.Fatal("the old id still has a state")
			}
		})
	}
	t.Run("nothing to move", func(t *testing.T) {
		home := testHome(t)
		if err := WriteUnstickState(home, sessB, UnstickState{DroppedWake: mark(early), Attempts: 7, Updated: armAt}); err != nil {
			t.Fatal(err)
		}
		if err := moveUnstickState(home, sessA, sessB); err != nil {
			t.Fatal(err)
		}
		if st := dialogState(t, home, sessB); st.DroppedWake == nil || st.Attempts != 7 {
			t.Fatalf("a move with nothing to move changed the state there: %+v", st)
		}
	})
}

// Whether a stop was confirmed is for the watcher alone: it doesn't change
// whether the mark, or the owed wake, still counts.
func TestStandingIgnoresAnUnconfirmedStop(t *testing.T) {
	for _, after := range []sources.TurnAfter{sources.NoLineAfter, sources.TurnRanAfter, sources.TurnAfterUnknown, sources.TurnCutAfter, sources.TurnInterruptedAfter} {
		for _, err := range []error{nil, os.ErrPermission} {
			if got, want := (DroppedWake{UnconfirmedStop: true}).Standing(after, err), (DroppedWake{}).Standing(after, err); got != want {
				t.Errorf("a mark on %v, %v: %v, want %v", after, err, got, want)
			}
			if got, want := (PendingWake{UnconfirmedStop: true}).Standing(after, err), (PendingWake{}).Standing(after, err); got != want {
				t.Errorf("an owed wake on %v, %v: %v, want %v", after, err, got, want)
			}
		}
	}
}
