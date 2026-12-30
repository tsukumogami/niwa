package observe

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestAnOlderMarkOutlivesAStopThatNeverTookEffect has a marked session resumed
// without a prompt and then stand on a new dialog, which a scheduled turn
// reached. The act on that dialog ends with a stop nobody saw take effect, and
// the next pass finds the session running. That stop cut nothing, and no turn
// has shown that the work the older one cut went on, so the older mark stays.
func TestAnOlderMarkOutlivesAStopThatNeverTookEffect(t *testing.T) {
	for _, state := range []string{OutcomeStopFailed, "settle-timeout"} {
		t.Run(state, func(t *testing.T) {
			h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
				return UnstickResult{State: state, Stopped: true}
			})
			clock := &passClock{t: armAt.Add(time.Minute)}
			h.w.cfg.Now = clock.now
			stays := func() { t.Helper(); h.wantOlderMark(t) }

			h.seed(t, UnstickState{DroppedWake: olderMark()})
			h.stop()
			pass(t, h.w)
			stays()

			// Somebody resumes it without a prompt.
			clock.add(passEvery)
			h.run()
			pass(t, h.w)
			stays()

			// The first pass after the transcript grew takes the new call for a
			// running one, and the second sees the dialog.
			h.r.set(runner.Listing{Rows: []runner.Row{h.stand(sessA)}}, nil)
			h.add(t, strings.TrimSpace(resultLine("toolu_1")), cutPrompt(3*time.Minute, "u-2", "scheduled"),
				strings.TrimSpace(callTurn("turn-2", false, armAt.Add(4*time.Minute), "toolu_2 Bash")))
			for range 2 {
				clock.add(passEvery)
				pass(t, h.w)
			}
			stays()
			h.wantRequests(t, "on the first pass that sees the dialog", 0)

			clock.add(10 * time.Minute)
			pass(t, h.w)
			h.waitAct(t)
			h.wantRequests(t, "ten minutes on the dialog later", 1)

			clock.add(passEvery)
			h.run()
			pass(t, h.w)
			stays()
		})
	}
}

// olderMark is the mark these tests start from, about a stop that took effect
// an hour ago.
func olderMark() *DroppedWake {
	return &DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}
}

func (h *actHarness) wantOlderMark(t *testing.T) {
	t.Helper()
	o := olderMark()
	h.wantMark(t, o.Why, o.StoppedAt, o.TurnID, false)
}

// Only a mark whose stop took effect outlives a later stop that wasn't
// confirmed. A later stop that was replaces either.
func TestWhichMarkAStopReplaces(t *testing.T) {
	later := DroppedWake{StoppedAt: armAt, TurnID: "turn-2"}
	for name, c := range map[string]struct {
		olderUnconfirmed, laterUnconfirmed, stays bool
	}{
		"both confirmed":          {},
		"only the later one":      {olderUnconfirmed: true},
		"only the older one":      {laterUnconfirmed: true, stays: true},
		"neither of them, so far": {olderUnconfirmed: true, laterUnconfirmed: true},
	} {
		t.Run(name, func(t *testing.T) {
			state := func() UnstickState {
				d := olderMark()
				d.UnconfirmedStop = c.olderUnconfirmed
				return UnstickState{DroppedWake: d}
			}
			stop := later
			stop.UnconfirmedStop = c.laterUnconfirmed

			st := state()
			st.dropWake(stop, DropTurnUnproven, armAt)
			want := "turn-2"
			if c.stays {
				want = "turn-1"
			}
			if d := st.DroppedWake; d == nil || d.TurnID != want || st.PendingWake != nil {
				t.Errorf("after a dropped wake: mark %+v, owed %+v, want a mark on %s alone", d, st.PendingWake, want)
			}

			st = state()
			st.oweWake(PendingWake{StoppedAt: stop.StoppedAt, TurnID: stop.TurnID, UnconfirmedStop: stop.UnconfirmedStop})
			if st.PendingWake == nil || (st.DroppedWake != nil) != c.stays {
				t.Errorf("after an owed wake: mark %+v, owed %+v, want the wake, and the mark kept: %v", st.DroppedWake, st.PendingWake, c.stays)
			}
		})
	}
}

