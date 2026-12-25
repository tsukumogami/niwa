package sessionlist

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The turn a niwa retask or a niwa resume sent is somebody taking the session
// up again, so it releases an earlier niwa stop. One niwa sent by itself isn't.
// stopStanding (internal/cli) answers for a retask from its ledger entry alone,
// before it asks activity.Released, so its own test can't see what
// ActivityLedger says of a retask.
func TestActivityLedgerDeliberate(t *testing.T) {
	stop := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	sent := stop.Add(time.Minute)
	for _, c := range []struct {
		kind string
		want activity.Release
	}{
		{workspace.LedgerKindRetask, activity.WasReleased},
		{workspace.LedgerKindResume, activity.WasReleased},
		{workspace.LedgerKindObserve, activity.NotReleased},
		{workspace.LedgerKindWatchContinue, activity.NotReleased},
	} {
		t.Run(c.kind, func(t *testing.T) {
			res := activity.Result{Whole: true, Turns: []activity.Turn{
				{At: stop.Add(-time.Hour), Human: true, Readable: true},
				{At: sent.Add(5 * time.Second), Human: true, Readable: true},
			}}
			st := workspace.SessionState{Ledger: []workspace.LedgerEntry{{At: sent, Kind: c.kind}}}
			if got := activity.Released(res, stop, sent.Add(time.Hour), ActivityLedger(st)...); got != c.want {
				t.Errorf("Released with a %s entry = %d, want %d", c.kind, got, c.want)
			}
		})
	}
}
