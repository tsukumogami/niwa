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
	cutHuman      = []string{cutPrompt(-50*time.Second, "u-2", "human"), cutAnswer(-45*time.Second, "turn-2", "tool_use")}
	cutMarker     = cutLine(-40*time.Second, "user", "u-3", `"message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}`)
	cutToolMarker = cutLine(-40*time.Second, "user", "u-3", `"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"[Request interrupted by user for tool use]"}]}`)
	cleanByTime   = []string{cutPrompt(-30*time.Second, "u-4", "scheduled"), cutAnswer(-20*time.Second, "turn-4", "end_turn")}
)

// ownNote is the note an act that began at began wrote right before its stop.
func ownNote(began time.Time) StopFacts {
	return StopFacts{StopNote: NoteFact{Kind: NoteRetask, WrittenAt: began.Add(time.Second), ByObserver: true}, Over: OverNo}
}

// noted makes facts what sessA's stop note says.
func (h *actHarness) noted(facts StopFacts) {
	h.w.cfg.StopFacts = func(Marker, time.Time) StopFacts { return facts }
}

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
			h.noted(ownNote(began))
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
// owed no wake. Some version's stop may leave the same lines, so a mark keeps
// the session until a turn shows that it went on.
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

// A person's interruption at the end of the transcript, after an act whose
// outcome was lost, is owed no wake, whether the turn began after the act or was
// the one it was for, and whether or not the note says the act was about to stop
// the session. A mark keeps it until a turn shows that it went on.
func TestAnInterruptionAtTheEndIsOwedNoWake(t *testing.T) {
	began := armAt.Add(-time.Minute)
	for shape, lines := range map[string][]string{
		"a turn since":                      cutLines(cutHuman, []string{cutMarker}),
		"a turn since, before an answer":    cutLines(cutHuman[:1], []string{cutMarker}),
		"the turn the act was for":          {cutMarker},
		"the turn the act was for, by tool": {cutToolMarker},
	} {
		for name, state := range lostActStates(began) {
			for note, facts := range map[string]StopFacts{"its note": ownNote(began), "no note": {StopNote: NoteFact{Kind: NoteNone}}} {
				t.Run(shape+", "+name+", "+note, func(t *testing.T) {
					h, _ := newMarkHarness(t, delivered)
					h.noted(facts)
					h.seed(t, state())
					h.stop()
					h.add(t, lines...)
					for range 2 {
						pass(t, h.w)
						h.wantMark(t, DropTurnUnproven, began, "u-3", false)
						if n := len(h.f.requests()); n != 0 {
							t.Fatalf("%d acts, want none", n)
						}
					}
					h.add(t, cutPrompt(time.Second, "u-5", "human"), cutAnswer(2*time.Second, "turn-5", "end_turn"))
					pass(t, h.w)
					h.wantNoMark(t)
				})
			}
		}
	}
}

