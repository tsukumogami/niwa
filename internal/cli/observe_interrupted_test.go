package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session a person cut off with Escape stays as they left it, whatever turn
// in doubt came before. The watcher here is the one observe run configures, on
// an armed throwaway home, with niwa's own reads and its own acting function;
// only the listing, the process tree and the daemon log are stand-ins, and the
// stub records every stop and wake.

// cutSession is one session of these tests. Its times count back from now.
type cutSession struct {
	rf  *retaskFixture
	now time.Time
	// alive has the listing show a live idle process instead of a stopped job.
	alive bool
	// rowID is the id the listing has the session under.
	rowID string
	// marker is the watcher's marker for it.
	marker observe.Marker
	// sure leaves the turn in doubt out.
	sure bool

	watcher *observe.Watcher
	// clock is the watcher's, in nanoseconds; an act reads it too.
	clock  atomic.Int64
	reader *fillInReader
}

// The turn in doubt is five hours old. The person was active again 45 minutes
// later, and what the watcher stopped was a turn from after that.
const (
	cutDoubtAgo = 5 * time.Hour
	cutLaterAgo = 4*time.Hour + 15*time.Minute
	cutStopAgo  = 3*time.Hour + 50*time.Minute
	cutPersonAt = 2 * time.Hour
	stoppedTurn = "turn-stopped-on"
)

func newCutSession(t *testing.T, alive bool, mods ...func(*retaskFixture, *retaskSetup)) *cutSession {
	t.Helper()
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		stoppedWorker(rf, s)
		if alive {
			s.Session.Alive, s.Session.Status, s.Session.State = true, "idle", "working"
		}
		withRecordedMode(t, config.DispatchModeAuto)(rf, s)
		for _, mod := range mods {
			mod(rf, s)
		}
	})
	recordsUnder(t, rf.home)
	withAuthority(t, rf, authority.Autonomous)
	c := &cutSession{rf: rf, now: time.Now().UTC(), alive: alive, rowID: resumeTestSessionID, marker: unstickMarker(rf)}
	doubtfulLedger(t, rf.root, resumeTestSessionID, c.now.Add(-cutDoubtAgo))
	return c
}

func (c *cutSession) at(ago time.Duration) time.Time { return c.now.Add(-ago) }

// doubt is the transcript up to the turn in doubt.
func (c *cutSession) doubt() string {
	first := labelledTurn(c.at(cutDoubtAgo+time.Hour), "human")
	if c.sure {
		return first
	}
	return first + doubtfulTurns(c.at(cutDoubtAgo))
}

// before is the transcript the watcher's stop left.
func (c *cutSession) before() string {
	return c.doubt() + labelledTurn(c.at(cutLaterAgo), "human") + callAt(stoppedTurn, c.at(cutStopAgo+time.Minute), "Bash") + "\n"
}

// The two ways an Escape ends a turn, in the lines Claude Code writes for each.
var escapes = map[string]func(at time.Time) string{
	"mid-answer": func(at time.Time) string {
		return answerPart(at) + userLine(at.Add(2*time.Second), `[{"type":"text","text":"[Request interrupted by user]"}]`)
	},
	"during a tool call": func(at time.Time) string {
		return callAt("cut-call", at, "Bash") + "\n" +
			userLine(at.Add(2*time.Second), `[{"type":"tool_result","tool_use_id":"toolu_open","is_error":true,"content":"[Request interrupted by user for tool use]"}]`)
	},
}

func answerPart(at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":"cut-answer","timestamp":%q,"message":{"role":"assistant","model":%q,"stop_reason":null,"content":[{"type":"text","text":"so far"}]}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), guardModel)
}

