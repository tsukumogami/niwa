package observe

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestAResumedSessionKeepsItsMarker writes the marker of a session niwa resume
// brought back as sessB, whose records named it sessA, over each kind of
// marker the session can still have.
func TestAResumedSessionKeepsItsMarker(t *testing.T) {
	back := testMarker(sessB)
	back.DispatchedAt = back.DispatchedAt.Add(time.Hour)
	under := func(session, dispatch, recorded, previous string) Marker {
		m := testMarker(session)
		m.DispatchID, m.RecordedID, m.PreviousID = dispatch, recorded, previous
		return m
	}
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	// left is m once it no longer names sessA, whose transcript nobody reads.
	left := func(m Marker) Marker {
		m.IDLeftAt = back.DispatchedAt
		return m
	}
	// before is m with an id it left before the resume.
	before := func(m Marker) Marker {
		m.IDLeftAt = back.DispatchedAt.Add(-10 * time.Minute)
		return m
	}
	for name, c := range map[string]struct{ there, want []Marker }{
		"one that left an id before":    {[]Marker{before(under(sessA, "d-0001", "", ""))}, []Marker{before(under(sessA, "d-0001", "", ""))}},
		"none":                          {nil, []Marker{left(under(sessB, "d-0001", "", ""))}},
		"another session's":             {[]Marker{under(sessC, "d-0002", "", "")}, []Marker{left(under(sessB, "d-0001", "", "")), under(sessC, "d-0002", "", "")}},
		"another filled-in one":         {[]Marker{under(sessC, "fill-in", "", "")}, []Marker{left(under(sessB, "d-0001", "", "")), under(sessC, "fill-in", "", "")}},
		"under the recorded id":         {[]Marker{under(sessA, "d-0001", "", "")}, []Marker{under(sessA, "d-0001", "", "")}},
		"filled in, the recorded id":    {[]Marker{under(sessA, "fill-in", "", "")}, []Marker{under(sessA, "d-0001", "", "")}},
		"filled in, the new id":         {[]Marker{under(sessB, "fill-in", "", "")}, []Marker{left(under(sessB, "d-0001", "", ""))}},
		"filled in, moved already":      {[]Marker{under(sessB, "fill-in", "", sessA)}, []Marker{left(under(sessB, "d-0001", "", sessA))}},
		"filled in, a third id":         {[]Marker{under(sessC, "fill-in", sessA, "")}, []Marker{under(sessC, "d-0001", sessA, "")}},
		"under a third id":              {[]Marker{under(sessC, "d-0001", "", "")}, []Marker{left(under(sessC, "d-0001", "", ""))}},
		"both of a move not yet at end": {[]Marker{under(sessA, "d-0001", "", ""), under(sessC, "d-0001", sessA, sessA)}, []Marker{under(sessA, "d-0001", "", ""), under(sessC, "d-0001", sessA, sessA)}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, m := range c.there {
				if err := WriteMarker(dir, m); err != nil {
					t.Fatal(err)
				}
			}
			if err := WriteResumedMarker(dir, back, sessA); err != nil {
				t.Fatal(err)
			}
			got, bad := ReadMarkers(dir)
			if len(bad) != 0 || len(got) != len(c.want) {
				t.Fatalf("markers = %+v, unreadable %v, want %+v", got, bad, c.want)
			}
			for i, want := range c.want {
				// Every marker of the session has the resume's time.
				if want.DispatchID == back.DispatchID {
					want.DispatchedAt = back.DispatchedAt
				}
				if got[i] != want {
					t.Errorf("marker %d = %+v, want %+v", i, got[i], want)
				}
			}
		})
	}
}

// TestAMarkerWrittenDuringAPassStays has niwa resume write the session's
// marker after the pass read the markers and before it removes them. The pass
// records the session gone, which it was, and leaves the marker, so the next
// one reads the session again.
func TestAMarkerWrittenDuringAPassStays(t *testing.T) {
	for name, c := range map[string]struct {
		resumed bool
		want    int
	}{"written again": {true, 1}, "left as it was": {false, 0}} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			back := testMarker(sessB)
			back.DispatchedAt = back.DispatchedAt.Add(time.Hour)
			during := false
			r.cfg = func(cfg *Config) {
				trees := cfg.Trees
				cfg.Trees = func(ctx context.Context, q []TreeQuery) map[string]TreeReading {
					if during && c.resumed {
						if err := WriteResumedMarker(hostdir.ObserverWatchedDir(r.home), back, sessA); err != nil {
							t.Error(err)
						}
					}
					return trees(ctx, q)
				}
			}
			r.restart()
			r.pass()
			r.keep(sessA, keptState(r.clock.now()))
			r.reader.set(runner.Listing{}, nil)
			during = true
			r.pass()
			during = false
			r.wantLines("a//working", "a//gone")
			if got := len(r.markers()); got != c.want {
				t.Fatalf("%d markers left, want %d", got, c.want)
			}
			if !c.resumed {
				return
			}
			r.goesOn(resumed)
			r.pass()
			r.wantLines("a//working", "a//gone", "b/a/working")
			// What the watcher keeps of the session came with it.
			r.wantMoved(2)
		})
	}
}

