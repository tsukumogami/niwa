package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// finishingRequest asks for the wake of a session stopped on turnID a minute
// ago.
func finishingRequest(turnID string) observe.UnstickRequest {
	return observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now().Add(-time.Minute), TurnID: turnID}
}

// driftedWake has Claude Code save another permission mode at the next wake.
func driftedWake(t *testing.T, rf *retaskFixture) {
	t.Helper()
	drifted := recordRespawn(rf.rec)
	drifted[slices.Index(drifted, "--permission-mode")+1] = "plan"
	data, err := json.Marshal(drifted)
	if err != nil {
		t.Fatal(err)
	}
	setKnob(t, rf, "WAKE_RESPAWN", string(data))
}

// TestAStaleWakeSaysWhatItFound: every wake-stale refusal carries the word the
// watcher's mark gives for it.
func TestAStaleWakeSaysWhatItFound(t *testing.T) {
	for name, c := range map[string]struct {
		mod  func(*retaskFixture, *retaskSetup)
		turn string
		set  func(*testing.T, *retaskFixture)
		want string
	}{
		"another last line": {stoppedWorker, "an-older-turn", nil, observe.DropTurnUnproven},
		"running":           {nil, "turn-9", nil, observe.DropNotStopped},
		"no turn known":     {stoppedWorker, "", nil, observe.DropTurnUnknown},
		// A link, which the read of the last turn doesn't follow.
		"a transcript that can't be read": {stoppedWorker, "turn-9", func(t *testing.T, rf *retaskFixture) {
			path := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
			elsewhere := filepath.Join(t.TempDir(), "transcript.jsonl")
			if err := os.Rename(path, elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, path); err != nil {
				t.Fatal(err)
			}
		}, observe.DropTranscriptUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.mod)
			withAuthority(t, rf, authority.Autonomous)
			withFacts(t, autoFacts)
			lastTurn(t, rf)
			if c.set != nil {
				c.set(t, rf)
			}
			res := observerUnstick(context.Background(), unstickMarker(rf), finishingRequest(c.turn))
			if res.Reason != string(observe.WhyWakeStale) || res.Stale != c.want {
				t.Fatalf("result = %+v, want wake-stale over %s", res, c.want)
			}
			if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
				t.Errorf("%d stops and %d wakes, want neither", stops, wakes)
			}
		})
	}
	t.Run("no instance", func(t *testing.T) {
		m := observe.Marker{SessionID: resumeTestSessionID, WorkspaceRoot: t.TempDir(), Instance: filepath.Join(t.TempDir(), "gone")}
		if res := observerUnstick(context.Background(), m, finishingRequest("turn-9")); res.Stale != observe.DropEntryGone {
			t.Fatalf("result = %+v, want %s", res, observe.DropEntryGone)
		}
	})
}

// TestADriftedWakeHandsOnItsSecondStop: the watcher is told of the stop retask
// makes after a wake on changed options, with its own time and turn, also when
// its command failed, and of none where retask didn't try to stop the session.
func TestADriftedWakeHandsOnItsSecondStop(t *testing.T) {
	for name, c := range map[string]struct {
		set           func(*testing.T, *retaskFixture)
		made, settled bool
	}{
		"stopped": {func(*testing.T, *retaskFixture) {}, true, true},
		"not settled": {func(t *testing.T, rf *retaskFixture) {
			setKnob(t, rf, "SETTLE_LISTINGS", "100000")
			shortenRetaskBounds(t, 60*time.Millisecond, 5*time.Second)
		}, true, false},
		"stop failed": {func(t *testing.T, rf *retaskFixture) { setKnob(t, rf, "STOP_FAIL", "1") }, true, false},
		"note not written": {func(t *testing.T, _ *retaskFixture) {
			saved := writeStopNoteFunc
			t.Cleanup(func() { writeStopNoteFunc = saved })
			writeStopNoteFunc = func(string, workspace.StopNote) error { return errors.New("disk full") }
		}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedWorker)
			withAuthority(t, rf, authority.Autonomous)
			withFacts(t, autoFacts)
			id := lastTurn(t, rf)
			driftedWake(t, rf)
			c.set(t, rf)
			before := time.Now()
			res := observerUnstick(context.Background(), unstickMarker(rf), finishingRequest(id))
			if res.State != retaskWokeWithDrift || !res.Drifted || !res.Sent {
				t.Fatalf("result = %+v, want a wake sent that drifted", res)
			}
			s := res.SecondStop
			if (s != nil) != c.made {
				t.Fatalf("second stop = %+v, want one: %v", s, c.made)
			}
			if s != nil && (s.Settled != c.settled || s.At.Before(before) || s.TurnID == "") {
				t.Errorf("second stop = %+v, want settled %v, its own time and a turn", *s, c.settled)
			}
		})
	}
}