func userLine(at time.Time, content string) string {
	return fmt.Sprintf(`{"type":"user","uuid":"cut-marker","timestamp":%q,"message":{"role":"user","content":%s}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), content)
}

// typedAndCut is a turn a person typed at at and cut off.
func typedAndCut(at time.Time, escape func(time.Time) string) string {
	return labelledTurn(at, "human") + escape(at.Add(20*time.Second))
}

// owes has the watcher owe the session the wake for its stop.
func (c *cutSession) owes() observe.UnstickState {
	return observe.UnstickState{Updated: c.at(cutStopAgo), PendingWake: &observe.PendingWake{
		StoppedAt: c.at(cutStopAgo), TurnID: stoppedTurn, Class: observe.ClassPermissionPrompt}}
}

func (c *cutSession) write(t *testing.T, id, body string) {
	t.Helper()
	c.rf.writeTranscriptOf(t, id, strings.TrimSuffix(body, "\n"))
}

// start sets the watcher up over the session, with st as what it keeps for it.
func (c *cutSession) start(t *testing.T, st observe.UnstickState) {
	t.Helper()
	home := c.rf.home
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	m := c.marker
	m.DispatchID, m.DispatchedAt = resumeTestDispatchID, c.at(10*time.Hour)
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	armThrowawayHome(t, home, c.now)
	if err := observe.WriteUnstickState(home, m.SessionID, st); err != nil {
		t.Fatal(err)
	}
	c.reader = &fillInReader{}
	c.list(c.alive)
	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = c.reader
	cfg.FillIn = nil
	c.setClock(c.now)
	cfg.Now = c.time
	cfg.Trees = func(_ context.Context, queries []observe.TreeQuery) map[string]observe.TreeReading {
		out := map[string]observe.TreeReading{}
		for _, q := range queries {
			out[q.Session] = observe.TreeReading{Tree: observe.TreeQuiet, Process: observe.ProcessGone}
		}
		return out
	}
	cfg.DaemonLog = filepath.Join(home, "daemon.log")
	daemon := "[" + c.at(time.Hour).Format("2006-01-02T15:04:05.000Z") + "] [bg] bg settled " + retaskTestShort + " (crashed): exit 1\n"
	if err := os.WriteFile(cfg.DaemonLog, []byte(daemon), 0o600); err != nil {
		t.Fatal(err)
	}
	c.watcher = observe.NewWatcher(cfg, "v")
}

func (c *cutSession) time() time.Time       { return time.Unix(0, c.clock.Load()).UTC() }
func (c *cutSession) setClock(at time.Time) { c.clock.Store(at.UnixNano()) }

// list has the listing show the session as an idle process or a stopped job.
func (c *cutSession) list(alive bool) {
	row := runner.Row{ID: retaskTestShort, SessionID: c.rowID, State: "stopped"}
	if alive {
		row.PID, row.Status, row.State = os.Getpid(), "idle", "working"
	}
	c.show(row)
}

func (c *cutSession) show(row runner.Row) {
	c.reader.mu.Lock()
	defer c.reader.mu.Unlock()
	c.reader.listing = runner.Listing{Rows: []runner.Row{row}}
}

// passes makes n passes, a minute apart, and more while an act is under way.
func (c *cutSession) passes(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for i := 1; ; i++ {
		if err := c.watcher.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		c.clock.Add(int64(time.Minute))
		if i >= n && !c.acting(t) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("an act is still under way after 30 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// watch makes six passes over the session and returns what they recorded.
func (c *cutSession) watch(t *testing.T, st observe.UnstickState) []string {
	t.Helper()
	c.start(t, st)
	c.passes(t, 6)
	return c.words(t)
}

// words is each decision and each class the record gives, once.
func (c *cutSession) words(t *testing.T) []string {
	t.Helper()
	var words []string
	add := func(word string) {
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	entries, err := observe.ReadLog(c.rf.home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		for _, d := range e.Decisions {
			add(string(d.Decision) + "/" + string(d.Reason))
		}
		for _, r := range e.Readings {
			if r.Reason != "seeded" {
				add("class " + string(r.Class))
			}
		}
	}
	return words
}

// kept is what the watcher keeps for the session.
func (c *cutSession) kept(t *testing.T) observe.UnstickState {
	t.Helper()
	st, err := observe.ReadUnstickState(c.rf.home, c.marker.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// acting is whether an act on the session is under way, under either id.
func (c *cutSession) acting(t *testing.T) bool {
	t.Helper()
	for _, id := range []string{resumeTestSessionID, retaskResumedSID} {
		st, err := observe.ReadUnstickState(c.rf.home, id)
		if err != nil {
			t.Fatal(err)
		}
		if !st.InFlight.IsZero() {
			return true
		}
	}
	return false
}

// leftStanding checks that nothing stopped or woke the session, and that the
// record holds want and nothing else.
func (c *cutSession) leftStanding(t *testing.T, words []string, want ...string) {
	t.Helper()
	c.rf.assertNoAction(t)
	slices.Sort(words)
	slices.Sort(want)
	if !slices.Equal(words, want) {
		t.Errorf("the record says %q, want %q", words, want)
	}
}

// What the record says of these sessions.
const (
	idleClass    = "class " + string(observe.ClassTurnEndedIdle)
	diedClass    = "class " + string(observe.ClassProcessDied)
	unclearClass = "class " + string(observe.ClassCantTell)

	staleWake        = "cant-tell/" + string(observe.WhyWakeStale)
	inDoubt          = "cant-tell/" + string(observe.WhyTurnInDoubt)
	unreadablePerson = "cant-tell/" + string(observe.WhyActivityUnreadable)
	lostOutcome      = "cant-tell/" + string(observe.WhyOutcomeLost)
	stopUnclear      = "cant-tell/" + string(observe.WhyStopNotRuledOut)
)

// owedWords are the record of a session that is owed a wake after a turn in
// doubt: the wake ends where the session runs, and isn't sent where it is
// stopped.
func owedWords(alive bool) []string {
	if alive {
		return []string{staleWake, idleClass}
	}
	return []string{inDoubt, diedClass}
}

func rows(alive bool) string {
	if alive {
		return "process alive"
	}
	return "listed as stopped"
}

// eachCut runs test for both escapes and for a session with a process and
// without one.
func eachCut(t *testing.T, test func(t *testing.T, escape func(time.Time) string, alive bool)) {
	for name, escape := range escapes {
		for _, alive := range []bool{true, false} {
			t.Run(name+", "+rows(alive), func(t *testing.T) { test(t, escape, alive) })
		}
	}
}

// Cases 1 and 2: the person took the session up again by hand, typed and
// pressed Escape, while a wake was owed.
func TestACutTurnWithAWakeOwed(t *testing.T) {
	eachCut(t, func(t *testing.T, escape func(time.Time) string, alive bool) {
		c := newCutSession(t, alive)
		if err := workspace.AppendOutsideResume(t.Context(), c.rf.root, resumeTestSessionID, "test", c.at(cutPersonAt+5*time.Minute), nil); err != nil {
			t.Fatal(err)
		}
		c.write(t, resumeTestSessionID, c.before()+typedAndCut(c.at(cutPersonAt), escape))
		c.leftStanding(t, c.watch(t, c.owes()), owedWords(alive)...)
	})
}

// newIDOpenings are how the transcript under a new id begins: after a /clear with
// its own line, after a resume with what the old one holds.
var newIDOpenings = map[string]func(*cutSession) string{
	"clear": func(c *cutSession) string {
		return userLine(c.at(cutPersonAt+time.Minute), `"<command-name>/clear</command-name>\n<command-message>clear</command-message>"`)
	},
	"resume": (*cutSession).before,
}

// underNewID is the transcript under the new id: its opening, and the turn a
// person typed there and cut off.
func (c *cutSession) underNewID(way string, escape func(time.Time) string) string {
	return newIDOpenings[way](c) + typedAndCut(c.at(cutPersonAt), escape)
}

// Case 3: the same, but the session went on under a new id, so the transcript
// the owed wake's turn is in never changed.
func TestACutTurnUnderANewIDWithAWakeOwed(t *testing.T) {
	for way := range newIDOpenings {
		for seen, see := range map[string]func(*testing.T, *cutSession){
			"tied": func(*testing.T, *cutSession) {},
			"named but not tied": func(t *testing.T, c *cutSession) {
				c.rf.secondJobEntry(t, func(doc map[string]any) { doc["sessionId"] = "44444444-4444-4444-8444-444444444444" })
			},
			"only the listing has it": func(t *testing.T, c *cutSession) {
				c.rf.editJobState(t, func(doc map[string]any) { delete(doc, "resumeSessionId") })
			},
		} {
			t.Run(way+", "+seen, func(t *testing.T) {
				eachCut(t, func(t *testing.T, escape func(time.Time) string, alive bool) {
					c := newCutSession(t, alive, func(_ *retaskFixture, s *retaskSetup) {
						s.Session.SessionID, s.Session.StartedAs = retaskResumedSID, resumeTestSessionID
					})
					c.rowID = retaskResumedSID
					c.write(t, resumeTestSessionID, c.before())
					c.write(t, retaskResumedSID, c.underNewID(way, escape))
					see(t, c)
					want := owedWords(alive)
					if seen != "tied" {
						want = []string{unclearClass}
					}
					c.leftStanding(t, c.watch(t, c.owes()), want...)
				})
			})
		}
	}
}

// Case 4: niwa's wake went out and was never confirmed, and the person typed
// within two minutes of it and pressed Escape. What the act left behind is a
// mark, or, when the watcher ended during it, the act itself.
func TestACutTurnAfterAnUnconfirmedWake(t *testing.T) {
	for left, state := range map[string]func(*cutSession) observe.UnstickState{
		"a mark": func(c *cutSession) observe.UnstickState {
			return observe.UnstickState{Updated: c.at(cutDoubtAgo), Wakes: []time.Time{c.at(cutDoubtAgo)}, DroppedWake: &observe.DroppedWake{
				StoppedAt: c.at(cutDoubtAgo + time.Minute), TurnID: stoppedTurn, DroppedAt: c.at(cutDoubtAgo), Why: observe.DropWakeUnconfirmed}}
		},
		"a lost act": func(c *cutSession) observe.UnstickState {
			return observe.UnstickState{Updated: c.at(cutDoubtAgo), InFlight: c.at(cutDoubtAgo + time.Minute)}
		},
		"a lost act and an owed wake": func(c *cutSession) observe.UnstickState {
			st := c.owes()
			st.PendingWake.StoppedAt = c.at(cutDoubtAgo + 2*time.Minute)
			st.InFlight = c.at(cutDoubtAgo + time.Minute)
			return st
		},
	} {
		t.Run(left, func(t *testing.T) {
			eachCut(t, func(t *testing.T, escape func(time.Time) string, alive bool) {
				c := newCutSession(t, alive)
				c.write(t, resumeTestSessionID, labelledTurn(c.at(cutDoubtAgo+time.Hour), "human")+
					callAt(stoppedTurn, c.at(cutDoubtAgo+3*time.Minute), "Bash")+"\n"+
					doubtfulTurns(c.at(cutDoubtAgo))+escape(c.at(cutDoubtAgo-2*time.Minute)))
				want := []string{diedClass, unreadablePerson}
				if alive {
					want = []string{idleClass}
				}
				if left != "a mark" {
					want = append(want, lostOutcome)
				}
				if left == "a lost act and an owed wake" && alive {
					want = append(want, staleWake)
				}
				c.leftStanding(t, c.watch(t, state(c)), want...)
			})
		})
	}
}

// Case 5: no wake is owed and no dialog stands. The person came back long after
// the turn in doubt, typed and pressed Escape.
func TestACutTurnWithNothingOwed(t *testing.T) {
	eachCut(t, func(t *testing.T, escape func(time.Time) string, alive bool) {
		c := newCutSession(t, alive)
		c.write(t, resumeTestSessionID, c.doubt()+typedAndCut(c.at(cutPersonAt), escape))
		want := []string{diedClass, stopUnclear}
		if alive {
			want = []string{idleClass}
		}
		c.leftStanding(t, c.watch(t, observe.UnstickState{Updated: c.at(cutDoubtAgo)}), want...)
	})
}

// Case 6: the turn cut off is the one in doubt, and nobody touched the session
// again.
func TestACutTurnInDoubt(t *testing.T) {
	eachCut(t, func(t *testing.T, escape func(time.Time) string, alive bool) {
		c := newCutSession(t, alive)
		c.write(t, resumeTestSessionID, c.doubt()+escape(c.at(cutDoubtAgo-2*time.Minute)))
		want := []string{diedClass, unreadablePerson}
		if alive {
			want = []string{idleClass}
		}
		c.leftStanding(t, c.watch(t, observe.UnstickState{Updated: c.at(cutDoubtAgo)}), want...)
	})
}
