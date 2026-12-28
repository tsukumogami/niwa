package observe

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestASessionThatEndsUnderAnActKeepsItsMarker has a session read finished, or
// gone, between an act's stop and its end. The act stopped it and sent no wake,
// so what it writes has to stay findable: a state that says the session was cut
// off never stands without the session's marker.
//
// It uses only what main's tests have, so it runs on main and on a branch.
func TestASessionThatEndsUnderAnActKeepsItsMarker(t *testing.T) {
	quiet := func(l Liveness) func(context.Context, []TreeQuery) map[string]TreeReading {
		return func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet, Liveness: l}}
		}
	}
	for class, end := range map[Class]func(*actHarness){
		// The main turn had ended by itself, as when the prompt was a
		// background subagent's.
		ClassFinished: func(h *actHarness) {
			h.write(h.transcript(sessA), `{"type":"user","uuid":"u-0","message":{"content":"go"}}`+"\n"+
				`{"type":"assistant","uuid":"turn-1","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`+"\n")
			h.r.set(runner.Listing{Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, State: "done"}}}, nil)
			h.w.cfg.Trees = quiet("")
		},
		// The runner stopped listing the session after the stop, which is
		// what retask's job-entry-gone says.
		ClassGone: func(h *actHarness) {
			h.r.set(runner.Listing{}, nil)
			h.w.cfg.Trees = quiet(LivenessGone)
		},
	} {
		t.Run(string(class), func(t *testing.T) {
			release := make(chan struct{})
			h := newActHarness(t, func(UnstickRequest) UnstickResult {
				<-release
				return UnstickResult{State: "job-entry-gone", Stopped: true, StoppedAt: armAt, TurnID: "turn-1"}
			}, nil)
			watched := hostdir.ObserverWatchedDir(h.home)
			m := testMarker(sessA)
			m.Instance = filepath.Join(t.TempDir(), "inst-1")
			if err := os.Mkdir(m.Instance, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := WriteMarker(watched, m); err != nil {
				t.Fatal(err)
			}
			marked := func() bool { return exists(filepath.Join(watched, sessA+markerSuffix)) }

			pass(t, h.w)
			if !h.w.actor.holds(sessA) {
				t.Fatal("no act started")
			}
			end(h)
			pass(t, h.w)
			if got := h.w.last[sessA].Class; got != class && marked() {
				t.Fatalf("the session reads %s, want %s", got, class)
			}
			if !marked() {
				t.Error("the marker went while the act was still running")
			}
			close(release)
			h.waitAct(t)
			pass(t, h.w)
			data, err := os.ReadFile(filepath.Join(UnstickDir(h.home), sessA+".json"))
			if err != nil {
				t.Fatalf("nothing says the session was stopped: %v", err)
			}
			if !strings.Contains(string(data), `"turn-1"`) {
				t.Fatalf("the state doesn't name the turn that was cut off: %s", data)
			}
			if !marked() {
				t.Fatalf("the session was cut off and has no marker: %s", data)
			}
		})
	}
}