// owedWakeWatcher is the watcher as observe run configures it, on rf's home
// made an armed throwaway one, over rf's stopped session, which is owed the
// wake for a stop on turnID a minute before start.
func owedWakeWatcher(t *testing.T, rf *retaskFixture, turnID string) (w *observe.Watcher, start time.Time) {
	t.Helper()
	if err := hostdir.EnsureObserverTree(rf.home); err != nil {
		t.Fatal(err)
	}
	m := unstickMarker(rf)
	m.DispatchID, m.DispatchedAt = resumeTestDispatchID, time.Now().Add(-time.Hour)
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(rf.home), m); err != nil {
		t.Fatal(err)
	}
	start = time.Now().UTC()
	armThrowawayHome(t, rf.home, start)
	if err := observe.WriteUnstickState(rf.home, resumeTestSessionID, observe.UnstickState{Updated: start,
		PendingWake: &observe.PendingWake{StoppedAt: start.Add(-time.Minute), TurnID: turnID, Class: observe.ClassPermissionPrompt}}); err != nil {
		t.Fatal(err)
	}
	cfg := observerConfig(rf.home, "", io.Discard)
	cfg.Reader = &fillInReader{listing: runner.Listing{Rows: []runner.Row{{ID: retaskTestShort, SessionID: resumeTestSessionID, State: "stopped"}}}}
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
		return map[string]observe.TreeReading{resumeTestSessionID: {Tree: observe.TreeQuiet}}
	}
	cfg.DaemonLog = filepath.Join(rf.home, "daemon.log")
	killed := "[2026-12-12T03:30:00.000Z] [bg] bg settled " + retaskTestShort + " (killed)\n"
	if err := os.WriteFile(cfg.DaemonLog, []byte(killed), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Facts = func(observe.Marker, time.Time) observe.SessionFacts { return autoFacts() }
	withFacts(t, autoFacts)
	return observe.NewWatcher(cfg, "v"), start
}

// passUntil makes passes until rf's session's state satisfies done, and
// returns that state.
func passUntil(t *testing.T, rf *retaskFixture, w *observe.Watcher, what string, done func(observe.UnstickState) bool) observe.UnstickState {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		st, err := observe.ReadUnstickState(rf.home, resumeTestSessionID)
		if err != nil {
			t.Fatal(err)
		}
		if done(st) {
			return st
		}
		if time.Now().After(deadline) {
			lines, _ := observe.ReadLog(rf.home, observe.LogFilter{})
			t.Fatalf("no %s after 30 s: %+v, calls %v, record %+v", what, st, rf.stubCalls(t), lines)
		}
	}
}

// TestADriftedActLeavesItsMarkInTheState has a session's owed wake drift: the
// state ends with a mark about the stop retask made after it.
func TestADriftedActLeavesItsMarkInTheState(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	withAuthority(t, rf, authority.Autonomous)
	id := lastTurn(t, rf)
	driftedWake(t, rf)
	w, start := owedWakeWatcher(t, rf, id)
	st := passUntil(t, rf, w, "mark", func(st observe.UnstickState) bool { return st.DroppedWake != nil })
	d := st.DroppedWake
	if d.Why != observe.DropWokeWithDrift || d.StoppedAt.Before(start) || d.TurnID == "" || d.UnconfirmedStop || st.PendingWake != nil {
		t.Fatalf("mark = %+v, owed = %+v, want one about the stop after the wake", *d, st.PendingWake)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
	}
}

// TestAHeldSessionStaysOwedItsWake has a program hold a session that is owed
// its wake. The act is refused with nothing stopped or sent, the wake stays
// owed with no mark, and passes within the wait don't try again. With the hold
// over and the wait past, the session gets its wake.
func TestAHeldSessionStaysOwedItsWake(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	withAuthority(t, rf, authority.Autonomous)
	id := lastTurn(t, rf)
	w, start := owedWakeWatcher(t, rf, id)
	holdSession(t, rf.root, rf.instancePath(), resumeTestSessionID)
	owed := func(st observe.UnstickState) bool {
		pw := st.PendingWake
		return st.DroppedWake == nil && pw != nil && pw.TurnID == id && pw.StoppedAt.Equal(start.Add(-time.Minute))
	}
	st := passUntil(t, rf, w, "refusal", func(st observe.UnstickState) bool {
		return !owed(st) || !st.PendingWake.RefusedAt.IsZero()
	})
	if !owed(st) {
		t.Fatalf("after the refusal: owed %+v, mark %+v; want the wake owed as before and no mark", st.PendingWake, st.DroppedWake)
	}
	refused := st.PendingWake.RefusedAt
	for range 3 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	st, err := observe.ReadUnstickState(rf.home, resumeTestSessionID)
	if err != nil || !owed(st) || !st.PendingWake.RefusedAt.Equal(refused) || !st.InFlight.IsZero() {
		t.Fatalf("within the wait: %+v, %v; want the refusal of %v alone", st, err, refused)
	}
	rf.assertNoAction(t)
	entries, err := observe.ReadLog(rf.home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, e := range entries {
		for _, d := range e.Decisions {
			words = append(words, string(d.Decision)+"/"+string(d.Reason))
		}
	}
	if want := []string{string(observe.DecisionCantTell) + "/" + clidoc.ReasonHeldByProgram}; !slices.Equal(words, want) {
		t.Errorf("decision lines = %v, want %v", words, want)
	}

	dropHold(t, rf.root, resumeTestSessionID)
	st.PendingWake.RefusedAt = refused.Add(-observe.RefusedWait)
	if err := observe.WriteUnstickState(rf.home, resumeTestSessionID, st); err != nil {
		t.Fatal(err)
	}
	st = passUntil(t, rf, w, "wake", func(st observe.UnstickState) bool { return st.PendingWake == nil })
	if st.DroppedWake != nil {
		t.Errorf("the wake left a mark: %+v", *st.DroppedWake)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one wake alone", stops, wakes)
	}
}
