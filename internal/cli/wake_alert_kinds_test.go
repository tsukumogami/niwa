package cli

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// TestWakeAlertEveryDueKindHasText runs every record the hooks can write, each
// state with each word of the closed reason set, through wakeAlertFor, and
// checks that every kind it makes due has alert text. A kind added there
// without a builder in observe.WakeAlert would otherwise be skipped at send
// time, and a person would never hear of the wake it is about.
func TestWakeAlertEveryDueKindHasText(t *testing.T) {
	since := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	states := []string{wake.StateHeld, wake.StateClaimed, wake.StateDelivered, wake.StateSentUnconfirmed, wake.StateSpent}
	reasons := []string{""}
	for _, r := range clidoc.WakeHoldReasons() {
		reasons = append(reasons, r.Word)
	}
	kinds := map[string]bool{}
	for _, state := range states {
		for _, reason := range reasons {
			rec := wake.Record{SessionID: "s", WaitID: "w-3f9a1c2b7d4e", State: state, Reason: reason, WakesSince: &since, HeldSince: &since}
			kind, _, ok := wakeAlertFor(rec)
			if !ok {
				continue
			}
			kinds[kind] = true
			a, ok := observe.WakeAlert(kind, "0123456789abcdef", rec.WaitID, "host")
			if !ok {
				t.Errorf("a %s record with reason %q makes a %q alert due, and observe.WakeAlert has no text for it", state, reason, kind)
				continue
			}
			if !a.Withheld {
				t.Errorf("the %q alert isn't withheld", kind)
			}
		}
	}
	var got []string
	for k := range kinds {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{observe.WakeAlertOutcomeLost, observe.WakeAlertRunningOverdue, observe.WakeAlertKeptUpOverdue, observe.WakeAlertAttachedOverdue, observe.WakeAlertAttachUnknownOverdue, observe.WakeAlertWakeLimit}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the kinds made due are %v, want %v", got, want)
	}
}
