package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// withWakeArmed answers retaskCore's arm read for the test.
func withWakeArmed(t *testing.T, armed bool) {
	t.Helper()
	saved := wakeStopArmed
	t.Cleanup(func() { wakeStopArmed = saved })
	wakeStopArmed = func() bool { return armed }
}

// wakeCoreCaller is the wake's caller with no hooks, so the test reads what
// retaskCore itself holds the wake to, whatever a hook would decide.
func wakeCoreCaller() retaskCaller {
	return retaskCaller{Kind: retaskCallerWake, Prompt: retaskTestPrompt}
}

// exitPlanLines is a transcript whose last turn holds an open plan approval.
func exitPlanLines() []string {
	return []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_p", "ExitPlanMode")}
}

// The one live session retaskCore lets the wake stop is one waiting on a
// person at a question dialog, and only on an armed host. A permission prompt
// and a plan approval are refused by the core itself, with no hooks, and so
// is a waiting session with no open call or a transcript that can't be read.
// A live idle one is refused running with no stop whether the host is armed
// or not.
func TestWakeCoreStopsOnlyALiveWaitingSessionOnAnArmedHost(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mod        func(*retaskFixture, *retaskSetup)
		lines      []string
		unreadable bool // the transcript read fails at the core's check
		armed      bool
		reason     string // the refusal's word, empty for delivered
		wantStops  int
	}{
		{name: "question dialog on an armed host", mod: permissionPrompt, lines: questionLines(), armed: true, wantStops: 1},
		{name: "question dialog on a host not armed", mod: permissionPrompt, lines: questionLines(), armed: false, reason: wakeReasonNotArmed},
		{name: "permission prompt on an armed host", mod: permissionPrompt, lines: promptLines(), armed: true, reason: wakeReasonRunning},
		{name: "plan approval on an armed host", mod: permissionPrompt, lines: exitPlanLines(), armed: true, reason: wakeReasonRunning},
		{name: "question beside a permission prompt on an armed host", mod: permissionPrompt, lines: append(questionLines(), tToolUse(guardModel, "toolu_b", "Bash")), armed: true, reason: wakeReasonRunning},
		{name: "waiting with no open call on an armed host", mod: permissionPrompt, lines: []string{tUserPrompt("first task")}, armed: true, reason: wakeReasonRunning},
		{name: "transcript unreadable on an armed host", mod: permissionPrompt, lines: questionLines(), unreadable: true, armed: true, reason: wakeReasonCantTell},
		{name: "live idle on an armed host", armed: true, reason: wakeReasonRunning},
		{name: "live idle on a host not armed", armed: false, reason: wakeReasonRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withWakeArmed(t, tc.armed)
			rf := newRetaskFixture(t, tc.mod)
			if tc.lines != nil {
				rf.writeTranscriptLines(t, tc.lines...)
			}
			if tc.unreadable {
				// classify's read succeeds and the core's own read fails, so
				// the refusal is the core's and not a missing classify.
				saved := readPendingCallsFunc
				t.Cleanup(func() { readPendingCallsFunc = saved })
				reads := 0
				readPendingCallsFunc = func(path string) ([]sources.PendingCall, error) {
					reads++
					if reads > 1 {
						return nil, errors.New("transcript unreadable")
					}
					return saved(path)
				}
			}
			res, err := retaskCore(context.Background(), observeView(t, rf), wakeCoreCaller())
			stops, _, wakes := actionCount(rf.stubCalls(t))
			if tc.reason == "" {
				if err != nil || res.Outcome != retaskDelivered {
					t.Fatalf("core = %+v, %v; want delivered", res, err)
				}
				if stops != tc.wantStops || wakes != 1 {
					t.Errorf("stub log holds %d stops and %d wakes, want %d and 1", stops, wakes, tc.wantStops)
				}
				return
			}
			var hr *retaskHookRefusal
			if !errors.As(err, &hr) || hr.Reason != tc.reason {
				t.Fatalf("core = %+v, %v; want a refusal with reason %s", res, err, tc.reason)
			}
			if stops != 0 || wakes != 0 {
				t.Errorf("stub log holds %d stops and %d wakes, want none", stops, wakes)
			}
		})
	}
}
