package observe

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// inTheGap has f run between the removal of a finished session's marker and
// that of its state.
func inTheGap(t *testing.T, f func()) {
	t.Helper()
	before := afterMarkerRemoved
	afterMarkerRemoved = f
	t.Cleanup(func() { afterMarkerRemoved = before })
}

// goneNext is a moveRig whose sessA has the state st, a marker with an instance
// that is there, and no row from the next pass on.
func goneNext(t *testing.T, st UnstickState) *moveRig {
	t.Helper()
	r := newMoveRig(t)
	m := testMarker(sessA)
	m.Instance = t.TempDir()
	r.mark(m)
	r.pass()
	r.keep(sessA, st)
	r.reader.set(runner.Listing{}, nil)
	return r
}

func hasState(t *testing.T, home, session string) bool {
	t.Helper()
	path, err := unstickPath(home, session)
	if err != nil {
		t.Fatal(err)
	}
	return exists(path)
}

// TestAResumeBetweenMarkerAndStateLosesNoWake has niwa resume write the
// session's marker again once the pass has removed it, before it removes the
// state. A session that is owed a wake never gets that far, so what goes is
// only what the watcher counted.
func TestAResumeBetweenMarkerAndStateLosesNoWake(t *testing.T) {
	for name, owes := range map[string]bool{"nothing owed": false, "a wake owed": true} {
		t.Run(name, func(t *testing.T) {
			st := keptState(armAt)
			if owes {
				st.PendingWake = owed()
			}
			r := goneNext(t, st)
			resumes := 0
			inTheGap(t, func() {
				resumes++
				back := testMarker(sessA)
				back.DispatchedAt = back.DispatchedAt.Add(time.Hour)
				if err := WriteResumedMarker(hostdir.ObserverWatchedDir(r.home), back, sessA); err != nil {
					t.Error(err)
				}
			})
			r.pass()
			r.wantLines("a//working", "a//gone")
			if got := len(r.markers()); got != 1 {
				t.Fatalf("%d markers left, want the session's", got)
			}
			if owes && (resumes != 0 || dialogState(t, r.home, sessA).owed() == "") {
				t.Fatalf("the pass let go of a session that is owed a wake (%d resumes)", resumes)
			}
			if !owes && (resumes != 1 || hasState(t, r.home, sessA)) {
				t.Fatalf("%d resumes, the state is there: %v; want one and no state", resumes, hasState(t, r.home, sessA))
			}
		})
	}
}

// TestAKillBetweenMarkerAndStateIsClearedUp ends the watcher between the two
// removals. The state left alone owes nothing, and the next start removes it.
func TestAKillBetweenMarkerAndStateIsClearedUp(t *testing.T) {
	r := goneNext(t, keptState(armAt))
	inTheGap(t, func() { panic("killed") })
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the pass never got between the two removals")
			}
		}()
		r.pass()
	}()
	if len(r.markers()) != 0 || !hasState(t, r.home, sessA) {
		t.Fatalf("markers %v, the state is there: %v; want the state alone", r.markers(), hasState(t, r.home, sessA))
	}
	if got := dialogState(t, r.home, sessA).owed(); got != "" {
		t.Fatalf("a session that is owed something was let go: %s", got)
	}
	clearUnmarkedStates(r.w.cfg)
	if hasState(t, r.home, sessA) {
		t.Fatal("the next start left the state there")
	}
}

// TestAnActEndingBetweenMarkerAndStateKeepsItsSession has an act end while a
// pass is between the two removals for another session. The act's session is as
// gone as the other, and keeps its marker for the wake it is owed.
func TestAnActEndingBetweenMarkerAndStateKeepsItsSession(t *testing.T) {
	release := make(chan struct{})
	h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
		<-release
		return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
	})
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), testMarker(sessB)); err != nil {
		t.Fatal(err)
	}
	pass(t, h.w)
	if !h.w.actor.holds(sessA) {
		t.Fatal("no act started")
	}
	h.goAway()
	h.w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		gone := TreeReading{Tree: TreeQuiet, Liveness: LivenessGone}
		return map[string]TreeReading{sessA: gone, sessB: gone}
	}
	ended := 0
	inTheGap(t, func() {
		ended++
		close(release)
		h.waitAct(t)
	})
	pass(t, h.w)
	if ids := watchedIDs(t, h.home); ended != 1 || len(ids) != 1 || ids[0] != sessA {
		t.Fatalf("%d sessions let go, markers left %v; want one, and the act's session's marker", ended, ids)
	}
	pass(t, h.w)
	if ids := watchedIDs(t, h.home); len(ids) != 1 || h.state(t).owed() == "" {
		t.Fatalf("markers %v, state %+v; want what the act's stop is owed under its marker", ids, h.state(t))
	}
}

