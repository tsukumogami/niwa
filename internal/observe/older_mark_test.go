package observe

import (
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// TestAnOlderMarkOutlivesAStopThatNeverTookEffect has a marked session resumed
// without a prompt and then stand on a new dialog, which a scheduled turn
// reached. The act on that dialog ends with a stop nobody saw take effect, and
// the next pass finds the session running. That stop cut nothing, and no turn
// has shown that the work the older one cut went on, so the older mark stays.
func TestAnOlderMarkOutlivesAStopThatNeverTookEffect(t *testing.T) {
	for _, state := range []string{OutcomeStopFailed, "settle-timeout"} {
		t.Run(state, func(t *testing.T) {
			h, _ := newMarkHarness(t, func(UnstickRequest) UnstickResult {
				return UnstickResult{State: state, Stopped: true}
			})
			clock := &passClock{t: armAt.Add(time.Minute)}
			h.w.cfg.Now = clock.now
			older := DroppedWake{StoppedAt: armAt.Add(-time.Hour), TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}
			stays := func() {
				t.Helper()
				h.wantMark(t, older.Why, older.StoppedAt, older.TurnID, false)
			}

			h.seed(t, UnstickState{DroppedWake: &older})
			h.stop()
			pass(t, h.w)
			stays()

			// Somebody resumes it without a prompt.
			clock.add(passEvery)
			h.run()
			pass(t, h.w)
			stays()

			// The first pass after the transcript grew takes the new call for a
			// running one, and the second sees the dialog.
			h.r.set(runner.Listing{Rows: []runner.Row{h.stand(sessA)}}, nil)
			h.add(t, strings.TrimSpace(resultLine("toolu_1")), cutPrompt(3*time.Minute, "u-2", "scheduled"),
				strings.TrimSpace(callTurn("turn-2", false, armAt.Add(4*time.Minute), "toolu_2 Bash")))
			for range 2 {
				clock.add(passEvery)
				pass(t, h.w)
			}
			stays()
			h.wantRequests(t, "on the first pass that sees the dialog", 0)

			clock.add(10 * time.Minute)
			pass(t, h.w)
			h.waitAct(t)
			h.wantRequests(t, "ten minutes on the dialog later", 1)

			clock.add(passEvery)
			h.run()
			pass(t, h.w)
			stays()
		})
	}
}
