package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A pass stops a session to clear its question dialog. The transcript ends
// with a line niwa can't read, old enough to hold nothing until the stop
// writes a dated line after it, so the pass that stopped the session holds
// the wake. The session stays stopped with the wait still due, and the first
// pass after the quiet period sends the wake with nobody doing anything.
func TestWakeSentAfterTheStopRestartsTheQuietPeriod(t *testing.T) {
	f := newWakePassFixture(t)
	f.turnOn(t)
	withWakeArmed(t, true)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return f.home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	// No plugin directory, so no PermissionRequest hook owns the dialog.
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID: showDispatchA, SessionID: answerTestSession, Agent: "claude", InstanceName: filepath.Base(f.inst),
	}); err != nil {
		t.Fatal(err)
	}
	wakePersonTurn = wakePersonTurnOf
	doc := strings.Replace(waitsTestDoc(answerTestSession), `"kind":"time","at":"2026-12-18T10:05:00Z"`, `"kind":"need","needs":["`+dialogTestNeed+`"]`, 1)
	f.script(t, "waits.sh", "cat >/dev/null\necho '"+doc+"'\n")

	transcript := sessionattach.TranscriptPath(f.home, f.inst, answerTestSession)
	stamp := func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }
	call := askCall("toolu_q", "Which way? "+observe.NeedTag(dialogTestNeed))
	input, err := json.Marshal(call.Input)
	if err != nil {
		t.Fatal(err)
	}
	dialog := func(asked time.Time) string {
		return transcriptTurn(stamp(asked.Add(-time.Hour)), "human", "go") +
			`{"type":"assistant","timestamp":"` + stamp(asked) + `","message":{"model":"` + guardModel + `","stop_reason":"tool_use","content":[{"type":"tool_use","id":"` + call.ID + `","name":"` + call.Name + `","input":` + string(input) + `}]}}` + "\n" +
			`{"type":"user","turnOr` + "\n"
	}
	closed := func(at time.Time) string {
		return `{"type":"user","timestamp":"` + stamp(at) + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + call.ID + `","is_error":true,"content":"interrupted"}]}}` + "\n"
	}
	write := func(body string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(transcript, at, at); err != nil {
			t.Fatal(err)
		}
	}

	// The first pass meets the live session at its dialog. The core stops it
	// between the two hooks, as retaskCore does, and the stop closes the call.
	asked := time.Now().Add(-2 * wakeQuietPeriod)
	write(dialog(asked), asked)
	stops, core := 0, wakeRetaskCore
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		if err := c.PreStop(ctx, workerSnapshot{View: v, State: liveWaiting}); err != nil {
			t.Errorf("the pass didn't stop the session: %v", err)
			return retaskResult{Outcome: retaskRefused}, err
		}
		stops++
		now := time.Now()
		write(dialog(asked)+closed(now), now)
		stopped := workerSnapshot{View: v, State: stoppedWithEntry}
		err := c.PreDeliver(ctx, stopped)
		var hr *retaskHookRefusal
		if !errors.As(err, &hr) {
			t.Errorf("the wake after the stop = %v, want it held", err)
			return retaskResult{Outcome: retaskRefused}, err
		}
		res := retaskResult{Outcome: retaskRefused, State: hr.Reason, Stopped: true}
		_ = c.PostCommit(ctx, stopped, res)
		return res, err
	}
	f.run(t)
	held := f.record(t)
	if stops != 1 || held.State != wake.StateHeld || held.Reason != wakeReasonQuietPeriod || held.QuietUntil == nil {
		t.Fatalf("%d stops, record = %+v; want one stop and a quiet-period hold with its end", stops, held)
	}

	// From here on the session is stopped, and every pass is the usual one.
	wakeRetaskCore = core
	f.run(t)
	if rec := f.record(t); f.sent != 0 || rec.Reason != wakeReasonQuietPeriod {
		t.Fatalf("inside the period: %d turns sent, record = %+v; want the hold kept", f.sent, rec)
	}

	// The period passes: everything in the transcript is that much older.
	past := wakeQuietPeriod + time.Minute
	stoppedAt := held.QuietUntil.Add(-wakeQuietPeriod)
	write(dialog(asked.Add(-past))+closed(stoppedAt.Add(-past)), stoppedAt.Add(-past))
	f.run(t)
	if rec := f.record(t); f.sent != 1 || rec.State != wake.StateDelivered {
		t.Fatalf("after the period: %d turns sent, record = %+v; want the wake delivered", f.sent, rec)
	}
}
