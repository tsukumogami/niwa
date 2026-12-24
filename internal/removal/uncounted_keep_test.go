package removal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// An entry niwa can't count keeps for 72 hours after the latest time it may
// have been written, with its own line: at the window's end it still keeps,
// not due, and a second later it is the baseline.
func TestSessionUncountedWindow(t *testing.T) {
	at := keepNow.Add(-ActivityWindow)
	v := judge(t, keepNow, SessionFacts{ID: "s", Activity: at.Add(-time.Hour), UncountedActivity: at})
	if v.Kind != Keep || len(v.Checks) != 1 {
		t.Fatalf("at the window's end: verdict %s %+v; want kept once", v.Kind, v.Checks)
	}
	want := "held by session s: an entry niwa can't count may be a person's, written by " + at.Format(time.RFC3339)
	if first, _ := v.First(); !strings.HasPrefix(first.Evidence, want) || !first.Review.Equal(keepNow) || first.Due {
		t.Errorf("check = %+v, want %q until %v, not due", first, want, keepNow)
	}
	if got, want := judge(t, keepNow, SessionFacts{ID: "s", UncountedActivity: at.Add(-time.Second)}).Kind, baseline(t, keepNow); got != want {
		t.Errorf("past the window: verdict %s; want the baseline %s", got, want)
	}
}

// A turn another keep already covers isn't said twice.
func TestSessionUncountedSaidOnce(t *testing.T) {
	at := keepNow.Add(-time.Hour)
	for name, s := range map[string]SessionFacts{
		"a person's turn":                         {ID: "s", Activity: at, UncountedActivity: at},
		"an unattributed turn":                    {ID: "s", UnattributedActivity: at, UncountedActivity: at},
		"an unattributed turn that can't be told": {ID: "s", UnattributedUnreadable: true, UncountedActivity: at},
	} {
		keeps := SessionKeeps([]SessionFacts{s}, keepNow)
		if len(keeps) != 1 || strings.Contains(keeps[0].Evidence, "can't count") {
			t.Errorf("%s: keeps = %+v, want its own line only", name, keeps)
		}
	}
}

// The latest of the three times is the one that voids a mark.
func TestLatestActivityCountsAnUncountedEntry(t *testing.T) {
	early, late := keepNow.Add(-2*time.Hour), keepNow.Add(-time.Hour)
	for name, s := range map[string]SessionFacts{
		"uncounted latest":    {Activity: early, UnattributedActivity: early, UncountedActivity: late},
		"unattributed latest": {Activity: early, UnattributedActivity: late, UncountedActivity: early},
		"person's latest":     {Activity: late, UnattributedActivity: early, UncountedActivity: early},
	} {
		if got := s.LatestActivity(); !got.Equal(late) {
			t.Errorf("%s: got %v, want %v", name, got, late)
		}
	}
}

// An entry niwa can't count may be older than a keep record, so it never ends
// the record's hold, however late the time it may have been written by.
func TestKeepRecordHoldOutlastsAnUncountedEntry(t *testing.T) {
	f := newFixture(t)
	written := time.Now().Add(-time.Hour)
	writeKeep(t, f.instance, keepAt(written, map[string]any{"protects": []string{ProtectsInstance}}))
	u := f.unit()
	u.Sessions = []SessionFacts{{ID: "s1", Activity: written.Add(-time.Minute), UncountedActivity: written.Add(time.Minute)}}
	if _, ok := keepHoldCheck(Evaluate(context.Background(), u, f.policy(t))); !ok {
		t.Error("an entry niwa can't count ended the record's hold")
	}
	if _, _, held := KeepRecordHold(f.instance, "", u.Sessions); !held {
		t.Error("KeepRecordHold doesn't hold beside an entry niwa can't count")
	}
}
