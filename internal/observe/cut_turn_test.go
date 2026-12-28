package observe

import (
	"fmt"
	"testing"
	"time"
)

// cutLine is a transcript line written d after armAt.
func cutLine(d time.Duration, kind, id, rest string) string {
	return fmt.Sprintf(`{"type":%q,"uuid":%q,"timestamp":%q,%s}`, kind, id, armAt.Add(d).Format(time.RFC3339Nano), rest)
}

func cutPrompt(d time.Duration, id, origin string) string {
	return cutLine(d, "user", id, fmt.Sprintf(`"turnOrigin":%q,"message":{"role":"user","content":"go on"}`, origin))
}

func cutAnswer(d time.Duration, id, stopReason string) string {
	return cutLine(d, "assistant", id, fmt.Sprintf(`"message":{"role":"assistant","model":"a-model","stop_reason":%q,"content":[{"type":"text","text":"done"}]}`, stopReason))
}

// What followed the start of a lost act, which began a minute before armAt: a
// person's turn that was cut off, the marker of an interruption, and a
// keep-alive's turn that ended well.
var (
	cutHuman    = []string{cutPrompt(-50*time.Second, "u-2", "human"), cutAnswer(-45*time.Second, "turn-2", "tool_use")}
	cutMarker   = cutLine(-40*time.Second, "user", "u-3", `"message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}`)
	cleanByTime = []string{cutPrompt(-30*time.Second, "u-4", "scheduled"), cutAnswer(-20*time.Second, "turn-4", "end_turn")}
)

func cutLines(parts ...[]string) (lines []string) {
	for _, p := range parts {
		lines = append(lines, p...)
	}
	return lines
}

// lostActStates are what a state can hold beside a lost act's in_flight.
func lostActStates(began time.Time) map[string]func() UnstickState {
	return map[string]func() UnstickState{
		"nothing else": func() UnstickState { return UnstickState{InFlight: began} },
		"a wake owed":  func() UnstickState { return UnstickState{InFlight: began, PendingWake: owed()} },
		"a mark": func() UnstickState {
			return UnstickState{InFlight: began, DroppedWake: &DroppedWake{StoppedAt: owed().StoppedAt, TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}}
		},
	}
}

// A keep-alive's turn that ended well doesn't hide a turn a lost act may have
// cut off before it: the session is owed a wake, or keeps a mark.
func TestACleanTurnDoesntHideTheOneALostActCut(t *testing.T) {
	began := armAt.Add(-time.Minute)
	for name, state := range lostActStates(began) {
		seeded := func(t *testing.T) *actHarness {
			h, _ := newMarkHarness(t, delivered)
			h.seed(t, state())
			h.add(t, cutLines(cutHuman, cleanByTime)...)
			return h
		}
		t.Run(name+", stopped", func(t *testing.T) {
			h := seeded(t)
			h.stop()
			pass(t, h.w)
			h.waitAct(t)
			if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "turn-4" || !reqs[0].StoppedAt.Equal(began) {
				t.Fatalf("requests = %+v, want one wake for the turn cut off", reqs)
			}
		})
		t.Run(name+", gone", func(t *testing.T) {
			h := seeded(t)
			h.goAway()
			for range 2 {
				pass(t, h.w)
				h.wantMark(t, DropEntryGone, began, "turn-4", false)
			}
		})
	}
}

