package removalpass_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// newID is the id a session goes on under after a move.
const newID = "77777777-0000-4000-8000-000000000007"

// cut is a session that niwa stopped in the middle of a tool call, long enough
// ago that nothing else holds its instance.
type cut struct {
	w            *fixturews.Workspace
	now, stopped time.Time
}

func newCut(t *testing.T, w *fixturews.Workspace) *cut {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	c := &cut{w: w, now: now, stopped: now.Add(-90 * time.Hour)}
	if err := hostdir.EnsureObserverTree(w.Home); err != nil {
		t.Fatal(err)
	}
	c.transcript(t, w.Stopped.ID)
	return c
}

// prompt is a person's prompt, and answer the model's, each at a time.
func (c *cut) prompt(t *testing.T, id string, at time.Time) string {
	return marshal(t, map[string]any{
		"type": "user", "uuid": id, "timestamp": at.Format(time.RFC3339Nano),
		"turnOrigin": "human", "promptSource": "typed", "origin": map[string]string{"kind": "human"},
		"message": map[string]any{"role": "user", "content": "do the task"},
	}) + "\n"
}

// answer's line ends the turn unless its content calls a tool.
func (c *cut) answer(t *testing.T, id string, at time.Time, content map[string]any) string {
	stop := "end_turn"
	if content["type"] == "tool_use" {
		stop = "tool_use"
	}
	return marshal(t, map[string]any{
		"type": "assistant", "uuid": id, "timestamp": at.Format(time.RFC3339Nano),
		"message": map[string]any{"id": "msg-" + id, "role": "assistant", "model": "a-model", "stop_reason": stop, "content": []any{content}},
	}) + "\n"
}

// transcript writes the transcript of the session under id: the turn the stop
// cut, and after it more.
func (c *cut) transcript(t *testing.T, id string, more ...string) {
	t.Helper()
	call := map[string]any{"type": "tool_use", "id": "tool-1", "name": "Bash", "input": map[string]string{"command": "true"}}
	at := filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Stopped)), id+".jsonl")
	writeFile(t, at, c.prompt(t, "prompt-1", c.stopped.Add(-10*time.Hour))+
		c.answer(t, "call-1", c.stopped.Add(-time.Minute), call)+strings.Join(more, ""))
}

// laterTurn is a prompt and its answer, ten hours after the stop.
func (c *cut) laterTurn(t *testing.T) string {
	at := c.stopped.Add(10 * time.Hour)
	return c.prompt(t, "prompt-2", at) + c.answer(t, "answer-2", at.Add(time.Minute), map[string]any{"type": "text", "text": "done"})
}

// laterCut is a prompt that long after the stop whose turn was cut off in the
// middle of a tool call.
func (c *cut) laterCut(t *testing.T, after time.Duration) string {
	at := c.stopped.Add(after)
	call := map[string]any{"type": "tool_use", "id": "tool-2", "name": "Bash", "input": map[string]string{"command": "true"}}
	return c.prompt(t, "prompt-2", at) + c.answer(t, "call-2", at.Add(time.Second), call)
}

// keepAlive is a scheduled prompt that was answered, eleven hours after the stop.
func (c *cut) keepAlive(t *testing.T) string {
	at := c.stopped.Add(11 * time.Hour)
	return strings.ReplaceAll(c.prompt(t, "prompt-3", at), `"human"`, `"scheduled"`) +
		c.answer(t, "answer-3", at.Add(time.Minute), map[string]any{"type": "text", "text": "done"})
}

func (c *cut) pending() *observe.PendingWake {
	return &observe.PendingWake{StoppedAt: c.stopped, TurnID: "call-1"}
}

func (c *cut) dropped() *observe.DroppedWake {
	return &observe.DroppedWake{StoppedAt: c.stopped, TurnID: "call-1", DroppedAt: c.stopped.Add(24 * time.Hour), Why: "expired"}
}