// After an act whose outcome was lost, a wake is owed only when the session's
// stop note is the observer's own, from that act, with no turn since. Anything
// else may be a person's stop, and leaves a mark.
func TestALostActOwesAWakeOnlyForItsOwnStop(t *testing.T) {
	began := armAt.Add(-time.Minute)
	own := func(edit func(*NoteFact)) StopFacts {
		f := ownNote(began)
		edit(&f.StopNote)
		return f
	}
	for name, c := range map[string]struct {
		facts StopFacts
		wake  bool
	}{
		"its own note":               {ownNote(began), true},
		"a note as old as the act":   {own(func(n *NoteFact) { n.WrittenAt = began }), true},
		"no note":                    {own(func(n *NoteFact) { n.Kind = NoteNone }), false},
		"an unreadable note":         {StopFacts{}, false},
		"a niwa stop that stands":    {own(func(n *NoteFact) { n.Kind = NoteStanding }), false},
		"a niwa stop, maybe over":    {own(func(n *NoteFact) { n.Kind = NoteReleaseUnknown }), false},
		"somebody's retask":          {own(func(n *NoteFact) { n.ByObserver = false }), false},
		"an earlier act's note":      {own(func(n *NoteFact) { n.WrittenAt = began.Add(-time.Second) }), false},
		"a turn that can't be ruled": {own(func(n *NoteFact) { n.TurnUnknown = true }), false},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			h.noted(c.facts)
			h.seed(t, UnstickState{Class: ClassPermissionPrompt, InFlight: began})
			h.stop()
			pass(t, h.w)
			if c.wake {
				h.waitAct(t)
				if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "turn-1" || !reqs[0].StoppedAt.Equal(began) {
					t.Fatalf("requests = %+v, want the owed wake", reqs)
				}
				return
			}
			h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
			pass(t, h.w)
			h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
			if n := len(h.f.requests()); n != 0 {
				t.Fatalf("%d acts, want none", n)
			}
		})
	}
	// A stop in the middle of an answer leaves a prompt with no answer. The act
	// wrote its note after that prompt, right before the stop.
	late := own(func(n *NoteFact) { n.WrittenAt = armAt.Add(-45 * time.Second) })
	unanswered := []string{cutPrompt(-50*time.Second, "u-3", "human")}
	for name, lines := range map[string][]string{
		"a prompt since, unanswered":             unanswered,
		"a clean turn, then a prompt unanswered": cutLines([]string{cutPrompt(-58*time.Second, "u-2", "human"), cutAnswer(-55*time.Second, "turn-2", "end_turn")}, unanswered),
	} {
		for note, facts := range map[string]StopFacts{"its note": late, "no note": {StopNote: NoteFact{Kind: NoteNone}}} {
			t.Run(name+", "+note, func(t *testing.T) {
				h, _ := newMarkHarness(t, delivered)
				h.noted(facts)
				h.seed(t, UnstickState{InFlight: began})
				h.stop()
				h.add(t, lines...)
				pass(t, h.w)
				if facts.StopNote.Kind == NoteNone {
					h.wantMark(t, DropTurnUnproven, began, "u-3", false)
					if n := len(h.f.requests()); n != 0 {
						t.Fatalf("%d acts, want none", n)
					}
					return
				}
				h.waitAct(t)
				if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "u-3" || !reqs[0].StoppedAt.Equal(began) {
					t.Fatalf("requests = %+v, want the owed wake", reqs)
				}
			})
		}
	}
	t.Run("nothing reads the note", func(t *testing.T) {
		h, _ := newMarkHarness(t, delivered)
		h.w.cfg.StopFacts = nil
		h.seed(t, UnstickState{InFlight: began})
		h.stop()
		pass(t, h.w)
		h.wantMark(t, DropTurnUnproven, began, "turn-1", false)
	})
	// The stop an owed wake is about was recorded, so it needs no note.
	t.Run("a wake owed before", func(t *testing.T) {
		h, _ := newMarkHarness(t, delivered)
		h.noted(StopFacts{})
		h.seed(t, UnstickState{InFlight: began, PendingWake: owed()})
		h.stop()
		pass(t, h.w)
		h.waitAct(t)
		if reqs := h.f.requests(); len(reqs) != 1 || !reqs[0].Finish || reqs[0].TurnID != "turn-1" || !reqs[0].StoppedAt.Equal(owed().StoppedAt) {
			t.Fatalf("requests = %+v, want the wake that was owed", reqs)
		}
	})
}

// A turn cut off, a prompt nobody answered and a keep-alive's turn after them:
// the dates don't settle it, and the turn an owed wake's id shows isn't the one
// the transcript ends on. Nothing says the session went on by itself.
func TestACleanEndDoesntSettleATurnOnlyTheIdShows(t *testing.T) {
	began := armAt.Add(-time.Minute)
	lines := cutLines(cutHuman, []string{cutPrompt(-42*time.Second, "u-3", "human")}, cleanByTime)
	for row, set := range map[string]func(*actHarness){"stopped": (*actHarness).stop, "gone": (*actHarness).goAway} {
		t.Run(row, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			h.seed(t, UnstickState{InFlight: began, PendingWake: owed()})
			set(h)
			h.add(t, lines...)
			for range 2 {
				pass(t, h.w)
				h.wantMark(t, DropTurnUnproven, began, "turn-4", false)
			}
		})
	}
}

// A command Claude Code handles itself gets no answer, so one typed after a turn
// that ended by itself leaves nothing cut off, whatever the stop note says.
func TestACommandAfterACleanTurnIsOwedNothing(t *testing.T) {
	began := armAt.Add(-time.Minute)
	lines := []string{
		cutPrompt(-50*time.Second, "u-2", "human"), cutAnswer(-45*time.Second, "turn-2", "end_turn"),
		cutLine(-40*time.Second, "user", "u-3", `"message":{"role":"user","content":"<command-name>/model</command-name>"}`),
		cutLine(-39*time.Second, "user", "u-4", `"message":{"role":"user","content":"<local-command-stdout>ok</local-command-stdout>"}`),
	}
	for note, facts := range map[string]StopFacts{"its note": ownNote(began), "no note": {StopNote: NoteFact{Kind: NoteNone}}} {
		t.Run(note, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			h.noted(facts)
			h.seed(t, UnstickState{InFlight: began})
			h.stop()
			h.add(t, lines...)
			for range 2 {
				pass(t, h.w)
				h.wantNoMark(t)
				if st, n := h.state(t), len(h.f.requests()); st.PendingWake != nil || n != 0 {
					t.Fatalf("owed %+v, %d acts; want neither", st.PendingWake, n)
				}
			}
		})
	}
}
