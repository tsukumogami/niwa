package cli

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/wake"
)

// withStopIdleAllowed answers retaskCore's read of the switch and the block.
func withStopIdleAllowed(t *testing.T, on, allowed bool) {
	t.Helper()
	saved := wakeStopIdleAllowed
	t.Cleanup(func() { wakeStopIdleAllowed = saved })
	wakeStopIdleAllowed = func(string) (wake.Switch, bool, bool, *wake.StopsBlocked) {
		return wake.Switch{}, on, allowed, nil
	}
}

func tTurn(kind, uuid, text string) string {
	return tLine(map[string]any{"type": kind, "uuid": uuid, "message": map[string]any{"role": kind, "content": text}})
}

// retaskCore stops a live idle session for the wake and resumes it with its
// turn only when both counts are stated and 0, and the switch allows it.
func TestWakeCoreStopsALiveIdleSessionWithNothingInFlight(t *testing.T) {
	for _, tc := range []struct {
		name     string
		inFlight map[string]any
		allowed  bool
		reason   string
	}{
		{name: "nothing in flight", inFlight: map[string]any{"tasks": 0, "queued": 0}, allowed: true},
		// A task keeps the session listed busy, and the core refuses it busy
		// before the wake's own check is reached.
		{name: "a background task", inFlight: map[string]any{"tasks": 1, "queued": 0}, allowed: true, reason: retaskBusy},
		{name: "a queued message", inFlight: map[string]any{"tasks": 0, "queued": 1}, allowed: true, reason: wakeReasonRunning},
		{name: "no queued count", inFlight: map[string]any{"tasks": 0}, allowed: true, reason: wakeReasonRunning},
		{name: "no counts", allowed: true, reason: wakeReasonRunning},
		{name: "older terms", inFlight: map[string]any{"tasks": 0, "queued": 0}, reason: wakeReasonRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withStopIdleAllowed(t, true, tc.allowed)
			rf := newRetaskFixture(t, nil)
			rf.writeTranscriptLines(t, tTurn("user", "u-1", "first task"), tTurn("assistant", "a-1", "done"))
			if tc.inFlight != nil {
				rf.setJobFields(t, map[string]any{"inFlight": tc.inFlight})
			}
			res, err := retaskCore(context.Background(), observeView(t, rf), wakeCoreCaller())
			stops, _, wakes := actionCount(rf.stubCalls(t))
			if tc.reason == "" {
				if err != nil || res.Outcome != retaskDelivered || !res.Stopped || res.CutShort {
					t.Fatalf("core = %+v, %v; want delivered after a stop, not cut short", res, err)
				}
				if stops != 1 || wakes != 1 {
					t.Errorf("stub log holds %d stops and %d wakes, want 1 and 1", stops, wakes)
				}
				return
			}
			if err == nil || res.Outcome != retaskRefused || res.State != tc.reason || res.Stopped {
				t.Fatalf("core = %+v, %v; want a refusal with reason %s and no stop", res, err, tc.reason)
			}
			if stops != 0 || wakes != 0 {
				t.Errorf("stub log holds %d stops and %d wakes, want none", stops, wakes)
			}
		})
	}
}

// The last read before the stop can refuse: nothing is stopped.
func TestWakeCoreFinalReadRefusesBeforeTheStop(t *testing.T) {
	withStopIdleAllowed(t, true, true)
	rf := newRetaskFixture(t, nil)
	rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
	c := wakeCoreCaller()
	c.PreStopFinal = func(context.Context, workerSnapshot) error {
		return wakeRefusal(wakeReasonQuietPeriod, "a person typed")
	}
	_, err := retaskCore(context.Background(), observeView(t, rf), c)
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || hr.Reason != wakeReasonQuietPeriod {
		t.Fatalf("err = %v, want quiet-period", err)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 0 || wakes != 0 {
		t.Errorf("stub log holds %d stops and %d wakes, want none", stops, wakes)
	}
}

// A message that lands between the last read and the stop: the session is
// still resumed with its turn, and the result says the stop cut a turn
// short. The message is planted at the stop itself, the latest point.
func TestWakeCoreSaysAStopCutATurnShort(t *testing.T) {
	withStopIdleAllowed(t, true, true)
	rf := newRetaskFixture(t, nil)
	rf.writeTranscriptLines(t, tTurn("user", "u-1", "first task"), tTurn("assistant", "a-1", "done"))
	rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0}})
	inner := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = inner })
	stopSessionFunc = func(ctx context.Context, short string) error {
		p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString(tTurn("user", "u-2", "a message right before the stop") + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		return inner(ctx, short)
	}
	res, err := retaskCore(context.Background(), observeView(t, rf), wakeCoreCaller())
	if err != nil || res.Outcome != retaskDelivered || !res.CutShort {
		t.Fatalf("core = %+v, %v; want delivered and cut short", res, err)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("stub log holds %d stops and %d wakes, want 1 and 1", stops, wakes)
	}
}