func (c *cut) state(t *testing.T, id string, st observe.UnstickState) {
	t.Helper()
	st.Updated = c.stopped
	if err := observe.WriteUnstickState(c.w.Home, id, st); err != nil {
		t.Fatal(err)
	}
}

func (c *cut) marker(id string) observe.Marker {
	s := c.w.Stopped
	return observe.Marker{SessionID: id, DispatchID: s.DispatchID, WorkspaceRoot: s.Root, Instance: s.Dir, DispatchedAt: fixturews.Created}
}

func (c *cut) mark(t *testing.T, m observe.Marker) {
	t.Helper()
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(c.w.Home), m); err != nil {
		t.Fatal(err)
	}
}

// movedMarker is the marker of a session that went on under newID.
func (c *cut) movedMarker() observe.Marker {
	m := c.marker(newID)
	m.RecordedID, m.PreviousID = c.w.Stopped.ID, c.w.Stopped.ID
	return m
}

// keeps is what holds the stopped session's instance.
func (c *cut) keeps(t *testing.T) []removal.Check {
	t.Helper()
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, c.w.Home)
	if err != nil {
		t.Fatal(err)
	}
	facts, read := removalpass.UnitSessionFacts(context.Background(), c.w.Root, c.w.Stopped.Dir, jobs, c.now, io.Discard)
	if !read {
		t.Fatal("the sessions' facts weren't read")
	}
	return removal.SessionKeeps(facts, c.now)
}

const (
	owes     = "still owes it a wake"
	gaveUp   = "gave up on waking it"
	turnOpen = "whether it has had a turn since can't be told"
	cutOff   = "whether the turn it has had since ran to its end can't be told"
	noTurn   = "niwa began to act on it, and no turn since shows that it went on"
	unsure   = "niwa tried to stop it in the middle of its work, and whether the stop took effect can't be told"
)