// TestForgettingThePreviousIDKeepsWhatAResumeWrote has the marker of a moved
// session written again after the pass read it.
func TestForgettingThePreviousIDKeepsWhatAResumeWrote(t *testing.T) {
	read := testMarker(sessB)
	read.DispatchID, read.PreviousID = "fill-in", sessA
	back := testMarker(sessB)
	back.DispatchedAt = back.DispatchedAt.Add(time.Hour)
	asRead := read
	asRead.PreviousID = ""
	written := back
	written.IDLeftAt = back.DispatchedAt
	for name, c := range map[string]struct {
		resumed bool
		want    Marker
	}{"as it was read": {false, asRead}, "written again": {true, written}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := WriteMarker(dir, read); err != nil {
				t.Fatal(err)
			}
			if c.resumed {
				if err := WriteResumedMarker(dir, back, sessA); err != nil {
					t.Fatal(err)
				}
			}
			if err := forgetPreviousID(dir, read); err != nil {
				t.Fatal(err)
			}
			if got, bad := ReadMarkers(dir); len(bad) != 0 || len(got) != 1 || got[0] != c.want {
				t.Fatalf("markers = %+v, unreadable %v, want %+v", got, bad, c.want)
			}
		})
	}
}

// duringList runs during while a pass reads the listing, after it moved the
// markers and before it writes any again.
type duringList struct {
	runner.Reader
	during func()
}

func (d duringList) List(ctx context.Context) (runner.Listing, error) {
	d.during()
	return d.Reader.List(ctx)
}

// TestAMovedMarkerWrittenDuringAPassKeepsItsTime has the pass that moves the
// session write the moved marker again after niwa resume did.
func TestAMovedMarkerWrittenDuringAPassKeepsItsTime(t *testing.T) {
	r := newMoveRig(t)
	back := testMarker(sessB)
	back.DispatchedAt = back.DispatchedAt.Add(time.Hour)
	r.cfg = func(cfg *Config) {
		cfg.Reader = duringList{cfg.Reader, func() {
			if r.markers()[sessB].PreviousID != sessA {
				return
			}
			if err := WriteResumedMarker(hostdir.ObserverWatchedDir(r.home), back, sessA); err != nil {
				t.Error(err)
			}
		}}
	}
	r.restart()
	r.pass()
	r.goesOn(resumed)
	r.pass()
	got := r.markers()
	if m := got[sessB]; len(got) != 1 || m.PreviousID != "" || !m.DispatchedAt.Equal(back.DispatchedAt) {
		t.Fatalf("markers = %+v, want the one niwa resume wrote, without the previous id", got)
	}
}

