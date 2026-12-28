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

// TestADriftedActLeavesItsMarkInTheState runs the watcher as observe run
// configures it, on an armed throwaway home, over a session that is owed its
// wake: the wake drifts, and the state ends with a mark about the stop retask
// made after it.
func TestADriftedActLeavesItsMarkInTheState(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	withAuthority(t, rf, authority.Autonomous)
	id := lastTurn(t, rf)
	driftedWake(t, rf)
	if err := hostdir.EnsureObserverTree(rf.home); err != nil {
		t.Fatal(err)
	}
	m := unstickMarker(rf)
	m.DispatchID, m.DispatchedAt = resumeTestDispatchID, time.Now().Add(-time.Hour)
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(rf.home), m); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	armThrowawayHome(t, rf.home, start)
	if err := observe.WriteUnstickState(rf.home, resumeTestSessionID, observe.UnstickState{Updated: start,
		PendingWake: &observe.PendingWake{StoppedAt: start.Add(-time.Minute), TurnID: id, Class: observe.ClassPermissionPrompt}}); err != nil {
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
	w := observe.NewWatcher(cfg, "v")
	var st observe.UnstickState
	for deadline := time.Now().Add(30 * time.Second); st.DroppedWake == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			lines, _ := observe.ReadLog(rf.home, observe.LogFilter{})
			t.Fatalf("no mark after 30 s: %+v, calls %v, record %+v", st, rf.stubCalls(t), lines)
		}
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		var err error
		if st, err = observe.ReadUnstickState(rf.home, resumeTestSessionID); err != nil {
			t.Fatal(err)
		}
	}
	d := st.DroppedWake
	if d.Why != observe.DropWokeWithDrift || d.StoppedAt.Before(start) || d.TurnID == "" || d.UnconfirmedStop || st.PendingWake != nil {
		t.Fatalf("mark = %+v, owed = %+v, want one about the stop after the wake", *d, st.PendingWake)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
	}
}