// Each case is one state of the watcher's records and of the transcript. The
// words are the one reason the instance stays for, and none is an instance the
// session doesn't hold.
func TestOwedWakes(t *testing.T) {
	type kase struct {
		set  func(t *testing.T, c *cut)
		want string
	}
	pending := func(t *testing.T, c *cut, more ...string) {
		c.transcript(t, c.w.Stopped.ID, more...)
		c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
	}
	dropped := func(t *testing.T, c *cut, more ...string) {
		c.transcript(t, c.w.Stopped.ID, more...)
		c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped()})
	}
	unproven := func(t *testing.T, c *cut, turnID string, more ...string) {
		c.transcript(t, c.w.Stopped.ID, more...)
		d := c.dropped()
		d.Why, d.TurnID = "turn-unproven", turnID
		c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
	}
	unconfirmed := func(t *testing.T, c *cut, given bool, more ...string) {
		c.transcript(t, c.w.Stopped.ID, more...)
		st := observe.UnstickState{PendingWake: c.pending()}
		st.PendingWake.UnconfirmedStop = true
		if given {
			st = observe.UnstickState{DroppedWake: c.dropped()}
			st.DroppedWake.UnconfirmedStop = true
		}
		c.state(t, c.w.Stopped.ID, st)
	}
	// secondTurn is a prompt and its answer, fourteen hours after the stop.
	secondTurn := func(t *testing.T, c *cut) string {
		at := c.stopped.Add(14 * time.Hour)
		return c.prompt(t, "prompt-3", at) + c.answer(t, "answer-3", at.Add(time.Minute), map[string]any{"type": "text", "text": "done"})
	}
	noPrompt := func(t *testing.T, c *cut) string {
		return c.answer(t, "answer-2", c.stopped.Add(time.Hour), map[string]any{"type": "text", "text": "done"})
	}
	unreadable := func(t *testing.T, c *cut) {
		path := c.w.TranscriptPath(c.w.Stopped)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, k := range map[string]kase{
		"no marker and no state file": {func(*testing.T, *cut) {}, ""},
		"a marker, and a state that owes nothing": {func(t *testing.T, c *cut) {
			c.mark(t, c.marker(c.w.Stopped.ID))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{})
		}, ""},

		"an owed wake":                     {func(t *testing.T, c *cut) { pending(t, c) }, owes},
		"an owed wake, a turn since":       {func(t *testing.T, c *cut) { pending(t, c, c.laterTurn(t)) }, ""},
		"an owed wake, an open line since": {func(t *testing.T, c *cut) { pending(t, c, noPrompt(t, c)) }, turnOpen},
		"an owed wake, no transcript to read": {func(t *testing.T, c *cut) {
			pending(t, c)
			unreadable(t, c)
		}, turnOpen},
		"an owed wake with no turn id": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped}})
		}, owes},
		"an owed wake with no turn id, a turn since": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped}})
		}, ""},

		"a dropped wake":                     {func(t *testing.T, c *cut) { dropped(t, c) }, gaveUp},
		"a dropped wake, a turn since":       {func(t *testing.T, c *cut) { dropped(t, c, c.laterTurn(t)) }, ""},
		"a dropped wake, an open line since": {func(t *testing.T, c *cut) { dropped(t, c, noPrompt(t, c)) }, turnOpen},
		"a dropped wake, no transcript to read": {func(t *testing.T, c *cut) {
			dropped(t, c)
			unreadable(t, c)
		}, turnOpen},
		"a dropped wake for a reason nobody knows": {func(t *testing.T, c *cut) {
			d := c.dropped()
			d.Why = "brand-new"
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
		}, gaveUp},
		// After an act whose outcome was lost, the watcher drops the wake it can't
		// show to be owed.
		"a dropped wake whose turn wasn't shown": {func(t *testing.T, c *cut) {
			unproven(t, c, "call-1")
		}, noTurn},
		"a dropped wake whose turn wasn't shown, a turn since": {func(t *testing.T, c *cut) {
			unproven(t, c, "call-1", c.laterTurn(t))
		}, ""},
		"a dropped wake whose turn wasn't shown, an open line since": {func(t *testing.T, c *cut) {
			unproven(t, c, "call-1", noPrompt(t, c))
		}, "began to act on it, and " + turnOpen},
		"a dropped wake whose turn wasn't shown, with no turn id, the turn since cut off": {func(t *testing.T, c *cut) {
			unproven(t, c, "", c.laterCut(t, 10*time.Hour))
		}, "began to act on it, and " + cutOff},

		// A stop that wasn't seen to settle.
		"an owed wake, the stop unconfirmed":                 {func(t *testing.T, c *cut) { unconfirmed(t, c, false) }, unsure},
		"an owed wake, the stop unconfirmed, a turn since":   {func(t *testing.T, c *cut) { unconfirmed(t, c, false, c.laterTurn(t)) }, ""},
		"an owed wake, the stop unconfirmed, an open line":   {func(t *testing.T, c *cut) { unconfirmed(t, c, false, noPrompt(t, c)) }, unsure},
		"a dropped wake, the stop unconfirmed":               {func(t *testing.T, c *cut) { unconfirmed(t, c, true) }, unsure},
		"a dropped wake, the stop unconfirmed, a turn since": {func(t *testing.T, c *cut) { unconfirmed(t, c, true, c.laterTurn(t)) }, ""},
		"a dropped wake, the stop unconfirmed, an open line": {func(t *testing.T, c *cut) { unconfirmed(t, c, true, noPrompt(t, c)) }, unsure},
		"a dropped wake whose turn wasn't shown, the stop unconfirmed": {func(t *testing.T, c *cut) {
			d := c.dropped()
			d.Why, d.UnconfirmedStop = "turn-unproven", true
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
		}, unsure},
		"a dropped wake of a year ago": {func(t *testing.T, c *cut) {
			c.stopped = c.stopped.Add(-365 * 24 * time.Hour)
			dropped(t, c)
		}, gaveUp},
		// Both at once: the instance goes only when each is over.
		"an owed wake over, a dropped one counts": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			d := c.dropped()
			d.StoppedAt, d.TurnID = c.stopped.Add(12*time.Hour), "answer-2"
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), DroppedWake: d})
		}, gaveUp},
		"an owed wake and a later dropped one, both over": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t), secondTurn(t, c))
			d := c.dropped()
			d.StoppedAt, d.TurnID = c.stopped.Add(12*time.Hour), "answer-2"
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), DroppedWake: d})
		}, ""},
		"a dropped wake and a later owed one, its stop unconfirmed, both over": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t), secondTurn(t, c))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped(),
				PendingWake: &observe.PendingWake{StoppedAt: c.stopped.Add(12 * time.Hour), TurnID: "answer-2", UnconfirmedStop: true}})
		}, ""},
		"a dropped wake counts, an owed one's stop unconfirmed": {func(t *testing.T, c *cut) {
			p := c.pending()
			p.StoppedAt, p.UnconfirmedStop = c.stopped.Add(12*time.Hour), true
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: p, DroppedWake: c.dropped()})
		}, gaveUp},
		"a dropped wake over, an owed one's stop unconfirmed": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped(),
				PendingWake: &observe.PendingWake{StoppedAt: c.stopped.Add(12 * time.Hour), TurnID: "answer-2", UnconfirmedStop: true}})
		}, unsure},
		"a dropped wake over, an owed one counts": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped(),
				PendingWake: &observe.PendingWake{StoppedAt: c.stopped.Add(12 * time.Hour), TurnID: "answer-2"}})
		}, owes},

		"an act under way": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, "began to act on it"},
		"an act left open, a turn since": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, ""},
		"an act left open, the turn since cut off": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, cutOff},
		// The prompt came between the act's start and its stop, and no wake followed.
		"an act left open, a prompt answered while it stopped the session": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, time.Second))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, cutOff},
		"an act left open, a turn since whose end can't be read": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
			removalpass.SetReadTurnEnd(t, func(string, ...string) (sources.TurnEnd, error) {
				return sources.TurnEndUnreadable, errors.New("made up")
			})
		}, cutOff},
		// The interrupted turn began before the act, so nothing says one ran since.
		"an act left open, the turn before it interrupted since": {func(t *testing.T, c *cut) {
			marker := strings.Replace(c.prompt(t, "marker-1", c.stopped.Add(time.Second)), "do the task", "[Request interrupted by user for tool use]", 1)
			c.transcript(t, c.w.Stopped.ID, marker)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, "began to act on it, and " + turnOpen},

		// An act left open beside the wake or the mark of an earlier stop.
		"an act left open beside an owed wake, the turn since cut off": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, cutOff},
		"an act left open beside an owed wake, a turn since": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, ""},
		"an act left open beside a dropped wake, the turn since cut off": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, cutOff},
		"an act left open beside a dropped wake, a turn since": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterTurn(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, ""},
		"an act left open beside an owed wake, no transcript to read": {func(t *testing.T, c *cut) {
			unreadable(t, c)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, turnOpen},
		// The old wake reads as over by its line, but the act goes by the time.
		"an act left open beside an owed wake, the cut turn's prompt has no usable time": {func(t *testing.T, c *cut) {
			at := c.stopped.Add(10 * time.Hour).Format(time.RFC3339Nano)
			later := strings.Replace(c.laterCut(t, 10*time.Hour), at, "not a time", 1)
			if !strings.Contains(later, "not a time") {
				t.Fatal("the prompt's time wasn't replaced")
			}
			c.transcript(t, c.w.Stopped.ID, later)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending(), InFlight: c.stopped.Add(9 * time.Hour)})
		}, "began to act on it"},
		// What the watcher keeps of an act whose outcome was lost: dated at the
		// act's start, before the cut turn it names.
		"an owed wake on a cut turn, dated before it": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped.Add(9 * time.Hour), TurnID: "call-2"}})
		}, owes},

		"an act that ended with its wake sent": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{Attempts: 1, LastAttempt: c.stopped, Wakes: []time.Time{c.stopped}})
		}, ""},

		"a session under a new id": {func(t *testing.T, c *cut) {
			c.mark(t, c.movedMarker())
			c.transcript(t, newID)
			c.state(t, newID, observe.UnstickState{DroppedWake: c.dropped()})
		}, gaveUp},
		"a session under a new id, a turn since": {func(t *testing.T, c *cut) {
			c.mark(t, c.movedMarker())
			c.transcript(t, newID, c.laterTurn(t))
			c.state(t, newID, observe.UnstickState{DroppedWake: c.dropped()})
		}, ""},
		"a session with no mapping, by its marker": {func(t *testing.T, c *cut) {
			c.mark(t, c.marker(newID))
			c.transcript(t, newID)
			c.state(t, newID, observe.UnstickState{DroppedWake: c.dropped()})
		}, gaveUp},
		"a session whose job entry is gone": {func(t *testing.T, c *cut) {
			dropped(t, c)
			if err := os.RemoveAll(filepath.Dir(c.w.JobPath(c.w.Stopped))); err != nil {
				t.Fatal(err)
			}
		}, gaveUp},
		"another instance's session": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Running.ID, observe.UnstickState{DroppedWake: c.dropped()})
		}, ""},

		"two markers for one session": {func(t *testing.T, c *cut) {
			c.mark(t, c.marker(c.w.Stopped.ID))
			c.mark(t, c.movedMarker())
		}, "two of the watcher's markers name it"},
		"a marker that doesn't parse": {func(t *testing.T, c *cut) {
			writeFile(t, filepath.Join(hostdir.ObserverWatchedDir(c.w.Home), "broken.json"), "{")
		}, `the marker "broken.json"`},
		"a state file that doesn't parse": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{})
			writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), c.w.Stopped.ID+".json"), "{")
		}, "the watcher's state file can't be read"},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			k.set(t, c)
			keeps := c.keeps(t)
			if k.want == "" {
				if len(keeps) != 0 {
					t.Errorf("the instance is kept: %+v", keeps)
				}
				return
			}
			class := removal.KeepHeld
			if k.want != owes && k.want != gaveUp && k.want != noTurn {
				class = removal.KeepCouldNotCheck
			}
			if len(keeps) != 1 || keeps[0].Class != class || !strings.Contains(keeps[0].Evidence, k.want) {
				t.Errorf("the instance's keeps are %+v, want one of class %v that says %q", keeps, class, k.want)
			}
		})
	}
}

