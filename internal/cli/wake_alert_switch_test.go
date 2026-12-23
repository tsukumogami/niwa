package cli

import (
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// With the wake switch off, a niwa watch review's alerts that report
// something that already happened (a lost wake, a wait cleared with no turn
// sent or with niwa unable to tell, an answer in a person's own words or in a
// form niwa didn't raise it in) are still due, and the koto-unreadable hold,
// like the overdue and wake-limit holds, makes nothing due. With the switch
// on every one of them is due, so the switch alone makes the difference.
func TestWakeAlertSwitchOffReviewKinds(t *testing.T) {
	held := time.Now().Add(-wakeRunningOverdue - time.Minute).UTC()
	type alertSource struct {
		rec  *wake.Record
		note string
	}
	sources := map[string]alertSource{
		observe.WakeAlertOutcomeLost:       {rec: &wake.Record{State: wake.StateSpent, Reason: wakeReasonOutcomeLost}},
		observe.WakeAlertWaitClearedUnsent: {rec: &wake.Record{State: wake.StateSpent, Reason: wakeReasonWaitClearedUnsent}},
		observe.WakeAlertWaitClearUnknown:  {rec: &wake.Record{State: wake.StateSpent, Reason: wakeReasonWaitClearUnknown}},
		observe.WakeAlertOwnWords:          {note: watch.AnswerCauseOwnWords},
		observe.WakeAlertAnswerMismatch:    {note: watch.AnswerCauseMismatch},
		observe.WakeAlertKotoUnreadable:    {rec: &wake.Record{State: wake.StateHeld, Reason: wakeReasonKotoUnreadable, HeldSince: &held}},
		observe.WakeAlertRunningOverdue:    {rec: &wake.Record{State: wake.StateHeld, Reason: wakeReasonRunningOverdue, HeldSince: &held}},
		observe.WakeAlertKeptUpOverdue:     {rec: &wake.Record{State: wake.StateHeld, Reason: wakeReasonKeptUpOverdue, HeldSince: &held}},
		observe.WakeAlertWakeLimit:         {rec: &wake.Record{State: wake.StateHeld, Reason: wakeReasonWakeLimit, Wakes: wakeLimit, WakesSince: &wakeLimitSince, HeldSince: &held}},
	}
	goesOut := map[string]bool{
		observe.WakeAlertOutcomeLost: true, observe.WakeAlertWaitClearedUnsent: true, observe.WakeAlertWaitClearUnknown: true,
		observe.WakeAlertOwnWords: true, observe.WakeAlertAnswerMismatch: true,
	}
	kinds := make([]string, 0, len(sources))
	for k := range sources {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		src := sources[kind]
		for _, on := range []bool{false, true} {
			name := kind + "/switch-off"
			if on {
				name = kind + "/switch-on"
			}
			t.Run(name, func(t *testing.T) {
				a := newAnswerWake(t, 1, false, func(rec *watch.StagedRecord, ids []string) {
					if src.note != "" {
						rec.AnswerNote = &watch.NeedNote{Cause: src.note, WaitID: rec.WaitID, Need: ids[0], At: time.Now().UTC().Format(time.RFC3339)}
					}
				})
				if !on {
					if err := wake.TurnOff(a.home); err != nil {
						t.Fatal(err)
					}
				}
				if src.rec != nil {
					r := *src.rec
					r.SessionID, r.Instance, r.WaitID = watchCharSessionID, a.inst, a.wid
					if err := wake.WriteRecord(a.home, wake.HeldInstanceLock(a.inst), r); err != nil {
						t.Fatal(err)
					}
				}
				cands, err := wakeCandidates(a.home, os.Stderr)
				if err != nil || len(cands) != 1 || !cands[0].Review {
					t.Fatalf("candidates %+v, %v", cands, err)
				}
				var got []string
				for _, d := range wakeAlertsDue(a.home, cands, os.Stderr) {
					got = append(got, d.kind)
				}
				var want []string
				if on || goesOut[kind] {
					want = []string{kind}
				}
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Fatalf("alerts due = %v, want %v", got, want)
				}
			})
		}
	}
}
