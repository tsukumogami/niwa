package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The quiet period runs from the later of the person's last turn and the
// latest time an entry niwa can't count may have been written. The detail says
// which it was, and only a turn known to be a person's starts the count again.
func TestQuietPeriodRunsFromTheLaterTime(t *testing.T) {
	early, late := wakeTestNow.Add(-10*time.Minute), wakeTestNow.Add(-5*time.Minute)
	since := wakeTestNow.Add(-time.Hour)
	old := wakeTestNow.Add(-2 * time.Hour)
	const typed, maybe = "a person typed in the session", "an entry that may be a person's"
	for name, tc := range map[string]struct {
		person activity.Activity
		from   time.Time // zero when nothing holds
		detail string
		wakes  int
	}{
		"the entry is later": {activity.Activity{State: activity.StateAt, At: early, MaybeAt: late}, late, maybe, 0},
		"the turn is later":  {activity.Activity{State: activity.StateAt, At: late, MaybeAt: early}, late, typed, 0},
		"only the entry":     {activity.Activity{State: activity.StateNone, MaybeAt: late}, late, maybe, 3},
		"an old turn":        {activity.Activity{State: activity.StateAt, At: old, MaybeAt: late}, late, maybe, 3},
		"both old":           {activity.Activity{State: activity.StateAt, At: old, MaybeAt: old.Add(time.Minute)}, time.Time{}, "", 3},
		"neither":            {activity.Activity{State: activity.StateNone}, time.Time{}, "", 3},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := wakeTestRun(t)
			w.count = wakeCount(&wake.Record{Wakes: 3, WakesSince: &since}, tc.person)
			if w.count.wakes != tc.wakes {
				t.Errorf("wakes = %d, want %d", w.count.wakes, tc.wakes)
			}
			h, err := w.turnLimits(tc.person, wakeTestNow)
			if err != nil {
				t.Fatal(err)
			}
			if tc.from.IsZero() {
				if h != nil {
					t.Fatalf("held %+v, want no hold", h)
				}
				return
			}
			if h == nil || h.reason != wakeReasonQuietPeriod || !h.quietUntil.Equal(tc.from.Add(wakeQuietPeriod)) || !strings.Contains(h.detail, tc.detail) {
				t.Errorf("held %+v, want until %v with %q", h, tc.from.Add(wakeQuietPeriod), tc.detail)
			}
		})
	}
}

// An activity niwa can't tell still carries the time, so removal can keep for
// it: when the turn could sit before the read, and when the state file can't
// be read.
func TestUnknownActivityCarriesTheUncountedTime(t *testing.T) {
	at := wakeTestNow.Add(-time.Hour)
	typed := wakeTestNow.Add(-2 * time.Hour)
	for name, tc := range map[string]struct {
		res   activity.Result
		known bool
	}{
		"beyond the read": {activity.Result{
			Turns:    []activity.Turn{{}},
			Possible: []activity.Possible{{Turn: 0, By: at}},
		}, true},
		"no state to read": {activity.Result{
			Turns:    []activity.Turn{{At: typed, Human: true, Readable: true}, {}},
			Possible: []activity.Possible{{Turn: 0, At: typed}, {Turn: 1, By: at}},
		}, false},
	} {
		person, _ := sessionlist.ResolveActivity(tc.res, wakeTestNow, workspace.SessionState{}, tc.known)
		if person.State != activity.StateUnknown || !person.MaybeAt.Equal(at) {
			t.Errorf("%s: activity = %+v, want unknown with %v", name, person, at)
		}
	}
}