// A marker or a state file the watcher moved while they were read isn't
// damage: they are read once more, and only what is still unsettled then keeps
// the instance.
func TestOwedWakesReadsAMoveAgain(t *testing.T) {
	vanished := func(c *cut) ([]observe.Marker, []error) {
		return nil, []error{fmt.Errorf("skipping the marker: %w", fs.ErrNotExist)}
	}
	old := func(c *cut) ([]observe.Marker, []error) {
		return []observe.Marker{c.marker(c.w.Stopped.ID)}, nil
	}
	for name, k := range map[string]struct {
		first func(c *cut) ([]observe.Marker, []error)
		set   func(t *testing.T, c *cut)
		reads int
		want  string
	}{
		"a marker gone, nothing owed":     {vanished, func(*testing.T, *cut) {}, 2, ""},
		"a state file moved, a wake owed": {old, func(t *testing.T, c *cut) { c.state(t, newID, observe.UnstickState{PendingWake: c.pending()}) }, 2, owes},
		"a marker gone both times": {vanished, func(t *testing.T, c *cut) {
			removalpass.SetReadMarkers(t, func(string) ([]observe.Marker, []error) { return vanished(c) })
		}, 0, "whether niwa owes it a wake can't be told"},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.mark(t, c.movedMarker())
			c.transcript(t, newID)
			reads := 0
			removalpass.SetReadMarkers(t, func(dir string) ([]observe.Marker, []error) {
				if reads++; reads == 1 {
					return k.first(c)
				}
				return observe.ReadMarkers(dir)
			})
			k.set(t, c)
			keeps := c.keeps(t)
			if reads != k.reads {
				t.Errorf("the markers were read %d times, want %d", reads, k.reads)
			}
			if k.want == "" && len(keeps) != 0 || k.want != "" && (len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, k.want)) {
				t.Errorf("the instance's keeps are %+v, want %q", keeps, k.want)
			}
		})
	}
}

