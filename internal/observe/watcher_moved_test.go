package observe

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// moveRig is a home watching sessA, whose session the runner can continue
// under sessB. ids is what CurrentID answers for a marker's id; one it has no
// answer for was never continued. Removal reads every session with no row as
// gone, so a session that isn't followed is recorded gone.
type moveRig struct {
	t      *testing.T
	home   string
	reader *fakeReader
	clock  *fakeClock
	ids    map[string]CurrentIDs
	log    bytes.Buffer
	boot   time.Time
	// cfg changes the watcher's config before each restart.
	cfg func(*Config)
	w   *Watcher
}

// continued is the answer for a session the runner continued as sessB while
// niwa's records kept sessA; resumed is the one for a session niwa resume
// brought back as sessB, which moves niwa's records too.
var (
	continued = CurrentIDs{Running: sessB, Recorded: sessA, Certain: true}
	resumed   = CurrentIDs{Running: sessB, Recorded: sessB, Certain: true}
)

func newMoveRig(t *testing.T) *moveRig {
	t.Helper()
	r := &moveRig{
		t: t, home: testHome(t, sessA),
		reader: &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, sessA[:8])}}},
		clock:  &fakeClock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)},
		ids:    map[string]CurrentIDs{},
	}
	r.restart()
	return r
}

func (r *moveRig) restart() {
	cfg := Config{
		Home: r.home, Reader: r.reader, PID: 77, Now: r.clock.now, Log: &r.log,
		CurrentID: func(m Marker) CurrentIDs {
			if ids, ok := r.ids[m.SessionID]; ok {
				return ids
			}
			return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
		},
		Trees: func(_ context.Context, queries []TreeQuery) map[string]TreeReading {
			out := map[string]TreeReading{}
			for _, q := range queries {
				out[q.Session] = TreeReading{Tree: TreeQuiet, Liveness: LivenessGone, Process: ProcessGone}
			}
			return out
		},
		BootTime: func() (time.Time, error) { return r.boot, nil },
	}
	if r.cfg != nil {
		r.cfg(&cfg)
	}
	r.w = NewWatcher(cfg, "v")
}

// goesOn has the runner continue the session: its row is under sessB from
// here on, and CurrentID answers ids for sessA.
func (r *moveRig) goesOn(ids CurrentIDs) {
	r.ids[sessA] = ids
	r.reader.set(runner.Listing{Rows: []runner.Row{busy(sessB, sessA[:8])}}, nil)
}

func (r *moveRig) pass() {
	r.t.Helper()
	if err := r.w.Pass(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *moveRig) markers() map[string]Marker {
	r.t.Helper()
	ms, bad := ReadMarkers(hostdir.ObserverWatchedDir(r.home))
	if len(bad) != 0 {
		r.t.Fatalf("markers that can't be read: %v", bad)
	}
	out := map[string]Marker{}
	for _, m := range ms {
		out[m.SessionID] = m
	}
	return out
}

// withoutLeft is m without the time it left an id. That time must be from the
// passes since at when the session left one, and missing when it didn't.
func (r *moveRig) withoutLeft(m Marker, at time.Time, left bool) Marker {
	r.t.Helper()
	switch got := m.IDLeftAt; {
	case !left && !got.IsZero():
		r.t.Fatalf("the marker says it left an id at %v, want none left", got)
	case left && (got.Before(at) || got.After(r.clock.t)):
		r.t.Fatalf("the marker left an id at %v, want between %v and %v", got, at, r.clock.t)
	}
	m.IDLeftAt = time.Time{}
	return m
}

func (r *moveRig) mark(m Marker) {
	r.t.Helper()
	if err := WriteMarker(hostdir.ObserverWatchedDir(r.home), m); err != nil {
		r.t.Fatal(err)
	}
}

// lines are the session's lines so far, each as id/previous id/class.
func (r *moveRig) lines() []string {
	r.t.Helper()
	var out []string
	for _, l := range recordLines(r.t, r.home) {
		if l["kind"] != kindSession {
			continue
		}
		prev, _ := l["previous_session"].(string)
		out = append(out, l["session"].(string)[:1]+"/"+prev[:min(1, len(prev))]+"/"+l["class"].(string))
	}
	return out
}

func (r *moveRig) wantLines(want ...string) {
	r.t.Helper()
	if got := r.lines(); !reflect.DeepEqual(got, want) {
		r.t.Fatalf("session lines = %v, want %v\nlog: %s", got, want, r.log.String())
	}
}

// wantMoved holds the store to one marker, sessB's, with the state sessA had.
func (r *moveRig) wantMoved(attempts int) {
	r.t.Helper()
	ms := r.markers()
	if _, ok := ms[sessB]; len(ms) != 1 || !ok {
		r.t.Fatalf("markers = %v, want the new id's alone", ms)
	}
	if got := dialogState(r.t, r.home, sessB); got.Attempts != attempts {
		r.t.Fatalf("attempts under the new id = %d, want %d", got.Attempts, attempts)
	}
	if path, _ := unstickPath(r.home, sessA); exists(path) {
		r.t.Fatal("the old id still has a kept state")
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// block puts a directory nothing can be renamed over at path, and returns
// what takes it away.
func (r *moveRig) block(path string) func() {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		r.t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(path); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *moveRig) keep(id string, st UnstickState) {
	r.t.Helper()
	if err := WriteUnstickState(r.home, id, st); err != nil {
		r.t.Fatal(err)
	}
}

// keptState is a state with something in every part a move must not lose.
func keptState(at time.Time) UnstickState {
	return UnstickState{
		Class: ClassPermissionPrompt, FirstSeen: at, Attempts: 2, LastAttempt: at, Wakes: []time.Time{at}, Updated: at,
		BringBack: &BringBackState{LastLive: &LastLive{What: LiveWord(ClassWorking), At: at}, Cause: CauseUsageLimit, Decision: DecisionLeave, Reason: WhyBeforeReset, StartedAt: at},
	}
}

// TestASessionIsWatchedOnUnderItsNewID continues a session, both ways an id
// changes, and holds the watcher to one marker, the same kept state, one line
// that ties the two ids together, and no line that calls the old one gone.
func TestASessionIsWatchedOnUnderItsNewID(t *testing.T) {
	for name, c := range map[string]struct {
		ids      CurrentIDs
		recorded string
	}{"continued by the runner": {continued, sessA}, "brought back by niwa resume": {resumed, ""}} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			r.pass()
			at := r.clock.now()
			r.keep(sessA, keptState(at))
			before := dialogState(t, r.home, sessA)
			moved := r.clock.t
			r.goesOn(c.ids)
			r.pass()
			r.wantMoved(2)
			if got := dialogState(t, r.home, sessB); !reflect.DeepEqual(got.BringBack, before.BringBack) || !reflect.DeepEqual(got.Wakes, before.Wakes) {
				t.Fatalf("state = %+v, want what was kept: %+v", got, before)
			}
			want := testMarker(sessB)
			want.RecordedID = c.recorded
			// The runner's move leaves both ids in the marker, niwa resume's one.
			if got := r.withoutLeft(r.markers()[sessB], moved, c.recorded == ""); got != want {
				t.Fatalf("marker = %+v, want %+v", got, want)
			}
			r.pass()
			r.restart()
			r.pass()
			r.wantLines("a//working", "b/a/working", "b//working")
		})
	}
}

