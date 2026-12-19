package cli

import (
	"context"
	"errors"
	"testing"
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

// The one live session retaskCore lets the wake stop is one waiting on a
// person, and only on an armed host. A live idle one is refused running with
// no stop whether the host is armed or not.
func TestWakeCoreStopsOnlyALiveWaitingSessionOnAnArmedHost(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mod       func(*retaskFixture, *retaskSetup)
		lines     []string
		armed     bool
		reason    string // the refusal's word, empty for delivered
		wantStops int
	}{
		{name: "live waiting on an armed host", mod: permissionPrompt, lines: promptLines(), armed: true, wantStops: 1},
		{name: "live waiting on a host not armed", mod: permissionPrompt, lines: promptLines(), armed: false, reason: wakeReasonNotArmed},
		{name: "live idle on an armed host", armed: true, reason: wakeReasonRunning},
		{name: "live idle on a host not armed", armed: false, reason: wakeReasonRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withWakeArmed(t, tc.armed)
			rf := newRetaskFixture(t, tc.mod)
			if tc.lines != nil {
				rf.writeTranscriptLines(t, tc.lines...)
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