// A pass that finds the wake owed from the start, or an act left open whose wake
// started a turn that was cut off, keeps the instance by its session's facts: it
// never begins the removal, and says why.
func TestRun_KeepsAnInstanceOwedAWakeFromTheStart(t *testing.T) {
	for name, k := range map[string]struct {
		set  func(t *testing.T, c *cut)
		want string
	}{
		"owed": {func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
		}, owes},
		"an act left open, the turn since cut off": {func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{InFlight: c.stopped})
		}, cutOff},
	} {
		t.Run(name, func(t *testing.T) {
			w := inOwnFolder(t)
			c := newCut(t, w)
			k.set(t, c)
			prev, flips := removalpass.AtFlipFunc, 0
			t.Cleanup(func() { removalpass.AtFlipFunc = prev })
			removalpass.AtFlipFunc = func(dir string) {
				if dir == w.Stopped.Dir {
					flips++
				}
			}
			jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			res, err := removalpass.Run(context.Background(), w.Root, removalpass.PassActAll, removalpass.PassScope{
				JobsDir: jobs, Now: time.Now(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
			})
			if err != nil {
				t.Fatalf("the pass failed: %v\n%s", err, &out)
			}
			if flips != 0 || res.Reaped != 0 {
				t.Errorf("the pass began %d removals and removed %d instances, want none: %+v", flips, res.Reaped, res.Outcomes)
			}
			if _, err := os.Stat(w.Stopped.Dir); err != nil {
				t.Errorf("the instance is gone: %v", err)
			}
			if !strings.Contains(out.String(), k.want) {
				t.Errorf("the pass doesn't say why it kept the instance:\n%s", &out)
			}
		})
	}
}