// TestAMoveCutShortWaitsForAnAct has an act under way under the old id of a
// move whose state couldn't be moved. The move is finished once the act is
// settled, so its owed wake ends up under the marker that is left. Until then
// the old id's session isn't called gone, though its row went to the new id.
func TestAMoveCutShortWaitsForAnAct(t *testing.T) {
	release := make(chan struct{})
	h, instance := newMarkHarness(t, func(UnstickRequest) UnstickResult {
		<-release
		return UnstickResult{State: "state-unknown", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
	})
	pass(t, h.w)
	if !h.w.actor.holds(sessA) {
		t.Fatal("no act started")
	}
	next := testMarker(sessB)
	next.Instance, next.RecordedID, next.PreviousID = instance, sessA, sessA
	if err := WriteMarker(hostdir.ObserverWatchedDir(h.home), next); err != nil {
		t.Fatal(err)
	}
	h.goAway()
	pass(t, h.w)
	if got := h.w.last[sessA].Class; got == ClassGone {
		t.Error("the session was called gone during its move")
	}
	if ids := watchedIDs(t, h.home); len(ids) != 2 || !hasState(t, h.home, sessA) || hasState(t, h.home, sessB) {
		t.Fatalf("the move went on during the act: markers %v", ids)
	}
	if _, ok := h.w.last[sessB]; ok {
		t.Error("the session was read under both ids")
	}
	close(release)
	h.waitAct(t)
	pass(t, h.w)
	if ids := watchedIDs(t, h.home); len(ids) != 1 || ids[0] != sessB || hasState(t, h.home, sessA) {
		t.Fatalf("markers %v, a state under the old id: %v; want the new id's alone", ids, hasState(t, h.home, sessA))
	}
	if got := dialogState(t, h.home, sessB); got.owed() == "" {
		t.Fatalf("state = %+v, want what the act's stop is owed", got)
	}
}

// TestAStartClearsStatesWithNoMarker starts over states with and without a
// marker. One that says its session was cut off stays, and the log names the
// session, the file and what is owed.
func TestAStartClearsStatesWithNoMarker(t *testing.T) {
	with := func(change func(*UnstickState)) UnstickState {
		st := keptState(armAt)
		change(&st)
		return st
	}
	watched := func(home, name string) string { return filepath.Join(hostdir.ObserverWatchedDir(home), name) }
	write := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		st    UnstickState
		setUp func(t *testing.T, home string)
		stays bool
		// says is what the log holds beside the session and the file, "" for
		// an empty log.
		says string
	}{
		"nothing owed": {st: keptState(armAt)},
		"nothing owed, a marker": {st: keptState(armAt), stays: true, setUp: func(t *testing.T, home string) {
			if err := WriteMarker(hostdir.ObserverWatchedDir(home), testMarker(sessA)); err != nil {
				t.Fatal(err)
			}
		}},
		"nothing owed, a marker that can't be read": {st: keptState(armAt), stays: true, setUp: func(t *testing.T, home string) {
			write(t, watched(home, sessA+markerSuffix), "{")
		}},
		"nothing owed, another marker that can't be read": {st: keptState(armAt), stays: true, setUp: func(t *testing.T, home string) {
			write(t, watched(home, sessB+markerSuffix), "{")
		}},
		"nothing owed, a move that names it": {st: keptState(armAt), stays: true, setUp: func(t *testing.T, home string) {
			m := testMarker(sessB)
			m.PreviousID = sessA
			if err := WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
				t.Fatal(err)
			}
		}},
		"a wake owed, a move that names it": {st: with(func(st *UnstickState) { st.PendingWake = owed() }), stays: true, says: "it is owed a wake for its stop at 20", setUp: func(t *testing.T, home string) {
			m := testMarker(sessB)
			m.PreviousID = sessA
			if err := WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
				t.Fatal(err)
			}
		}},
		"nothing owed, the markers can't be listed": {st: keptState(armAt), stays: true, setUp: func(t *testing.T, home string) {
			dir := hostdir.ObserverWatchedDir(home)
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			write(t, dir, "")
		}},
		"a state that can't be read": {stays: true, says: "its state is left as it is", setUp: func(t *testing.T, home string) {
			write(t, filepath.Join(UnstickDir(home), sessA+".json"), "{")
		}},
		"a wake owed":        {st: with(func(st *UnstickState) { st.PendingWake = owed() }), stays: true, says: "it is owed a wake for its stop at 20"},
		"a mark":             {st: with(func(st *UnstickState) { st.dropWake(owed().stop(), DropEntryGone, armAt) }), stays: true, says: "was given up on (" + DropEntryGone + ")"},
		"an act not settled": {st: with(func(st *UnstickState) { st.InFlight = armAt }), stays: true, says: "its end was never recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			if err := WriteUnstickState(home, sessA, c.st); err != nil {
				t.Fatal(err)
			}
			if err := WriteUnstickHost(home, UnstickHost{Acts: []time.Time{armAt}}, armAt); err != nil {
				t.Fatal(err)
			}
			if c.setUp != nil {
				c.setUp(t, home)
			}
			var log bytes.Buffer
			clearUnmarkedStates(Config{Home: home, Log: &log})
			if got := hasState(t, home, sessA); got != c.stays {
				t.Errorf("the state is there: %v, want %v", got, c.stays)
			}
			said := log.String()
			if c.says == "" && said != "" || !strings.Contains(said, c.says) || strings.Count(said, "\n") > 1 {
				t.Errorf("log = %q, want one line with %q", said, c.says)
			}
			if path := filepath.Join(UnstickDir(home), sessA+".json"); c.says != "" && c.setUp == nil && (!strings.Contains(said, "session "+sessA) || !strings.Contains(said, path)) {
				t.Errorf("log = %q, want the session and %s in it", said, path)
			}
			if h, err := ReadUnstickHost(home); err != nil || len(h.Acts) != 1 {
				t.Errorf("the host's own file = %+v, %v, want it untouched", h, err)
			}
		})
	}
}

