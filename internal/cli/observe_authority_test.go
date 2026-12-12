package cli

import (
	"context"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
)

// An act on a session the instance's authority record doesn't bind (here,
// the record is missing, so the lookup answers record-unusable) is refused
// before anything is stopped or woken: the watcher holds no authority over
// it.
func TestObserverUnstickRefusesWithoutAuthority(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	rf.writeTranscriptLines(t, promptLines()...)
	withFacts(t, autoFacts)
	res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow})
	stops, _, wakes := actionCount(rf.stubCalls(t))
	if res.Reason != "no-authority" || res.State != "no-authority" || res.Sent || res.Stopped || stops != 0 || wakes != 0 {
		t.Fatalf("No authority check: an act on a session with no authority record gave %+v after %d stop and %d wake calls; want a no-authority refusal with no stop and no wake", res, stops, wakes)
	}
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("a refused act wrote the ledger: %+v", got)
	}
}