// A pass keeps an instance whose session came to be owed a wake after the pass
// had judged it, and says so.
func TestRun_KeepsAnInstanceOwedAWakeSinceItWasJudged(t *testing.T) {
	w := inOwnFolder(t)
	c := newCut(t, w)
	prev, flips := removalpass.AtFlipFunc, 0
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(dir string) {
		if dir == w.Stopped.Dir {
			flips++
			c.state(t, w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
		}
	}
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
	if err != nil {
		t.Fatal(err)
	}
	before := files(t, w.Stopped.Dir)

	var out bytes.Buffer
	res, err := removalpass.Run(context.Background(), w.Root, removalpass.PassActAll, removalpass.PassScope{
		JobsDir: jobs, Now: time.Now(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	if err != nil {
		t.Fatalf("the pass failed: %v\n%s", err, &out)
	}
	if flips != 1 {
		t.Fatalf("the pass began %d removals of the instance, want 1\n%s", flips, &out)
	}
	if res.Reaped != 0 {
		t.Errorf("the pass removed %d instances: %+v", res.Reaped, res.Outcomes)
	}
	after := files(t, w.Stopped.Dir)
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("the pass removed %s from the instance", path)
		}
	}
	if !strings.Contains(out.String(), owes) {
		t.Errorf("the pass doesn't say why it kept the instance:\n%s", &out)
	}
}