// TestAMoveThatLosesItsPassSaysItAgain fails the write of the first pass
// under the new id: the next one still names the old id.
func TestAMoveThatLosesItsPassSaysItAgain(t *testing.T) {
	r := newMoveRig(t)
	r.pass()
	r.goesOn(continued)
	day := filepath.Join(hostdir.ObserverRecordDir(r.home), "2026-12-07.jsonl")
	if err := os.Chmod(day, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := r.w.Pass(context.Background()); err == nil {
		t.Fatal("a pass wrote to a record it may only read")
	}
	if err := os.Chmod(day, 0o600); err != nil {
		t.Fatal(err)
	}
	r.pass()
	r.pass()
	r.wantLines("a//working", "b/a/working")
}

// TestAMoveCutShortIsFinished starts a watcher over what each step of a move
// leaves when the one before it ends there.
func TestAMoveCutShortIsFinished(t *testing.T) {
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	alert := AlertState{Class: ClassPermissionPrompt, FirstAlert: at}
	for name, left := range map[string]struct {
		oldMarker, oldState, oldAlert bool
	}{
		"after the new marker":  {true, true, true},
		"after the kept state":  {true, false, true},
		"after the alert state": {true, false, false},
		"after the old marker":  {false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			r.pass()
			r.goesOn(continued)
			// The unfinished move is finished without asking again.
			r.ids[sessA] = CurrentIDs{}
			next := testMarker(sessB)
			next.RecordedID, next.PreviousID = sessA, sessA
			r.mark(next)
			under := func(old bool) string {
				if old {
					return sessA
				}
				return sessB
			}
			if err := RemoveUnstickState(r.home, sessA); err != nil {
				t.Fatal(err)
			}
			r.keep(under(left.oldState), keptState(at))
			if err := WriteAlertState(r.home, under(left.oldAlert), alert); err != nil {
				t.Fatal(err)
			}
			if !left.oldMarker {
				if err := RemoveMarker(hostdir.ObserverWatchedDir(r.home), sessA); err != nil {
					t.Fatal(err)
				}
			}
			r.restart()
			r.pass()
			r.pass()
			r.wantMoved(2)
			states, bad := ReadAlertStates(r.home)
			if _, ok := states[sessB]; len(bad) != 0 || len(states) != 1 || !ok {
				t.Fatalf("alert states = %v, %v, want the new id's alone", states, bad)
			}
			r.wantLines("a//working", "b/a/working")
		})
	}
}

