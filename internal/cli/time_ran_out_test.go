package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// niwa list says that the last pass didn't finish a unit only where the
// record says so for certain: the pass started on it, and a check it stored
// was ended by a time limit. Everything else reads as it always did.
func TestListSaysAUnitWasCutOffOnlyWhenTheRecordShowsIt(t *testing.T) {
	const old = "not reached by the last pass"
	const why = "app: clone URL not checked: fetching its history timed out: the checks of this instance have 15s together"
	then := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	later := then.Add(time.Hour)

	cut := func(evidence string, class removal.KeepClass) removalpass.UnitOutcome {
		return removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachCut, Judged: true,
			Checks: []removal.Check{{Name: removal.CheckRepository, Evidence: evidence, Class: class}}}
	}
	never := removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachNone}
	type pass struct {
		outcome removalpass.UnitOutcome
		at      time.Time
	}
	for _, tc := range []struct {
		name   string
		passes []pass
		want   string
	}{
		{"cut off", []pass{{cut(why, removal.KeepCouldNotCheck), then}},
			"not finished by the last pass: " + why + "; the next pass tries again, and niwa apply brings the workspace's mirrors up to date, which can shorten the check"},
		// A mirror doesn't shorten a walk, so nothing is said of one.
		{"cut off in a walk", []pass{{cut("the walk timed out: the checks of this instance have 15s together", removal.KeepCouldNotCheck), then}},
			"not finished by the last pass: the walk timed out: the checks of this instance have 15s together; the next pass tries again"},
		{"never started, no earlier record", []pass{{never, then}}, old},
		// The later pass writes the earlier record again, its reason included.
		{"never started, with an earlier pass's reason", []pass{{cut(why, removal.KeepCouldNotCheck), then}, {never, later}}, old},
		{"cut off before its checks", []pass{{removalpass.UnitOutcome{Kind: removalpass.OutcomeUnreached, Reach: removalpass.ReachCut}, then}}, old},
		{"cut off, but no reason names a limit", []pass{{cut("app: clone URL unreachable: Connection timed out after 10001 milliseconds", removal.KeepCouldNotCheck), then}}, old},
		{"cut off, but the reason is something it holds", []pass{{cut("branch x timed out after 15s", removal.KeepHeld), then}}, old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOverFixture(t)
			for _, p := range tc.passes {
				var prev *removal.UnitRecord
				if r := removal.ReadUnit(f.ledger, f.inst); r.Kind == removal.UnitValid {
					prev = r.Record
				}
				rec := removalpass.BuildUnitRecord(p.outcome, prev, time.Time{}, nil, p.at)
				if err := removal.WriteUnit(f.ledger, f.inst, rec, p.at); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "never started, with an earlier pass's reason" {
				r := removal.ReadUnit(f.ledger, f.inst)
				if len(r.Record.KeptBy) != 1 || !strings.Contains(r.Record.KeptBy[0].Evidence, "timed out") {
					t.Fatalf("kept_by = %+v; the test needs the earlier pass's reason still in the record", r.Record.KeptBy)
				}
			}
			var said []string
			for _, line := range strings.Split(f.listOutput(t, false), "\n") {
				if strings.Contains(line, "by the last pass") {
					said = append(said, strings.TrimSpace(line))
				}
			}
			if len(said) != 1 || said[0] != tc.want {
				t.Errorf("niwa list says %q; want %q", said, tc.want)
			}
		})
	}
}
