package cli

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// wakeAlertKindsMadeDue is every alert kind the code can make due, read from
// the code: every record the hooks can write, each state with each word of
// the closed reason set and each retask refusal a record may carry, for a
// session stopped live or not and a stops block written or not, run through
// wakeAlertFor, and each cause a review's answer note may carry. Each kind
// maps to the first source that made it due.
func wakeAlertKindsMadeDue(t *testing.T) map[string]string {
	t.Helper()
	since := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	states := []string{wake.StateHeld, wake.StateClaimed, wake.StateDelivered, wake.StateSentUnconfirmed, wake.StateSpent}
	reasons := []string{"", wakeReasonTranscriptDirGone, wakeReasonHooksMissing, wakeReasonDirNotTrusted, retaskDirNotTrusted}
	for _, r := range clidoc.WakeHoldReasons() {
		reasons = append(reasons, r.Word)
	}
	kinds := map[string]string{}
	for _, state := range states {
		for _, reason := range reasons {
			for _, live := range []bool{false, true} {
				for _, blockFailed := range []bool{false, true} {
					rec := wake.Record{SessionID: "s", WaitID: "w-3f9a1c2b7d4e", State: state, Reason: reason, WakesSince: &since, HeldSince: &since,
						StoppedLive: live, BlockFailed: blockFailed}
					kind, _, ok := wakeAlertFor(rec)
					if !ok {
						continue
					}
					if _, seen := kinds[kind]; !seen {
						kinds[kind] = fmt.Sprintf("a %s record with reason %q (stopped live %v, block failed %v)", state, reason, live, blockFailed)
					}
				}
			}
		}
	}
	for _, cause := range []string{watch.AnswerCauseOwnWords, watch.AnswerCauseMismatch} {
		if _, seen := kinds[cause]; !seen {
			kinds[cause] = "an answer note with cause " + cause
		}
	}
	return kinds
}

// TestWakeAlertEveryDueKindHasText checks that every kind the code can make
// due has alert text. A kind added to wakeAlertFor without a builder in
// observe.WakeAlert or observe.WakeReviewAlert would otherwise be skipped at
// send time, and a person would never hear of the wake it is about. A
// review's answer note makes its own kinds due, checked the same way.
func TestWakeAlertEveryDueKindHasText(t *testing.T) {
	kinds := wakeAlertKindsMadeDue(t)
	var got []string
	for kind, what := range kinds {
		got = append(got, kind)
		a, ok := wakeAlertText(kind, "0123456789abcdef", "w-3f9a1c2b7d4e", "watch_acme_widget_7", "host")
		if !ok {
			t.Errorf("%s makes a %q alert due, and niwa has no alert text for it", what, kind)
			continue
		}
		if !a.Withheld {
			t.Errorf("the %q alert isn't withheld", kind)
		}
	}
	sort.Strings(got)
	want := []string{
		observe.WakeAlertOutcomeLost, observe.WakeAlertRunningOverdue, observe.WakeAlertKeptUpOverdue,
		observe.WakeAlertAttachedOverdue, observe.WakeAlertAttachUnknownOverdue, observe.WakeAlertWakeLimit,
		observe.WakeAlertTurnUnconfirmed, observe.WakeAlertTurnSaved, observe.WakeAlertBlockUnwritten,
		observe.WakeAlertTranscriptDirGone, observe.WakeAlertHooksMissing, observe.WakeAlertDirNotTrusted,
		observe.WakeAlertWaitClearedUnsent, observe.WakeAlertWaitClearUnknown, observe.WakeAlertKotoUnreadable,
		observe.WakeAlertOwnWords, observe.WakeAlertAnswerMismatch,
	}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the kinds made due are %v, want %v", got, want)
	}
}

// wakeAlertKindsNeedingSwitch are the alerts that tell a person a wake is
// waiting on them, which go out only while the wake switch is on. Together
// with wakeAlertSwitchOffKinds in the code they must place every kind.
var wakeAlertKindsNeedingSwitch = []string{
	observe.WakeAlertRunningOverdue,
	observe.WakeAlertKeptUpOverdue,
	observe.WakeAlertAttachedOverdue,
	observe.WakeAlertAttachUnknownOverdue,
	observe.WakeAlertWakeLimit,
	observe.WakeAlertTranscriptDirGone,
	observe.WakeAlertHooksMissing,
	observe.WakeAlertDirNotTrusted,
	observe.WakeAlertKotoUnreadable,
}

// Every alert kind the code can make due is in exactly one of the two lists:
// the code's list of kinds that go out with the switch off, or this test's
// list of kinds that need it. A kind added later fails here until someone
// places it, and wakeAlertNeedsSwitch answers as the lists say.
func TestWakeAlertEveryKindPlacedForTheSwitch(t *testing.T) {
	off := map[string]bool{}
	for _, k := range wakeAlertSwitchOffKinds {
		if off[k] {
			t.Errorf("%q is listed twice among the kinds that go out with the switch off", k)
		}
		off[k] = true
	}
	needs := map[string]bool{}
	for _, k := range wakeAlertKindsNeedingSwitch {
		if needs[k] {
			t.Errorf("%q is listed twice among the kinds that need the switch", k)
		}
		needs[k] = true
	}
	kinds := wakeAlertKindsMadeDue(t)
	for kind, what := range kinds {
		switch {
		case off[kind] && needs[kind]:
			t.Errorf("%q (made due by %s) is in both lists", kind, what)
		case !off[kind] && !needs[kind]:
			t.Errorf("%q (made due by %s) is in neither list: place it in wakeAlertSwitchOffKinds or the test's needs-switch list", kind, what)
		case wakeAlertNeedsSwitch(kind) != needs[kind]:
			t.Errorf("wakeAlertNeedsSwitch(%q) = %v, want %v", kind, wakeAlertNeedsSwitch(kind), needs[kind])
		}
	}
	for k := range off {
		if _, ok := kinds[k]; !ok {
			t.Errorf("%q goes out with the switch off, and the code makes no such alert due", k)
		}
	}
	for k := range needs {
		if _, ok := kinds[k]; !ok {
			t.Errorf("%q needs the switch, and the code makes no such alert due", k)
		}
	}
	if !wakeAlertNeedsSwitch("a-kind-nobody-placed") {
		t.Error("a kind in neither list goes out with the switch off; it should need the switch")
	}
}