// TestAMoveThatCantBeWrittenIsTriedAgain fails each step in turn. The session
// stays under the id its kept state is under and is never called gone.
func TestAMoveThatCantBeWrittenIsTriedAgain(t *testing.T) {
	t.Run("the marker", func(t *testing.T) {
		r := newMoveRig(t)
		r.pass()
		r.keep(sessA, keptState(r.clock.now()))
		r.goesOn(continued)
		watched := hostdir.ObserverWatchedDir(r.home)
		if err := os.Chmod(watched, 0o500); err != nil {
			t.Fatal(err)
		}
		r.pass()
		if err := os.Chmod(watched, 0o700); err != nil {
			t.Fatal(err)
		}
		if ms := r.markers(); len(ms) != 1 || ms[sessA] != testMarker(sessA) {
			t.Fatalf("markers = %v, want the old one alone", ms)
		}
		r.pass()
		r.wantMoved(2)
		r.wantLines("a//working", "a//can't tell", "b/a/working")
	})
	t.Run("the kept state", func(t *testing.T) {
		r := newMoveRig(t)
		r.pass()
		r.keep(sessA, keptState(r.clock.now()))
		r.goesOn(continued)
		path, _ := unstickPath(r.home, sessB)
		free := r.block(path)
		r.pass()
		// The new marker is there now. It isn't watched before the kept state
		// is under its id.
		r.pass()
		if got := dialogState(t, r.home, sessA); got.Attempts != 2 {
			t.Fatalf("attempts under the old id = %d, want 2", got.Attempts)
		}
		free()
		r.pass()
		r.wantMoved(2)
		r.wantLines("a//working", "a//can't tell", "b/a/working")
	})
	t.Run("the alert state", func(t *testing.T) {
		r := newMoveRig(t)
		r.pass()
		r.keep(sessA, keptState(r.clock.now()))
		if err := WriteAlertState(r.home, sessA, AlertState{Class: ClassPermissionPrompt}); err != nil {
			t.Fatal(err)
		}
		r.goesOn(continued)
		path, _ := alertStatePath(r.home, sessB)
		free := r.block(path)
		r.pass()
		// Watched under the new id already, since its kept state is there:
		// what is counted from here on must not be lost to the rest.
		st := dialogState(t, r.home, sessB)
		st.Attempts = 3
		r.keep(sessB, st)
		free()
		// The new marker still says what is left to do, so nothing has to
		// answer for the old id any more.
		r.ids[sessA] = CurrentIDs{}
		r.pass()
		r.pass()
		r.wantMoved(3)
		// The line comes again while the move isn't finished.
		r.wantLines("a//working", "b/a/working", "b/a/working")
	})
}

// TestTheRecordReadsBothIDsAsOneSession reads a move whose line came twice as one
// session: one stop, however the lines name it.
func TestTheRecordReadsBothIDsAsOneSession(t *testing.T) {
	moved := func(at string, class Class) recordLine {
		l := sline(sessB, at, class, "r", true)
		l.session.PreviousSession = sessA
		return l
	}
	lines := []recordLine{
		sline(sessA, "2026-12-01T10:00:00Z", ClassWorking, "r", true),
		sline(sessA, "2026-12-01T10:02:00Z", ClassUsageLimit, "r", true),
		moved("2026-12-01T10:04:00Z", ClassUsageLimit),
		moved("2026-12-01T10:06:00Z", ClassUsageLimit),
		sline(sessC, "2026-12-01T10:06:00Z", ClassFinished, "r", true),
	}
	stops := stopsOf(lines)
	if len(stops) != 2 || stops[0].Session != sessA || stops[0].Class != ClassUsageLimit {
		t.Fatalf("stops = %+v, want one for each session", stops)
	}
	corrections := []CorrectionLine{
		{Session: sessA, At: stops[0].T, Class: ClassFinished},
		{Session: sessB, At: stops[0].T, Class: ClassFinished},
	}
	s := summarize(stops, corrections, []PlantedLine{{Kind: kindPlanted, Session: sessB, Class: ClassUsageLimit}})
	if s.Corrected != 1 || len(s.Planted) != 1 || !s.Planted[0].Right {
		t.Fatalf("summary = %+v, want one stop corrected and the case planted under the new id right", s)
	}

	// The session goes back to its first id and stops again: another stop.
	back := sline(sessA, "2026-12-01T10:12:00Z", ClassUsageLimit, "r", true)
	back.session.PreviousSession = sessB
	lines = append(lines, sline(sessB, "2026-12-01T10:10:00Z", ClassWorking, "r", true), back)
	if stops := stopsOf(lines); len(stops) != 3 || stops[2].Session != sessA {
		t.Fatalf("stops = %+v, want a third under the first id", stops)
	}
}

// TestTheLogFollowsASessionByEitherID filters the log by each id, and holds
// a pass after the move to one reading of the session.
func TestTheLogFollowsASessionByEitherID(t *testing.T) {
	r := newMoveRig(t)
	r.mark(testMarker(sessC))
	prompt := func(id string) {
		r.reader.set(runner.Listing{Rows: []runner.Row{waitingRowFor(id, "sandbox request")}}, nil)
	}
	prompt(sessA)
	r.pass()
	r.goesOn(continued)
	prompt(sessB)
	r.pass()
	r.pass()
	decisions := map[string]int{}
	for _, l := range recordLines(t, r.home) {
		if l["kind"] == kindDecision {
			decisions[l["session"].(string)]++
		}
	}
	if decisions[sessA] == 0 || decisions[sessB] == 0 {
		t.Fatalf("decisions = %v, want some under each id", decisions)
	}
	for _, id := range []string{sessA, sessB, sessA[:8], sessB[:8]} {
		entries, err := ReadLog(r.home, LogFilter{Session: id})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		decided := 0
		for _, e := range entries {
			decided += len(e.Decisions)
			for _, l := range e.Readings {
				got = append(got, l.Session)
			}
		}
		if !slices.Equal(got, []string{sessA, sessB, sessB}) {
			t.Errorf("log of %s = %v, want the session's three passes", id, got)
		}
		if want := decisions[sessA] + decisions[sessB]; decided != want {
			t.Errorf("log of %s has %d of the session's decisions, want %d", id, decided, want)
		}
	}
}