// A session that has an older mark is owed a wake for a stop that wasn't
// confirmed. What the next pass finds decides which of the two goes.
func TestAPassSettlesAnUnconfirmedStopBesideAnOlderMark(t *testing.T) {
	recent, old := armAt.Add(-30*time.Minute), armAt.Add(-PendingWakeMaxAge)
	purpose := func(set func(*actHarness)) func(*actHarness) {
		return func(h *actHarness) { set(h); h.standing(WhyStoppedOnPurpose) }
	}
	for name, c := range map[string]struct {
		at    time.Time
		lost  bool // a try at the wake was under way when the watcher ended
		set   func(*actHarness)
		later string // the word of a mark about the later stop, "" when the older one stays
	}{
		"running":                           {recent, false, (*actHarness).run, ""},
		"running, a day later":              {old, false, (*actHarness).run, ""},
		"running, an act lost":              {recent, true, (*actHarness).run, ""},
		"running, stopped on purpose":       {recent, false, purpose((*actHarness).run), ""},
		"finished":                          {recent, false, (*actHarness).finish, DropFinished},
		"gone":                              {recent, false, (*actHarness).goAway, DropEntryGone},
		"stopped, a day later":              {old, false, (*actHarness).stop, DropTooOld},
		"stopped, a day later, an act lost": {old, true, (*actHarness).stop, DropTooOld},
		"stopped, and on purpose":           {recent, false, purpose((*actHarness).stop), string(WhyStoppedOnPurpose)},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newMarkHarness(t, delivered)
			older := olderMark()
			if c.at.Equal(old) {
				older.StoppedAt = old.Add(-time.Hour)
			}
			st := UnstickState{DroppedWake: older, PendingWake: &PendingWake{StoppedAt: c.at, TurnID: "turn-1", Class: ClassPermissionPrompt, UnconfirmedStop: true}}
			if c.lost {
				st.InFlight = armAt.Add(-time.Minute)
			}
			h.seed(t, st)
			c.set(h)
			pass(t, h.w)
			if c.later == "" {
				h.wantMark(t, older.Why, older.StoppedAt, older.TurnID, false)
			} else {
				h.wantMark(t, c.later, c.at, "turn-1", false)
			}
			h.wantRequests(t, "for a wake that was given up on", 0)
		})
	}
}

// An act on a session with an older mark ends without a word on whether its
// stop took effect. Until a pass sees the session, both are kept. Running, the
// older mark alone is left, and goes on the next turn. Stopped, the act's stop
// takes its place, except after a stop command that failed, which owes no wake.
func TestAnActsUnconfirmedStopBesideAnOlderMark(t *testing.T) {
	timeout := UnstickResult{State: "settle-timeout", Stopped: true}
	for name, c := range map[string]struct {
		res  UnstickResult
		owes bool
	}{
		"settle-timeout": {timeout, true},
		"stop-failed":    {UnstickResult{State: OutcomeStopFailed, Stopped: true}, false},
		"wake-stale":     {UnstickResult{State: string(WhyWakeStale), Reason: string(WhyWakeStale), Stale: DropNotStopped, Stopped: true}, false},
		"on purpose":     {UnstickResult{State: string(WhyStoppedOnPurpose), Reason: string(WhyStoppedOnPurpose), Stopped: true}, false},
	} {
		for _, ran := range []bool{true, false} {
			seen := "stopped"
			if ran {
				seen = "running"
			}
			t.Run(name+", then "+seen, func(t *testing.T) {
				h, _ := newMarkHarness(t, func(req UnstickRequest) UnstickResult {
					if req.Finish {
						return delivered(req)
					}
					return c.res
				})
				st := h.state(t)
				st.DroppedWake = olderMark()
				h.seed(t, st)
				pass(t, h.w)
				h.waitAct(t)
				h.wantRequests(t, "for the dialog", 1)

				h.r.set(runner.Listing{}, os.ErrPermission)
				_ = h.w.Pass(context.Background()) // the listing fails
				st = h.state(t)
				if d := st.DroppedWake; d == nil || !d.StoppedAt.Equal(olderMark().StoppedAt) || !st.InFlight.IsZero() {
					t.Fatalf("mark = %+v, in flight %v before the next look, want the older mark and a settled act", d, st.InFlight)
				}
				if p := st.PendingWake; (p != nil) != c.owes || p != nil && !p.UnconfirmedStop {
					t.Fatalf("owed = %+v before the next look, want one: %v", p, c.owes)
				}

				if ran {
					h.run()
					pass(t, h.w)
					h.wantOlderMark(t)
					h.add(t, laterTurn...)
					pass(t, h.w)
					h.wantNoMark(t)
					return
				}
				h.run() // ends the failed listing
				h.stop()
				pass(t, h.w)
				if !c.owes {
					h.wantOlderMark(t)
					return
				}
				h.waitAct(t)
				h.wantRequests(t, "with the owed one", 2)
				if st := h.state(t); st.DroppedWake != nil {
					t.Fatalf("mark = %+v after the later stop was confirmed, want none", st.DroppedWake)
				}
				pass(t, h.w)
				h.wantNoMark(t)
			})
		}
	}
}

