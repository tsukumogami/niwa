package observe

import (
	"testing"
	"time"
)

// The tests in this file cover a niwa stop that stands, as Config.StopStanding
// tells it: a wake the observer owes the session is dropped, and no act starts.

// standingWords is each word a standing stop gives, with its decision.
var standingWords = map[DecisionReason]Decision{
	WhyStoppedOnPurpose:   DecisionLeave,
	WhyReleaseUnknown:     DecisionCantTell,
	WhyStopNoteUnreadable: DecisionCantTell,
}

// linesFor are sessA's decision lines naming why.
func linesFor(t *testing.T, home string, why DecisionReason) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range decisionLines(t, home, sessA) {
		if l["reason"] == string(why) {
			out = append(out, l)
		}
	}
	return out
}

// standing makes the harness's watcher read a standing stop with word why.
func (h *actHarness) standing(why DecisionReason) {
	h.w.cfg.StopStanding = func(m Marker, _ time.Time) DecisionReason {
		if m.SessionID != sessA {
			return ""
		}
		return why
	}
}

// A session the observer stopped and owes a wake, which somebody then stops
// with niwa stop, is never woken: the next pass drops the wake and says why,
// and no later pass sends one, in the same process, or after a
// restart of the observer and the machine.
func TestAnOwedWakeIsDroppedOnAStandingStop(t *testing.T) {
	for why, decision := range standingWords {
		for _, restart := range []bool{false, true} {
			for _, armed := range []bool{true, false} {
				name := string(why)
				if restart {
					name += "/after a restart"
				}
				if !armed {
					name += "/disarmed"
				}
				t.Run(name, func(t *testing.T) {
					owes := func(UnstickRequest) UnstickResult {
						return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: armAt.Add(90 * time.Second), TurnID: "turn-1"}
					}
					h := newActHarness(t, owes, nil)
					// The first pass stops the session and owes it a wake.
					pass(t, h.w)
					h.waitAct(t)
					h.stop()
					h.standing(why)
					if restart {
						// The first process settles the act's outcome as it
						// would have before it ended.
						pw := PendingWake{StoppedAt: armAt.Add(90 * time.Second), TurnID: "turn-1", Class: ClassPermissionPrompt}
						if err := WriteUnstickState(h.home, sessA, UnstickState{PendingWake: &pw, Updated: armAt}); err != nil {
							t.Fatal(err)
						}
						h.w.cfg.BootTime = func() (time.Time, error) { return armAt.Add(5 * time.Minute), nil }
						h.restart(delivered, armAt.Add(10*time.Minute))
					}
					if !armed {
						if err := Disarm(h.home); err != nil {
							t.Fatal(err)
						}
					}
					for range 10 {
						pass(t, h.w)
					}
					for _, r := range h.f.requests() {
						if r.Finish {
							t.Fatalf("the owed wake was sent: %+v", r)
						}
					}
					lines := linesFor(t, h.home, why)
					if len(lines) != 1 || lines[0]["decision"] != string(decision) {
						t.Fatalf("lines = %v, want one %s %s", decisionLines(t, h.home, sessA), decision, why)
					}
					if st, err := ReadUnstickState(h.home, sessA); err == nil && st.PendingWake != nil {
						t.Fatalf("the owed wake was kept: %+v", st)
					}
				})
			}
		}
	}
}

// A wake that is stale too is dropped for the stop, which is what a person
// asked for.
func TestAStandingStopIsNamedBeforeAStaleWake(t *testing.T) {
	h := newActHarness(t, delivered, nil)
	pw := PendingWake{StoppedAt: armAt.Add(-PendingWakeMaxAge), TurnID: "turn-1", Class: ClassPermissionPrompt}
	if err := WriteUnstickState(h.home, sessA, UnstickState{PendingWake: &pw, Updated: armAt}); err != nil {
		t.Fatal(err)
	}
	h.stop()
	h.standing(WhyStoppedOnPurpose)
	pass(t, h.w)
	if len(linesFor(t, h.home, WhyStoppedOnPurpose)) != 1 || len(linesFor(t, h.home, WhyWakeStale)) != 0 {
		t.Errorf("lines = %v, want stopped-on-purpose and no wake-stale", decisionLines(t, h.home, sessA))
	}
}

// An act retask refused for a standing stop leaves no wake owed, even when it
// had stopped the session: the stop landed between its two checks.
func TestAnActRefusedForAStandingStopOwesNoWake(t *testing.T) {
	for why, decision := range standingWords {
		t.Run(string(why), func(t *testing.T) {
			h := newActHarness(t, func(UnstickRequest) UnstickResult {
				return UnstickResult{State: "refused", Reason: string(why), Detail: "somebody stopped it", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
			}, nil)
			pass(t, h.w)
			h.waitAct(t)
			h.stop()
			pass(t, h.w)
			if l := lineWithOutcome(t, h.home); l["decision"] != string(decision) || l["reason"] != string(why) {
				t.Errorf("outcome line = %v, want %s %s", l, decision, why)
			}
			if st, err := ReadUnstickState(h.home, sessA); err == nil && st.PendingWake != nil {
				t.Errorf("a wake is owed after a refusal for a niwa stop: %+v", st)
			}
			if reqs := h.f.requests(); len(reqs) != 1 {
				t.Errorf("requests = %+v, want the refused act alone", reqs)
			}
		})
	}
}

// A session stopped with niwa stop and opened again stands on its dialog with
// the stop in force: no act starts, and the line says which word.
func TestNoActOnAReopenedSessionWithAStandingStop(t *testing.T) {
	for why, decision := range standingWords {
		t.Run(string(why), func(t *testing.T) {
			h := newActHarness(t, delivered, nil)
			h.standing(why)
			for range 10 {
				pass(t, h.w)
			}
			if reqs := h.f.requests(); len(reqs) != 0 {
				t.Fatalf("requests = %+v, want none", reqs)
			}
			if lines := linesFor(t, h.home, why); len(lines) == 0 || lines[0]["decision"] != string(decision) {
				t.Errorf("lines = %v, want %s %s", decisionLines(t, h.home, sessA), decision, why)
			}
		})
	}
}