// TestCompactingKeepsTheTieBetweenTwoIDs prunes the day a session moved on.
func TestCompactingKeepsTheTieBetweenTwoIDs(t *testing.T) {
	r := newMoveRig(t)
	r.pass()
	r.goesOn(continued)
	r.pass()
	if err := Prune(hostdir.ObserverRecordDir(r.home), r.clock.now().AddDate(0, 0, 20), 1, nil); err != nil {
		t.Fatal(err)
	}
	r.wantLines("a//working", "b/a/working")
	if n := len(recordLines(t, r.home)); n != 2 {
		t.Fatalf("%d lines left, want the two session lines", n)
	}
}

// TestARebootIsReadAcrossAMove moves a session after the machine started: what
// ran before the start is still known under its new id.
func TestARebootIsReadAcrossAMove(t *testing.T) {
	boot, _ := time.Parse(time.RFC3339, "2026-12-01T10:03:00Z")
	ran := sline(sessA, "2026-12-01T10:00:00Z", ClassWorking, "r", true)
	ran.session.Sources.PID, ran.session.Sources.Status = 42, "busy"
	moved := sline(sessB, "2026-12-01T10:04:00Z", ClassCantTell, "r", true)
	moved.session.PreviousSession = sessA
	if got := liveBefore([]recordLine{ran, moved}, boot); !got[sessB] || got[sessA] {
		t.Fatalf("live before the start = %v, want the new id alone", got)
	}
	if got := liveBefore([]recordLine{ran}, boot); !got[sessA] {
		t.Fatalf("live before the start = %v, want the session", got)
	}
}

// TestAnUncertainNewIDMovesNothing gives an answer that isn't certain, and
// none at all. Only the one that names another id keeps the session from
// being called gone.
func TestAnUncertainNewIDMovesNothing(t *testing.T) {
	r := newMoveRig(t)
	r.pass()
	r.keep(sessA, keptState(r.clock.now()))
	r.goesOn(CurrentIDs{Running: sessB})
	r.pass()
	r.pass()
	if ms := r.markers(); len(ms) != 1 || ms[sessA] != testMarker(sessA) {
		t.Fatalf("markers = %v, want the old one as it was", ms)
	}
	if got := dialogState(t, r.home, sessA); got.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", got.Attempts)
	}
	r.wantLines("a//working", "a//can't tell")
	r.ids[sessA] = CurrentIDs{}
	r.pass()
	r.wantLines("a//working", "a//can't tell", "a//gone")
}

// TestAResumeThatCantBeReadYet has niwa's records name a new id while the
// running one can't be read. A row under the new id, or removal that can't tell
// about it, keeps the session and its count until it can move. Only a session
// removal calls gone under the new id is gone, whatever it says of the old one.
func TestAResumeThatCantBeReadYet(t *testing.T) {
	unread := CurrentIDs{Recorded: sessB}
	for name, c := range map[string]struct {
		listed, during bool
		// liveness is removal's answer about the new id, and old the one
		// about the old id, gone where it is left out.
		liveness, old Liveness
		gone          bool
	}{
		"listed":                              {listed: true, liveness: LivenessGone},
		"listed, and changed during the pass": {listed: true, during: true, liveness: LivenessGone},
		"not listed":                          {liveness: LivenessUnreadable},
		"not listed, and changed during the pass": {during: true, liveness: LivenessUnreadable},
		"over under the new id":                   {liveness: LivenessGone, gone: true},
		"over under the new id alone":             {liveness: LivenessGone, old: LivenessUnreadable, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			asked := 0
			r.cfg = func(cfg *Config) {
				current := cfg.CurrentID
				cfg.CurrentID = func(m Marker) CurrentIDs {
					if asked++; c.during && asked == 2 {
						return CurrentIDs{Running: sessA, Recorded: sessA, Certain: true}
					}
					return current(m)
				}
				cfg.Trees = func(_ context.Context, queries []TreeQuery) map[string]TreeReading {
					out := map[string]TreeReading{}
					for _, q := range queries {
						out[q.Session] = TreeReading{Tree: TreeQuiet, Liveness: LivenessGone}
						if c.old != "" {
							out[q.Session] = TreeReading{Tree: TreeQuiet, Liveness: c.old}
						}
						if q.Session == sessB {
							out[q.Session] = TreeReading{Tree: TreeQuiet, Liveness: c.liveness}
						}
					}
					return out
				}
			}
			r.restart()
			r.pass()
			r.keep(sessA, keptState(r.clock.now()))
			r.goesOn(unread)
			if !c.listed {
				r.reader.set(runner.Listing{}, nil)
			}
			r.pass()
			if c.gone {
				r.wantLines("a//working", "a//gone")
				if ms := r.markers(); len(ms) != 0 {
					t.Fatalf("markers = %v, want none left to keep the watcher running", ms)
				}
				return
			}
			r.pass()
			r.wantLines("a//working", "a//can't tell")
			if ms := r.markers(); len(ms) != 1 || ms[sessA] != testMarker(sessA) {
				t.Fatalf("markers = %v, want the old one as it was", ms)
			}
			r.goesOn(resumed)
			r.pass()
			r.wantMoved(2)
			r.wantLines("a//working", "a//can't tell", "b/a/working")
		})
	}
}

