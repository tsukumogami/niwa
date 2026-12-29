package removalpass_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// thirdID and fourthID are sessions of another instance, whose markers vanish.
const (
	thirdID  = "88888888-0000-4000-8000-000000000001"
	fourthID = "88888888-0000-4000-8000-000000000002"
)

// readings runs hooks during the readings of the owed wakes and counts them.
type readings struct {
	n int
	// before runs right before a reading begins, listed after the names in the
	// marker folder are read and before the markers are opened, marked after
	// that, and opening before a state file is opened.
	before, listed, marked, opening func(n int)
}

func (r *readings) run(hook func(n int)) {
	if hook != nil {
		hook(r.n)
	}
}

func (r *readings) watch(t *testing.T) {
	t.Helper()
	removalpass.SetReadMarkers(t, func(dir string) (markers []observe.Marker, bad []error) {
		r.n++
		r.run(r.before)
		names, err := os.ReadDir(dir)
		if err != nil {
			return nil, []error{err}
		}
		r.run(r.listed)
		now, unread := observe.ReadMarkers(dir)
		there := map[string]observe.Marker{}
		for _, m := range now {
			there[m.SessionID] = m
		}
		// Only what the folder held when it was listed is opened.
		for _, name := range names {
			id := strings.TrimSuffix(name.Name(), ".json")
			if m, ok := there[id]; ok {
				markers = append(markers, m)
			} else if _, err := os.Lstat(filepath.Join(dir, name.Name())); err != nil {
				bad = append(bad, fmt.Errorf("skipping the marker %q: %w", name.Name(), err))
			}
		}
		r.run(r.marked)
		return markers, append(bad, unread...)
	})
	removalpass.SetReadState(t, func(home, id string, next func(home, id string) (observe.UnstickState, error)) (observe.UnstickState, error) {
		r.run(r.opening)
		return next(home, id)
	})
}

// openedLate has the state file of a session vanish between the look at it and
// the opening, in the readings that drop says.
func openedLate(t *testing.T, id string, drop func() bool) {
	t.Helper()
	removalpass.SetReadState(t, func(home, of string, next func(home, id string) (observe.UnstickState, error)) (observe.UnstickState, error) {
		if of != id || !drop() {
			return next(home, of)
		}
		path := filepath.Join(observe.UnstickDir(home), id+".json")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
		return observe.UnstickState{}, fmt.Errorf("the unstick state: opening it: %w", &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist})
	})
}

func newVanishing(t *testing.T) (*cut, *readings) {
	t.Helper()
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	r := &readings{}
	r.watch(t)
	return c, r
}

func (c *cut) markerPath(id string) string {
	return filepath.Join(hostdir.ObserverWatchedDir(c.w.Home), id+".json")
}

func (c *cut) statePath(id string) string {
	return filepath.Join(observe.UnstickDir(c.w.Home), id+".json")
}

// elsewhereMarker is the marker of a session of another instance.
func (c *cut) elsewhereMarker() observe.Marker {
	m := c.marker(strayID)
	m.DispatchID, m.Instance = c.w.Running.DispatchID, c.w.Running.Dir
	return m
}

// one checks that the instance's one keep says want, or that there is none when
// want is empty, and how many readings it took.
func (c *cut) one(t *testing.T, r *readings, want string, reads int) {
	t.Helper()
	keeps := c.keeps(t)
	if want == "" && len(keeps) != 0 || want != "" && (len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, want)) {
		t.Errorf("the instance's keeps are %+v, want %q", keeps, want)
	}
	if r.n != reads {
		t.Errorf("the watcher's files were read %d times, want %d", r.n, reads)
	}
}

// The marker of a session that is finished or gone, removed between the listing
// and the opening in the second reading, keeps no instance.
func TestOwedWakes_AMarkerVanishesInTheSecondReading(t *testing.T) {
	for name, of := range map[string]func(c *cut) observe.Marker{
		"of this instance":    func(c *cut) observe.Marker { return c.marker(c.w.Stopped.ID) },
		"of another instance": (*cut).elsewhereMarker,
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newVanishing(t)
			m := of(c)
			c.mark(t, m)
			r.listed = func(n int) {
				if n == 2 {
					remove(t, c.markerPath(m.SessionID))
				}
			}
			c.one(t, r, "", 3)
		})
	}
}