// TestAnActInFlightNeedsAMarker asks whether the watcher is acting over a state
// that says so, and over one that can't be read, by the marker beside it.
func TestAnActInFlightNeedsAMarker(t *testing.T) {
	for name, c := range map[string]struct {
		marker string
		want   bool
	}{
		"a marker":                         {"whole", true},
		"a marker that can't be read":      {"broken", true},
		"markers that can't be looked for": {"no folder", true},
		"no marker":                        {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			path := filepath.Join(hostdir.ObserverWatchedDir(home), sessA+markerSuffix)
			switch c.marker {
			case "whole":
				if err := WriteMarker(filepath.Dir(path), testMarker(sessA)); err != nil {
					t.Fatal(err)
				}
			case "no folder":
				if err := os.Remove(filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			case "broken":
				if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := WriteUnstickState(home, sessA, UnstickState{InFlight: armAt}); err != nil {
				t.Fatal(err)
			}
			if busy, err := ActInFlight(home); busy != c.want || err != nil {
				t.Errorf("acting = %v, %v, want %v", busy, err, c.want)
			}
			if err := os.WriteFile(filepath.Join(UnstickDir(home), sessA+".json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			if busy, err := ActInFlight(home); busy != c.want || (err != nil) != c.want {
				t.Errorf("over a state that can't be read, acting = %v, %v, want %v", busy, err, c.want)
			}
		})
	}
}

// TestAStartingWatcherClearsUnmarkedStates runs a whole watcher over a state an
// earlier one left with no marker.
func TestAStartingWatcherClearsUnmarkedStates(t *testing.T) {
	home := testHome(t)
	if err := WriteUnstickState(home, sessA, keptState(armAt)); err != nil {
		t.Fatal(err)
	}
	done, _ := runUntil(t, Config{Home: home, Reader: &fakeReader{}, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a watcher with nothing to watch didn't end")
	}
	if hasState(t, home, sessA) {
		t.Error("the state is still there")
	}
}

// TestAStartFillsInBeforeItClearsStates starts over the state of a live session
// that has no marker yet. The fill-in writes it one, so the state stays.
func TestAStartFillsInBeforeItClearsStates(t *testing.T) {
	home := testHome(t)
	if err := WriteUnstickState(home, sessA, keptState(armAt)); err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	f := &fakeFillIn{reader: r, markers: []Marker{testMarker(sessA)}}
	runUntil(t, Config{Home: home, Reader: r, FillIn: f.fill, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	waitPasses(t, home, 1)
	if got := dialogState(t, home, sessA); !got.LastAttempt.Equal(armAt) {
		t.Errorf("state = %+v, want the attempt from before the start", got)
	}
}