// TestARowThatIsntTheSessionsKeepsNothing lists a row that says nothing about
// the watched session: one with no id beside an answer that names none, and the
// first id's beside a session already watched under its second.
func TestARowThatIsntTheSessionsKeepsNothing(t *testing.T) {
	moved := testMarker(sessB)
	moved.RecordedID = sessA
	for name, c := range map[string]struct {
		m   Marker
		ids CurrentIDs
		row string
	}{
		"no id":        {testMarker(sessA), CurrentIDs{}, ""},
		"the first id": {moved, CurrentIDs{Recorded: sessA}, sessA},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			if err := RemoveMarker(hostdir.ObserverWatchedDir(r.home), sessA); err != nil {
				t.Fatal(err)
			}
			r.mark(c.m)
			r.ids[c.m.SessionID] = c.ids
			r.reader.set(runner.Listing{Rows: []runner.Row{busy(c.row, sessC[:8])}}, nil)
			r.pass()
			r.wantLines(c.m.SessionID[:1] + "//gone")
		})
	}
}

// TestAnIDThatChangesDuringAPassIsntGone changes the id after the pass asked
// for it and before it read the listing.
func TestAnIDThatChangesDuringAPassIsntGone(t *testing.T) {
	r := newMoveRig(t)
	asked := 0
	r.cfg = func(c *Config) {
		c.CurrentID = func(m Marker) CurrentIDs {
			if asked++; asked == 1 || m.SessionID == sessB {
				return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
			}
			return continued
		}
	}
	r.restart()
	r.reader.set(runner.Listing{Rows: []runner.Row{busy(sessB, sessA[:8])}}, nil)
	r.pass()
	r.pass()
	r.wantLines("a//can't tell", "b/a/working")
}

// TestAMarkerUnderTheNewID covers what is already there: the same dispatch's
// marker is merged, the older state standing, and another's stops the move,
// which is said once.
func TestAMarkerUnderTheNewID(t *testing.T) {
	t.Run("the same dispatch", func(t *testing.T) {
		r := newMoveRig(t)
		r.keep(sessA, keptState(r.clock.now()))
		there := testMarker(sessB)
		there.IDLeftAt = r.clock.now()
		r.mark(there)
		r.keep(sessB, UnstickState{Attempts: 1, Updated: r.clock.now()})
		r.goesOn(continued)
		r.pass()
		r.wantMoved(2)
		r.wantLines("b/a/working")
		if m := r.markers()[sessB]; !m.IDLeftAt.Equal(there.IDLeftAt) {
			t.Errorf("left an id at %v, want the replaced marker's %v", m.IDLeftAt, there.IDLeftAt)
		}
	})
	t.Run("another dispatch", func(t *testing.T) {
		for what, change := range map[string]func(*Marker){
			"dispatch": func(m *Marker) { m.DispatchID = "d-0002" },
			"instance": func(m *Marker) { m.Instance = "/ws/inst-2" },
			"root":     func(m *Marker) { m.WorkspaceRoot = "/other" },
		} {
			r := newMoveRig(t)
			r.pass()
			r.keep(sessA, keptState(r.clock.now()))
			other := testMarker(sessB)
			change(&other)
			r.mark(other)
			r.goesOn(continued)
			for range 3 {
				r.pass()
			}
			if ms := r.markers(); len(ms) != 2 || ms[sessA] != testMarker(sessA) || ms[sessB] != other {
				t.Fatalf("%s: markers = %v, want both as they were", what, ms)
			}
			if got := dialogState(t, r.home, sessA); got.Attempts != 2 {
				t.Fatalf("%s: attempts = %d, want 2", what, got.Attempts)
			}
			if n := strings.Count(r.log.String(), "isn't its own dispatch's"); n != 1 {
				t.Fatalf("%s: said %d times, want once: %s", what, n, r.log.String())
			}
			if lines := r.lines(); slices.Contains(lines, "a//gone") {
				t.Fatalf("%s: lines = %v, want none that says gone", what, lines)
			}
		}
	})
	t.Run("one that can't be read", func(t *testing.T) {
		r := newMoveRig(t)
		path := filepath.Join(hostdir.ObserverWatchedDir(r.home), sessB+".json")
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.goesOn(continued)
		r.pass()
		if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
			t.Fatalf("the marker in the way = %q, %v, want it left alone", data, err)
		}
		r.wantLines("a//can't tell")
	})
	t.Run("one whose own move isn't on the record", func(t *testing.T) {
		r := newMoveRig(t)
		there := testMarker(sessB)
		there.PreviousID = sessC
		r.mark(there)
		r.goesOn(continued)
		r.pass()
		r.wantLines("a//can't tell", "b/c/working")
		r.pass()
		r.wantLines("a//can't tell", "b/c/working", "b/a/working")
	})
}