// TestRemovingAReadMarker covers what a pass can find in the marker's place.
func TestRemovingAReadMarker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessA+markerSuffix)
	read := testMarker(sessA)
	if gone, err := removeReadMarker(dir, read); !gone || err != nil {
		t.Errorf("no marker: gone %v, %v, want gone", gone, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if gone, err := removeReadMarker(dir, read); gone || err == nil || !exists(path) {
		t.Errorf("a marker that can't be read: gone %v, %v, there %v, want it left and an error", gone, err, exists(path))
	}
}

// TestTheLaterTimeAnIDWasLeftIsKept has a marker take the place of others of
// its session: the latest time any of them left an id stays, and one with no
// such time, as an earlier niwa wrote it, says nothing about it on disk.
func TestTheLaterTimeAnIDWasLeftIsKept(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	early, late := now.Add(-20*time.Minute), now.Add(-10*time.Minute)
	at := func(session, recorded string, left time.Time) Marker {
		m := testMarker(session)
		m.RecordedID, m.IDLeftAt = recorded, left
		return m
	}
	for name, c := range map[string]struct {
		next, old Marker
		want      time.Time
	}{
		"a first move":                         {at(sessB, sessA, time.Time{}), at(sessA, "", time.Time{}), time.Time{}},
		"a first move, one left before":        {at(sessB, sessA, time.Time{}), at(sessA, "", early), early},
		"a second move":                        {at(sessC, sessA, early), at(sessB, sessA, early), now},
		"another of the session's, later":      {at(sessB, sessA, early), at(sessA, "", late), late},
		"another of the session's, earlier":    {at(sessB, sessA, late), at(sessA, "", early), late},
		"the recorded id alone changed":        {at(sessB, "", time.Time{}), at(sessB, sessA, time.Time{}), now},
		"another with an id the new one lacks": {at(sessB, sessA, late), at(sessC, "", early), now},
	} {
		if got := c.next.replacing(c.old, now); !got.IDLeftAt.Equal(c.want) {
			t.Errorf("%s: left at %v, want %v", name, got.IDLeftAt, c.want)
		}
	}

	dir := t.TempDir()
	if err := WriteMarker(dir, at(sessA, "", time.Time{})); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, sessA+markerSuffix))
	if err != nil || strings.Contains(string(data), "id_left_at") {
		t.Fatalf("a marker that left no id reads %s (%v)", data, err)
	}
	if ms, bad := ReadMarkers(dir); len(bad) != 0 || len(ms) != 1 || !ms[0].IDLeftAt.IsZero() {
		t.Fatalf("markers = %+v, %v, want one that left no id", ms, bad)
	}
}

// TestAWakeOwedOverAMoveGoesOutOnce has a session move away from an id between
// its stop and its wake. The wake stays owed while somebody may have typed
// under the id it left, and is sent once, under the new one.
func TestAWakeOwedOverAMoveGoesOutOnce(t *testing.T) {
	var sentAt []time.Time
	var sentTo []Marker
	h := newActHarness(t, delivered, nil)
	clock := &fakeClock{t: armAt}
	h.w.cfg.Now = clock.now
	h.w.cfg.Unstick = func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult {
		sentAt, sentTo = append(sentAt, clock.t), append(sentTo, m)
		return h.f.unstick(ctx, m, req)
	}
	// Package cli counts the time an id was left this way.
	h.w.cfg.Facts = func(m Marker, now time.Time) SessionFacts {
		f := readFacts()
		if now.Sub(m.IDLeftAt) < PersonWindow {
			f.LastUnattributedActivity.Value = m.IDLeftAt
		}
		return f
	}
	h.w.cfg.CurrentID = func(m Marker) CurrentIDs {
		return CurrentIDs{Running: sessC, Recorded: sessFirst, Certain: true}
	}
	continueAct(t, h)
	if err := WriteUnstickState(h.home, sessA, UnstickState{
		Class: ClassPermissionPrompt, FirstSeen: armAt.Add(-time.Hour), Updated: armAt, Attempts: 1,
		PendingWake: &PendingWake{StoppedAt: armAt, TurnID: "turn-1", Class: ClassPermissionPrompt},
	}); err != nil {
		t.Fatal(err)
	}
	h.r.set(runner.Listing{Rows: []runner.Row{{ID: sessA[:8], SessionID: sessC, State: "stopped"}}}, nil)
	h.open(sessC, "toolu_1 Bash")
	pass(t, h.w)
	if st := dialogState(t, h.home, sessC); st.PendingWake == nil || len(sentAt) != 0 {
		t.Fatalf("right after the move: %d sent, state = %+v, want the wake owed", len(sentAt), st)
	}
	for clock.t.Before(armAt.Add(PersonWindow + 2*RefusedWait)) {
		pass(t, h.w)
		if !dialogState(t, h.home, sessC).InFlight.IsZero() {
			h.waitAct(t)
		}
	}
	if len(sentAt) != 1 || sentTo[0].SessionID != sessC || sentTo[0].Recorded() != sessFirst || !h.f.requests()[0].Finish {
		t.Fatalf("sent at %v to %+v, want the owed wake once, to the new id", sentAt, sentTo)
	}
	if after := sentAt[0].Sub(armAt); after < PersonWindow || after > PersonWindow+5*time.Minute {
		t.Fatalf("the wake went out %v after the move, want about %v", after, PersonWindow)
	}
	if st := dialogState(t, h.home, sessC); st.PendingWake != nil || len(st.Wakes) != 1 {
		t.Fatalf("state = %+v, want one wake and none owed", st)
	}
}