// A turn a person interrupted, with a keep-alive's after it that ended well, is
// owed no wake. A stop may leave the same lines, so a mark keeps the session
// until a turn shows that it went on.
func TestAnInterruptedTurnKeepsAMarkAndIsOwedNoWake(t *testing.T) {
	began := armAt.Add(-time.Minute)
	for shape, lines := range map[string][]string{
		"interrupted":                  cutLines(cutHuman, []string{cutMarker}, cleanByTime),
		"interrupted before an answer": cutLines(cutHuman[:1], []string{cutMarker}, cleanByTime),
	} {
		for name, state := range lostActStates(began) {
			for row, set := range map[string]func(*actHarness){"stopped": (*actHarness).stop, "finished": (*actHarness).finish, "gone": (*actHarness).goAway} {
				t.Run(shape+", "+name+", "+row, func(t *testing.T) {
					h, _ := newMarkHarness(t, delivered)
					h.seed(t, state())
					set(h)
					h.add(t, lines...)
					kept := func(after string) {
						t.Helper()
						h.wantMark(t, DropTurnUnproven, began, "turn-4", false)
						if n, ids := len(h.f.requests()), watchedIDs(t, h.home); n != 0 || len(ids) != 1 {
							t.Fatalf("after %s: %d acts, markers %v; want none, and the session watched", after, n, ids)
						}
					}
					pass(t, h.w)
					kept("the first pass")
					lost := func() (n int) {
						for _, l := range decisionLines(t, h.home, sessA) {
							if l["reason"] == string(WhyOutcomeLost) {
								n++
							}
						}
						return n
					}
					if n := lost(); n != 1 {
						t.Fatalf("%d lines say the outcome is lost, want one", n)
					}
					first := *h.state(t).DroppedWake
					pass(t, h.w)
					kept("a second pass")
					if again := *h.state(t).DroppedWake; again != first {
						t.Fatalf("a second pass changed the mark from %+v to %+v", first, again)
					}
					if n := lost(); n != 1 {
						t.Fatalf("%d lines say the outcome is lost after a second pass, want the one", n)
					}
					h.add(t, cutPrompt(time.Second, "u-5", "scheduled"), cutAnswer(2*time.Second, "turn-5", "end_turn"))
					pass(t, h.w)
					kept("another keep-alive's turn")
				})
			}
			for _, origin := range []string{"human", "sdk"} {
				t.Run(shape+", "+name+", then a turn by "+origin, func(t *testing.T) {
					h, _ := newMarkHarness(t, delivered)
					h.seed(t, state())
					h.add(t, lines...)
					h.goAway()
					pass(t, h.w)
					h.wantMark(t, DropTurnUnproven, began, "turn-4", false)
					h.add(t, cutPrompt(time.Second, "u-5", origin), cutAnswer(2*time.Second, "turn-5", "end_turn"))
					pass(t, h.w)
					if ids := watchedIDs(t, h.home); len(ids) != 0 || exists(statePath(h)) {
						t.Fatalf("left behind: markers %v, a state %v", ids, exists(statePath(h)))
					}
				})
			}
		}
	}
}

// An interruption with nothing after it stays as it was: the session is owed a
// wake, since a stop may have left it.
func TestAnInterruptionAtTheEndIsOwedAWake(t *testing.T) {
	began := armAt.Add(-time.Minute)
	for name, c := range map[string]struct {
		state UnstickState
		lines []string
		turn  string
		at    time.Time
	}{
		"nothing else":                    {UnstickState{InFlight: began}, cutLines(cutHuman, []string{cutMarker}), "u-3", began},
		"a wake owed":                     {UnstickState{InFlight: began, PendingWake: owed()}, cutLines(cutHuman, []string{cutMarker}), "u-3", began},
		"a wake owed, before an answer":   {UnstickState{InFlight: began, PendingWake: owed()}, cutLines(cutHuman[:1], []string{cutMarker}), "turn-1", owed().StoppedAt},
		"nothing else, without an answer": {UnstickState{InFlight: began}, cutLines(cutHuman[:1], []string{cutMarker}), "u-3", began},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			h.stop()
			h.add(t, c.lines...)
			st := c.state
			lines := h.w.recoverLostAct(testMarker(sessA), ClassFinished, &st, armAt)
			if p := st.PendingWake; p == nil || p.TurnID != c.turn || !p.StoppedAt.Equal(c.at) || len(lines) != 0 {
				t.Fatalf("owed %+v, lines %v; want turn %s stopped at %v", p, lines, c.turn, c.at)
			}
		})
	}
}
