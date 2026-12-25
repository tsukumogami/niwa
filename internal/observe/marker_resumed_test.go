package observe

import (
	"context"
	"os"
	"path/filepath"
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
	for name, c := range map[string]struct{ there, want []Marker }{
		"none":                          {nil, []Marker{under(sessB, "d-0001", "", "")}},
		"another session's":             {[]Marker{under(sessC, "d-0002", "", "")}, []Marker{under(sessB, "d-0001", "", ""), under(sessC, "d-0002", "", "")}},
		"another filled-in one":         {[]Marker{under(sessC, "fill-in", "", "")}, []Marker{under(sessB, "d-0001", "", ""), under(sessC, "fill-in", "", "")}},
		"under the recorded id":         {[]Marker{under(sessA, "d-0001", "", "")}, []Marker{under(sessA, "d-0001", "", "")}},
		"filled in, the recorded id":    {[]Marker{under(sessA, "fill-in", "", "")}, []Marker{under(sessA, "d-0001", "", "")}},
		"filled in, the new id":         {[]Marker{under(sessB, "fill-in", "", "")}, []Marker{under(sessB, "d-0001", "", "")}},
		"filled in, moved already":      {[]Marker{under(sessB, "fill-in", "", sessA)}, []Marker{under(sessB, "d-0001", "", sessA)}},
		"filled in, a third id":         {[]Marker{under(sessC, "fill-in", sessA, "")}, []Marker{under(sessC, "d-0001", sessA, "")}},
		"under a third id":              {[]Marker{under(sessC, "d-0001", "", "")}, []Marker{under(sessC, "d-0001", "", "")}},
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