// A state file that is there when niwa looks and gone when niwa opens it, in the
// second reading, keeps no instance either.
func TestOwedWakes_AStateFileVanishesInTheSecondReading(t *testing.T) {
	for name, of := range map[string]func(c *cut) observe.Marker{
		"of this instance":    func(c *cut) observe.Marker { return c.marker(c.w.Stopped.ID) },
		"of another instance": (*cut).elsewhereMarker,
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newVanishing(t)
			m := of(c)
			if m.SessionID == c.w.Stopped.ID {
				c.mark(t, m)
			} else {
				// Nothing says for sure where the other one worked.
				c.brokenLine(t)
			}
			c.state(t, m.SessionID, observe.UnstickState{})
			openedLate(t, m.SessionID, func() bool { return r.n == 2 })
			// A marker that vanishes in the first reading leads to the second.
			third := c.elsewhereMarker()
			third.SessionID = thirdID
			c.mark(t, third)
			r.listed = func(n int) {
				if n == 1 {
					remove(t, c.markerPath(thirdID))
				}
			}
			c.one(t, r, "", 3)
		})
	}
}

// A session with a wake owed is met by a reading at each step of its move to
// another id: the new marker is written, the state file renamed, and the old
// marker removed. The wake counts whichever reading meets which of the steps.
func TestOwedWakes_AMoveMetInAnyReading(t *testing.T) {
	type met struct {
		at, from, to int
		when         string
	}
	var cases []met
	for at := 1; at <= 3; at++ {
		for from := range 3 {
			for to := from; to <= 3; to++ {
				for _, when := range []string{"listed", "marked", "opening"} {
					cases = append(cases, met{at, from, to, when})
					if to == from {
						break // Nothing is done during the reading.
					}
				}
			}
		}
	}
	c, r := newVanishing(t)
	old := c.w.Stopped.ID
	for _, k := range cases {
		// from is how many steps come before the reading begins, to how many are
		// done once its hook has run. The rest come before the next reading.
		t.Run(fmt.Sprintf("reading %d, steps %d to %d when %s", k.at, k.from, k.to, k.when), func(t *testing.T) {
			for _, id := range []string{old, newID, thirdID, fourthID} {
				remove(t, c.markerPath(id))
				remove(t, c.statePath(id))
			}
			*r = readings{}
			c.mark(t, c.marker(old))
			c.owe(t, old)
			c.transcript(t, newID)
			steps := []func(){
				func() { c.mark(t, c.movedMarker()) },
				func() {
					if err := os.Rename(c.statePath(old), c.statePath(newID)); err != nil {
						t.Error(err)
					}
				},
				func() { remove(t, c.markerPath(old)) },
			}
			done := 0
			upTo := func(n int) {
				for ; done < n; done++ {
					steps[done]()
				}
			}
			// Another session's marker vanishes in each reading before, so that
			// there is a next one for the move to meet.
			others := []string{thirdID, fourthID}[:k.at-1]
			for _, id := range others {
				m := c.elsewhereMarker()
				m.SessionID = id
				c.mark(t, m)
			}
			r.before = func(n int) {
				if n == k.at {
					upTo(k.from)
				} else if n > k.at {
					upTo(len(steps))
				}
			}
			hook := func(when string) func(n int) {
				return func(n int) {
					if when == "listed" && n <= len(others) {
						remove(t, c.markerPath(others[n-1]))
					}
					if n == k.at && when == k.when {
						upTo(k.to)
					}
				}
			}
			r.listed, r.marked, r.opening = hook("listed"), hook("marked"), hook("opening")
			keeps := c.keeps(t)
			if r.n < k.at {
				t.Fatalf("the watcher's files were read %d times, so no reading met the move", r.n)
			}
			// Two markers for one session keep the instance too.
			if len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, owes) && !strings.Contains(keeps[0].Evidence, "two of the watcher's markers name it") {
				t.Errorf("after %d readings the instance's keeps are %+v, want one that says niwa %s", r.n, keeps, owes)
			}
		})
	}
}