// A session that holds both, an owed wake for a stop that wasn't confirmed and
// an older mark, is finished or gone, and the instance its marker names is gone
// or another dispatch's. While its second instance is there, the marker and the
// state file stay: the pass takes the later stop as having taken effect, and
// that stop's mark takes the place of both entries. With none of its instances
// there, the marker and the state file go.
func TestASecondInstanceKeepsAnOwedWakeBesideAnOlderMark(t *testing.T) {
	later := armAt.Add(-30 * time.Minute)
	for name, c := range map[string]struct {
		set func(*actHarness)
		why string
	}{
		"finished": {(*actHarness).finish, DropFinished},
		"gone":     {(*actHarness).goAway, DropEntryGone},
	} {
		for _, retaken := range []bool{false, true} {
			for _, second := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, first retaken %v, second there %v", name, retaken, second), func(t *testing.T) {
					h, instance := newMarkHarness(t, delivered)
					h.w.cfg.InstanceRetaken = func(Marker) bool { return retaken }
					h.w.cfg.OtherInstance = func(Marker) (bool, error) { return second, nil }
					if !retaken {
						if err := os.Remove(instance); err != nil {
							t.Fatal(err)
						}
					}
					wantKept := func(when string, want bool) {
						t.Helper()
						marker, state := len(watchedIDs(t, h.home)) == 1, exists(statePath(h))
						if marker != want || state != want {
							t.Fatalf("%s: marker there %v, state there %v, want both %v", when, marker, state, want)
						}
					}
					h.seed(t, UnstickState{DroppedWake: olderMark(), PendingWake: &PendingWake{StoppedAt: later, TurnID: "turn-1", Class: ClassPermissionPrompt, UnconfirmedStop: true}})

					// Both are still in the state at this question only when the
					// pass couldn't write what it found.
					if got := h.w.keepsWatching(Marker{SessionID: sessA, Instance: instance}); got != second {
						t.Fatalf("kept with both in the state: %v, want %v", got, second)
					}
					if st := h.state(t); st.PendingWake == nil || st.DroppedWake == nil {
						t.Fatalf("state = %+v, want both still in it", st)
					}

					c.set(h)
					pass(t, h.w)
					wantKept("after a pass", second)
					if !second {
						return
					}
					h.wantMark(t, c.why, later, "turn-1", false)
					pass(t, h.w)
					wantKept("after another", true)
					h.wantMark(t, c.why, later, "turn-1", false)
					h.wantRequests(t, "for a wake that was given up on", 0)

					second = false
					pass(t, h.w)
					wantKept("with the second gone too", false)
				})
			}
		}
	}
}