// TestAnEarlierMarkerIsMoved reads a marker as a niwa before the two ids
// wrote it.
func TestAnEarlierMarkerIsMoved(t *testing.T) {
	r := newMoveRig(t)
	path := filepath.Join(hostdir.ObserverWatchedDir(r.home), sessA+".json")
	body := `{"session_id":"` + sessA + `","dispatch_id":"d-0001","workspace_root":"/ws","instance":"/ws/inst-1","dispatched_at":"2026-11-29T10:00:00Z"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.markers()[sessA]; got.Recorded() != sessA {
		t.Fatalf("recorded id = %q, want the marker's own", got.Recorded())
	}
	r.goesOn(continued)
	r.pass()
	if got := r.markers()[sessB]; got.Recorded() != sessA {
		t.Fatalf("marker = %+v, want it moved with its recorded id kept", got)
	}
}

// TestAMarkerNamesOnlyBareIDs refuses the two new ids like the others.
func TestAMarkerNamesOnlyBareIDs(t *testing.T) {
	for what, change := range map[string]func(*Marker){
		"recorded":        func(m *Marker) { m.RecordedID = "../x" },
		"previous":        func(m *Marker) { m.PreviousID = "../x" },
		"its own earlier": func(m *Marker) { m.PreviousID = m.SessionID },
	} {
		m := testMarker(sessA)
		change(&m)
		if err := WriteMarker(t.TempDir(), m); err == nil {
			t.Errorf("%s: a marker naming %+v was written", what, m)
		}
	}
}

// TestNoMoveWhileAnActRuns holds a move back while the session's act runs and
// makes it on the first pass after, with what the act counted.
func TestNoMoveWhileAnActRuns(t *testing.T) {
	release := make(chan struct{})
	h := newActHarness(t, func(q UnstickRequest) UnstickResult {
		<-release
		return delivered(q)
	}, nil)
	moved := false
	h.w.cfg.CurrentID = func(m Marker) CurrentIDs {
		if moved && m.SessionID == sessA {
			return resumed
		}
		return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
	}
	pass := func() {
		t.Helper()
		if err := h.w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	moved = true
	h.r.set(runner.Listing{Rows: []runner.Row{busy(sessB, sessA[:8])}}, nil)
	pass()
	watched := hostdir.ObserverWatchedDir(h.home)
	if ms, _ := ReadMarkers(watched); len(ms) != 1 || ms[0].SessionID != sessA {
		t.Fatalf("markers = %v, want the old one while its act runs", ms)
	}
	close(release)
	h.waitAct(t)
	pass()
	if ms, _ := ReadMarkers(watched); len(ms) != 1 || ms[0].SessionID != sessB {
		t.Fatalf("markers = %v, want the new one once its act ended", ms)
	}
	if st := dialogState(t, h.home, sessB); len(st.Wakes) != 1 || !st.InFlight.IsZero() {
		t.Fatalf("state = %+v, want the act's one wake", st)
	}
	lineWithOutcome(t, h.home)
}

// TestAlertsFollowASession moves a session standing on a question, with its
// first alert out: nothing is sent again, nothing says the old one cleared,
// and the repeat comes on time, a restarted watcher's included.
func TestAlertsFollowASession(t *testing.T) {
	for _, restart := range []bool{false, true} {
		home := testHome(t, sessA)
		setTestRoute(t, home, false)
		send := &recordingSend{}
		texts := map[string]string{sessA: questionTranscript, sessB: questionTranscript}
		w, reader := alertWatcher(t, home, []runner.Row{questionRow(sessA, "/p", "proj")}, send, texts)
		now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
		moved := false
		current := func(m Marker) CurrentIDs {
			if moved && m.SessionID == sessA {
				return continued
			}
			return CurrentIDs{Running: m.SessionID, Recorded: m.Recorded(), Certain: true}
		}
		w.cfg.CurrentID, w.cfg.Now = current, func() time.Time { return now }
		pass := func(at time.Duration) {
			t.Helper()
			now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).Add(at)
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		pass(0)
		moved = true
		reader.set(runner.Listing{Rows: []runner.Row{questionRow(sessB, "/p", "proj")}}, nil)
		if restart {
			w = NewWatcher(w.cfg, "v")
		}
		pass(2 * time.Minute)
		pass(14 * time.Minute)
		if got := send.sent(); len(got) != 1 {
			t.Fatalf("restart %v: sent %+v, want the first alert alone", restart, got)
		}
		pass(16 * time.Minute)
		if got := send.sent(); len(got) != 2 || got[1].Kind != AlertRepeat {
			t.Fatalf("restart %v: sent %+v, want the repeat due by now", restart, got)
		}
	}
}

// TestTheAlertThatWentOutFirstStands merges two alert states.
func TestTheAlertThatWentOutFirstStands(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	none, first, later := AlertState{}, AlertState{FirstAlert: at}, AlertState{FirstAlert: at.Add(time.Minute)}
	for _, c := range []struct {
		what         string
		moved, there AlertState
		want         bool
	}{
		{"neither sent", none, none, true},
		{"only the old one sent", first, none, true},
		{"only the new one sent", none, first, false},
		{"the old one sent first", first, later, true},
		{"the new one sent first", later, first, false},
		{"the same alert, carried on under the new id", first, first, false},
	} {
		if got := earlierAlert(c.moved, c.there); got != c.want {
			t.Errorf("%s: the moved state stands = %v, want %v", c.what, got, c.want)
		}
	}
}

// TestWhatTheWatcherRemembersMoves carries a skipped answer and a decision
// kept in memory to the new id.
func TestWhatTheWatcherRemembersMoves(t *testing.T) {
	r := newMoveRig(t)
	r.w.last[sessA] = Reading{Class: ClassWorking}
	r.w.seenLive[sessA] = true
	r.w.sizes[sessA] = 9
	r.w.liveAtBoot = map[string]bool{sessA: true}
	r.w.orphanUnreadable = map[string]bool{sessA: true}
	r.w.stopUnkept = map[string]BringBackState{sessA: {Cause: CauseUsageLimit}}
	r.w.renameSession(sessA, sessB)
	if r.w.last[sessB].Class != ClassWorking || !r.w.seenLive[sessB] || !r.w.liveAtBoot[sessB] || !r.w.orphanUnreadable[sessB] || r.w.stopUnkept[sessB].Cause != CauseUsageLimit {
		t.Errorf("not everything moved: %+v", r.w)
	}
	if len(r.w.last)+len(r.w.seenLive)+len(r.w.liveAtBoot)+len(r.w.orphanUnreadable)+len(r.w.stopUnkept) != 5 {
		t.Error("something is still kept under the old id")
	}
	if len(r.w.sizes) != 0 {
		t.Errorf("sizes = %v, want none: the new id has another transcript", r.w.sizes)
	}
}

// TestASkippedSessionIsDecidedFirstUnderItsNewID has the answer gate name a
// session by the id it had when its asks were skipped.
func TestASkippedSessionIsDecidedFirstUnderItsNewID(t *testing.T) {
	r := newMoveRig(t)
	const other = "aaaaaaaa-0000-4000-8000-000000000000"
	r.mark(testMarker(other))
	var order []string
	r.cfg = func(c *Config) {
		c.PassBegin = func(time.Time) []string { return []string{sessA} }
		c.Facts = func(m Marker, _ time.Time) SessionFacts {
			order = append(order, m.SessionID)
			return readFacts()
		}
	}
	r.restart()
	r.ids[sessA] = continued
	r.reader.set(runner.Listing{Rows: []runner.Row{waitingRowFor(other, "sandbox request"), waitingRowFor(sessB, "sandbox request")}}, nil)
	r.pass()
	if len(order) < 2 || order[0] != sessB {
		t.Fatalf("decided in the order %v, want the skipped session first", order)
	}
}

// TestASessionThatMovesTwiceNamesEachID continues a session again before the
// line of its first move is on the record: the second move waits for it, so
// the record links all three ids.
func TestASessionThatMovesTwiceNamesEachID(t *testing.T) {
	r := newMoveRig(t)
	r.pass()
	next := testMarker(sessB)
	next.RecordedID, next.PreviousID = sessA, sessA
	r.mark(next)
	if err := RemoveMarker(hostdir.ObserverWatchedDir(r.home), sessA); err != nil {
		t.Fatal(err)
	}
	r.ids[sessB] = CurrentIDs{Running: sessC, Recorded: sessA, Certain: true}
	r.reader.set(runner.Listing{Rows: []runner.Row{busy(sessC, sessA[:8])}}, nil)
	r.pass()
	moved := r.clock.t
	r.pass()
	r.wantLines("a//working", "b/a/can't tell", "c/b/working")
	want := testMarker(sessC)
	want.RecordedID = sessA
	ms := r.markers()
	left := ms[sessC].IDLeftAt
	if len(ms) != 1 || r.withoutLeft(ms[sessC], moved, true) != want {
		t.Fatalf("markers = %v, want the third id's alone, with the first as recorded", ms)
	}
	// No later pass and no restart moves the time the second id was left.
	r.pass()
	r.restart()
	r.pass()
	if got := r.markers()[sessC].IDLeftAt; !got.Equal(left) {
		t.Fatalf("the second id was left at %v, and at %v after a restart", left, got)
	}
	if ids := sessionIDs(mustRecord(t, r.home)); !slices.Equal(ids[sessC], []string{sessA, sessB, sessC}) {
		t.Fatalf("ids = %v, want all three as one session's", ids)
	}
}

func mustRecord(t *testing.T, home string) []recordLine {
	t.Helper()
	lines, err := readHostRecord(home)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// TestASessionThatEndsAsItMovesLeavesNoMarker has the first pass under the new
// id record the session finished, which ends the watching of it.
func TestASessionThatEndsAsItMovesLeavesNoMarker(t *testing.T) {
	r := newMoveRig(t)
	r.pass()
	r.goesOn(continued)
	r.reader.set(runner.Listing{}, nil)
	r.pass()
	r.wantLines("a//working", "b/a/gone")
	if ms := r.markers(); len(ms) != 0 {
		t.Fatalf("markers = %v, want none", ms)
	}
}

// TestARecordedIDThatChangesAloneIsKept has niwa resume bring a session back
// under the id it already runs under, so only niwa's records change.
func TestARecordedIDThatChangesAloneIsKept(t *testing.T) {
	r := newMoveRig(t)
	r.goesOn(continued)
	r.pass()
	r.ids[sessB] = resumed
	changed := r.clock.t
	r.pass()
	if got := r.withoutLeft(r.markers()[sessB], changed, true); got != testMarker(sessB) {
		t.Fatalf("marker = %+v, want one id for both", got)
	}
	r.wantLines("b/a/working")
}

// TestAnIDLeftBehindIsNoUndispatchedSession has a route read every live
// session: the id a marked one runs under isn't read as a session of its own.
func TestAnIDLeftBehindIsNoUndispatchedSession(t *testing.T) {
	r := newMoveRig(t)
	setTestRoute(t, r.home, false)
	r.cfg = func(c *Config) { c.Send = (&recordingSend{}).send }
	r.restart()
	r.goesOn(CurrentIDs{Running: sessB})
	r.pass()
	r.wantLines("a//can't tell")
}

// TestTwoAlertStatesMerge moves an alert state onto one already there.
func TestTwoAlertStatesMerge(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		what               string
		moved, there, want time.Time
	}{
		{"the old one was sent first", at, at.Add(time.Minute), at},
		{"the new one was sent first", at.Add(time.Minute), at, at},
	} {
		home := testHome(t)
		for id, first := range map[string]time.Time{sessA: c.moved, sessB: c.there} {
			if err := WriteAlertState(home, id, AlertState{Class: ClassPermissionPrompt, FirstAlert: first}); err != nil {
				t.Fatal(err)
			}
		}
		if err := moveAlertState(home, sessA, sessB); err != nil {
			t.Fatal(err)
		}
		states, bad := ReadAlertStates(home)
		if len(bad) != 0 || len(states) != 1 || !states[sessB].FirstAlert.Equal(c.want) {
			t.Errorf("%s: states = %v, %v, want the one from %v under the new id", c.what, states, bad, c.want)
		}
	}
}

// TestAStopIsCorrectedByEitherID corrects a stop that began under the first
// id, naming the session by its second.
func TestAStopIsCorrectedByEitherID(t *testing.T) {
	r := newMoveRig(t)
	r.reader.set(runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}, nil)
	r.pass()
	r.goesOn(continued)
	r.pass()
	stops := readStops(t, r.home)
	if len(stops) != 1 {
		t.Fatalf("stops = %+v, want one", stops)
	}
	line, err := Correct(r.home, sessB, stops[0].T, ClassQuestionDialog, "", r.clock.now())
	if err != nil || line.Session != sessA {
		t.Fatalf("correction = %+v, %v, want one filed under the id the stop began with", line, err)
	}
	if s, err := ReadSummary(r.home); err != nil || s.Corrected != 1 {
		t.Fatalf("summary = %+v, %v, want one corrected", s, err)
	}
}

// TestACorrectionNeverPicksBetweenSessions names a stop by a leading part that
// one of a moved session's two ids shares with another session, which stopped
// on the same pass. Either way it's refused and nothing is written, and the
// moved session's own id in full still finds its stop.
func TestACorrectionNeverPicksBetweenSessions(t *testing.T) {
	for _, c := range []struct{ what, other, part, full string }{
		{"the first id", "aaaaaaaa-9999-4999-8999-999999999999", "aaaaaaaa", sessA},
		{"the id it runs under now", "bbbbbbbb-9999-4999-8999-999999999999", "bbbbbbbb", sessB},
	} {
		t.Run(c.what, func(t *testing.T) {
			r := newMoveRig(t)
			r.mark(testMarker(c.other))
			other := waitingRowFor(c.other, "sandbox request")
			r.reader.set(runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request"), other}}, nil)
			r.pass()
			r.goesOn(continued)
			r.reader.set(runner.Listing{Rows: []runner.Row{busy(sessB, sessA[:8]), other}}, nil)
			r.pass()
			stops := readStops(t, r.home)
			if len(stops) != 2 || !stops[0].T.Equal(stops[1].T) {
				t.Fatalf("stops = %+v, want one of each session at the same time", stops)
			}
			_, err := Correct(r.home, c.part, stops[0].T, ClassQuestionDialog, "", r.clock.now())
			if err == nil || !strings.Contains(err.Error(), "more than one session") {
				t.Fatalf("a part both sessions have: %v, want it refused", err)
			}
			if got, err := readCorrections(r.home); err != nil || len(got) != 0 {
				t.Fatalf("corrections = %+v, %v, want none", got, err)
			}
			if line, err := Correct(r.home, c.full, stops[0].T, ClassQuestionDialog, "", r.clock.now()); err != nil || line.Session != sessA {
				t.Fatalf("correction by the full id = %+v, %v, want the moved session's", line, err)
			}
		})
	}
}

// TestAnOddPreviousSessionIsDropped reads a line whose previous id is no bare
// name, or its own: the line stands, the tie doesn't.
func TestAnOddPreviousSessionIsDropped(t *testing.T) {
	for _, prev := range []string{"../x", sessA} {
		raw := `{"t":"2026-12-01T10:00:00Z","kind":"` + kindSession + `","session":"` + sessA + `","class":"` + string(ClassWorking) + `","reason":"r","previous_session":"` + prev + `"}`
		l, ok := parseRecordLine([]byte(raw))
		if !ok || l.session == nil || l.session.PreviousSession != "" {
			t.Errorf("previous_session %q read as %+v, %v", prev, l.session, ok)
		}
	}
}