// A move in which nothing vanishes for the first reading: it lists the markers
// before the new one is written, still opens the old one, and finds the state
// file renamed. That looks like a session that never had a state file, so such a
// session gets a second reading every time: only that one finds the wake.
func TestOwedWakes_AMoveThatLooksLikeNoStateFile(t *testing.T) {
	c, r := newVanishing(t)
	old := c.w.Stopped.ID
	c.mark(t, c.marker(old))
	c.owe(t, old)
	c.transcript(t, newID)
	r.marked = func(n int) {
		if n == 1 {
			c.mark(t, c.movedMarker())
			if err := os.Rename(c.statePath(old), c.statePath(newID)); err != nil {
				t.Error(err)
			}
			remove(t, c.markerPath(old))
		}
	}
	c.one(t, r, owes, 2)
}

// A wake that one reading finds owed and a later one doesn't, with nothing
// vanished during the later one, isn't owed: a turn may have settled it in
// between. The later answer loses no wake. A move between the two takes the
// state file the earlier one found to another id, which counts as a file that
// vanished, so there is one more reading, and that one begins with the new marker
// there. Otherwise the watcher removes such a file only when nothing is owed or
// the instance is gone.
func TestOwedWakes_ALaterReadingSettlesTheWake(t *testing.T) {
	c, r := newVanishing(t)
	c.mark(t, c.marker(c.w.Stopped.ID))
	c.owe(t, c.w.Stopped.ID)
	c.mark(t, c.elsewhereMarker())
	r.listed = func(n int) {
		if n == 1 {
			remove(t, c.markerPath(strayID))
		}
	}
	r.before = func(n int) {
		if n == 2 {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
		}
	}
	c.one(t, r, "", 2)
}

// Niwa reads four times at most. A file that vanishes in the last one too leaves
// it unable to tell, also where an earlier reading had the wake owed and the last
// one has no entry for anything.
func TestOwedWakes_FilesVanishInEveryReading(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, c *cut, r *readings){
		"a marker": func(t *testing.T, c *cut, r *readings) {
			m := c.elsewhereMarker()
			r.before = func(int) { c.mark(t, m) }
			r.listed = func(int) { remove(t, c.markerPath(m.SessionID)) }
		},
		"a state file, the wake owed at first": func(t *testing.T, c *cut, r *readings) {
			id := c.w.Stopped.ID
			c.mark(t, c.marker(id))
			c.owe(t, id)
			// Read with something in it and gone when the files are listed, so no
			// reading but the first has an entry for it.
			r.before = func(n int) {
				if n > 1 {
					c.state(t, id, observe.UnstickState{})
				}
			}
			removalpass.SetStateIDs(t, func(home string, next func(string) ([]string, error)) ([]string, error) {
				remove(t, c.statePath(id))
				return next(home)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newVanishing(t)
			set(t, c, r)
			c.one(t, r, "whether niwa owes it a wake can't be told", 4)
		})
	}
}

// A session the watcher never acted on has no state file, and none vanished: it
// gets a second reading and no third.
func TestOwedWakes_ASessionWithoutAStateFile(t *testing.T) {
	c, r := newVanishing(t)
	c.mark(t, c.marker(c.w.Stopped.ID))
	c.one(t, r, "", 2)
}

// A state file somebody made by hand can hold nothing that says when it was
// written. It counts as none, and costs one reading more at most: listed again
// at each one, it would otherwise keep every instance for good.
func TestOwedWakes_AStateFileThatSaysNoTime(t *testing.T) {
	for name, id := range map[string]string{"of this instance's session": "", "of a session nothing names": strayID} {
		t.Run(name, func(t *testing.T) {
			c, r := newVanishing(t)
			if id == "" {
				id = c.w.Stopped.ID
			}
			c.mark(t, c.marker(c.w.Stopped.ID))
			c.state(t, id, observe.UnstickState{})
			writeFile(t, c.statePath(id), fmt.Sprintf("{\"schema\": %q}\n", observe.UnstickSchema))
			if keeps := c.keeps(t); len(keeps) != 0 {
				t.Errorf("the instance's keeps are %+v, want none", keeps)
			}
			if r.n > 3 {
				t.Errorf("the watcher's files were read %d times, want 3 at most", r.n)
			}
		})
	}
}
