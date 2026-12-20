package cli

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// TestWakeAlertEveryDueKindHasText runs every record the hooks can write, each
// state with each word of the closed reason set, through wakeAlertFor, and
// checks that every kind it makes due has alert text. A kind added there
// without a builder in observe.WakeAlert or observe.WakeReviewAlert would
// otherwise be skipped at send time, and a person would never hear of the
// wake it is about. A review's answer note makes its own kinds due, checked
// the same way.
func TestWakeAlertEveryDueKindHasText(t *testing.T) {
	since := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	states := []string{wake.StateHeld, wake.StateClaimed, wake.StateDelivered, wake.StateSentUnconfirmed, wake.StateSpent}
	reasons := []string{""}
	for _, r := range clidoc.WakeHoldReasons() {
		reasons = append(reasons, r.Word)
	}
	kinds := map[string]bool{}
	check := func(what, kind string) {
		kinds[kind] = true
		a, ok := wakeAlertText(kind, "0123456789abcdef", "w-3f9a1c2b7d4e", "watch_acme_widget_7", "host")
		if !ok {
			t.Errorf("%s makes a %q alert due, and niwa has no alert text for it", what, kind)
			return
		}
		if !a.Withheld {
			t.Errorf("the %q alert isn't withheld", kind)
		}
	}
	for _, state := range states {
		for _, reason := range reasons {
			rec := wake.Record{SessionID: "s", WaitID: "w-3f9a1c2b7d4e", State: state, Reason: reason, WakesSince: &since, HeldSince: &since}
			kind, _, ok := wakeAlertFor(rec)
			if !ok {
				continue
			}
			check("a "+state+" record with reason "+reason, kind)
		}
	}
	for _, cause := range []string{watch.AnswerCauseOwnWords, watch.AnswerCauseMismatch} {
		check("an answer note with cause "+cause, cause)
	}
	var got []string
	for k := range kinds {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{
		observe.WakeAlertOutcomeLost, observe.WakeAlertRunningOverdue, observe.WakeAlertKeptUpOverdue, observe.WakeAlertWakeLimit,
		observe.WakeAlertWaitClearedUnsent, observe.WakeAlertWaitClearUnknown, observe.WakeAlertKotoUnreadable,
		observe.WakeAlertOwnWords, observe.WakeAlertAnswerMismatch,
	}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the kinds made due are %v, want %v", got, want)
	}
}
