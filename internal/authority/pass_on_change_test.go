package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// emptyCarrier is a parentless dispatch's record holding nothing and
// carrying no pass-on right.
func emptyCarrier() Record {
	r := grantedMergePR()
	r.Grant = []GrantEntry{}
	return r
}

func TestApply_GivesThePassOnRightOnItsOwn(t *testing.T) {
	rec := emptyCarrier()
	entry, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{MergePR}}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PassOnEntry{{Authority: MergePR, Since: "2026-12-15T18:00:00Z"}}; !reflect.DeepEqual(rec.PassOn, want) {
		t.Errorf("pass_on = %+v, want %+v", rec.PassOn, want)
	}
	if len(rec.Grant) != 0 {
		t.Errorf("giving the right changed the grant: %+v", rec.Grant)
	}
	if !reflect.DeepEqual(entry.PassOnAdded, []Authority{MergePR}) || len(entry.PassOnRemoved) != 0 || len(entry.Added) != 0 || len(entry.Removed) != 0 {
		t.Errorf("entry = %+v", entry)
	}
	if rec.Change == nil || len(rec.Change.History) != 1 {
		t.Fatalf("change = %+v", rec.Change)
	}

	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, b); err != nil {
		t.Fatal(err)
	}
	wantEntry := `{"at":"2026-12-15T18:00:00Z","by":{"kind":"person"},"via":"terminal","added":[],"removed":[],"pass_on_added":["merge-pr"]}`
	if !strings.Contains(compact.String(), `"history":[`+wantEntry+`]`) {
		t.Errorf("the history entry isn't written with pass_on_added:\n%s", b)
	}
	got, err := ParseRecord(b)
	if err != nil {
		t.Fatal(err)
	}
	if e := got.Change.History[0]; e.Unreadable || !reflect.DeepEqual(e.PassOnAdded, []Authority{MergePR}) {
		t.Errorf("the entry reads back as %+v", e)
	}
	again, _ := got.MarshalJSON()
	if !bytes.Equal(again, b) {
		t.Errorf("the changed record doesn't round-trip:\n%s\nwant\n%s", again, b)
	}
}

func TestApply_TakesThePassOnRightAway(t *testing.T) {
	rec := emptyCarrier()
	rec.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-01T00:00:00Z"}, {Authority: CutRelease, Since: "2026-12-02T00:00:00Z"}}
	entry, err := Apply(&rec, ChangeRequest{RemovePassOn: []Authority{MergePR}}, changeAt, personAtTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PassOnEntry{{Authority: CutRelease, Since: "2026-12-02T00:00:00Z"}}; !reflect.DeepEqual(rec.PassOn, want) {
		t.Errorf("pass_on = %+v, want the entry left keeping its since %+v", rec.PassOn, want)
	}
	if !reflect.DeepEqual(entry.PassOnRemoved, []Authority{MergePR}) {
		t.Errorf("entry = %+v", entry)
	}

	// Taking the last one away leaves an empty member, not none.
	if _, err := Apply(&rec, ChangeRequest{RemovePassOn: []Authority{CutRelease}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if rec.PassOn == nil || len(rec.PassOn) != 0 {
		t.Errorf("pass_on = %#v, want an empty non-nil member", rec.PassOn)
	}

	// Taking away a right the record doesn't carry is no change, and adds
	// no entry.
	snapshot := rec
	snapshot.Change = &Change{History: append([]HistoryEntry{}, rec.Change.History...)}
	if _, err := Apply(&rec, ChangeRequest{RemovePassOn: []Authority{MergePR}}, changeAt.Add(2*time.Minute), personAtTerminal); !errors.Is(err, ErrNoChange) {
		t.Fatalf("err = %v, want ErrNoChange", err)
	}
	if len(rec.Change.History) != len(snapshot.Change.History) {
		t.Errorf("a no-change removal added a history entry")
	}
}

func TestApply_GivingACarriedRightChangesNothing(t *testing.T) {
	rec := emptyCarrier()
	rec.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-01T00:00:00Z"}}
	before := rec
	if _, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{MergePR}}, changeAt, personAtTerminal); !errors.Is(err, ErrNoChange) {
		t.Fatalf("err = %v, want ErrNoChange", err)
	}
	if !reflect.DeepEqual(rec, before) {
		t.Errorf("the record changed: %+v", rec)
	}
}

func TestApply_RefusesTheRightBothGivenAndTakenAway(t *testing.T) {
	rec := emptyCarrier()
	if _, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{MergePR}, RemovePassOn: []Authority{MergePR}}, changeAt, personAtTerminal); err == nil || errors.Is(err, ErrNoChange) {
		t.Errorf("err = %v, want a refusal", err)
	}
	if _, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{"deploy-prod"}}, changeAt, personAtTerminal); err == nil {
		t.Errorf("an unknown authority's right was given")
	}
}

func TestNoticeNamesAPassOnChange(t *testing.T) {
	rec := emptyCarrier()
	if _, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(&rec, ChangeRequest{RemovePassOn: []Authority{MergePR}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	n := Notice(rec, nil, nil)
	for _, want := range []string{"gave the right to pass on merge-pr", "took away the right to pass on merge-pr", "Authorities held now: none"} {
		if !strings.Contains(n, want) {
			t.Errorf("the notice lacks %q:\n%s", want, n)
		}
	}
}

// rightBounds is a person's bounds for a change: a ceiling of merge-pr and
// close-issue, a target's dispatcher holding merge-pr, and no changer.
func rightBounds() ChangeBounds {
	merge := []Authority{MergePR}
	return ChangeBounds{
		Ceiling: []Authority{MergePR, CloseIssue}, CeilingSource: LayerWorkspace,
		LevelCeiling: Autonomous, LevelCeilingSource: LayerBuiltIn,
		Dispatcher:      ShareBound{Held: merge, Level: Autonomous, Who: "the dispatcher"},
		RightDispatcher: ShareBound{Held: merge, Level: Autonomous, Who: "the dispatcher"},
	}
}

// A right given is held to the ceiling and then to RightDispatcher, each
// refusal naming the right; one inside both passes.
func TestCheckBounds_HoldsAGivenRightToTheCeilingAndTheDispatcher(t *testing.T) {
	for _, tc := range []struct {
		name   string
		right  []Authority
		bound  string
		detail string
	}{
		{"inside both", []Authority{MergePR}, "", ""},
		{"outside the ceiling", []Authority{CutRelease}, BoundCeiling, "the right to pass on cut-release is outside the grant ceiling (merge-pr, close-issue, from workspace)"},
		{"past the dispatcher", []Authority{CloseIssue}, BoundDispatcher, "the right to pass on close-issue is past what the dispatcher holds (merge-pr)"},
		{"the ceiling first", []Authority{CloseIssue, CutRelease}, BoundCeiling, "cut-release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckBounds(nil, nil, tc.right, rightBounds())
			var be *BoundError
			switch {
			case tc.bound == "":
				if err != nil {
					t.Errorf("err = %v, want none", err)
				}
			case !errors.As(err, &be) || be.Bound != tc.bound:
				t.Errorf("err = %v, want bound %s", err, tc.bound)
			case !strings.Contains(be.Detail, tc.detail):
				t.Errorf("detail = %q, want it to hold %q", be.Detail, tc.detail)
			}
		})
	}
}

// The right is bounded by RightDispatcher alone: a dispatcher that may pass
// an authority on, which a caller would put in Dispatcher, doesn't let the
// right through, and the changer's share never bounds it.
func TestCheckBounds_TheRightReadsRightDispatcherOnly(t *testing.T) {
	b := rightBounds()
	b.Dispatcher.Held = []Authority{MergePR, CloseIssue}
	b.RightDispatcher.Held = []Authority{}
	var be *BoundError
	if err := CheckBounds(nil, nil, []Authority{MergePR}, b); !errors.As(err, &be) || be.Bound != BoundDispatcher {
		t.Errorf("err = %v, want the dispatcher bound", err)
	}
	b = rightBounds()
	b.Changer = &ShareBound{Held: []Authority{}, Level: Strict, Who: "the changer"}
	if err := CheckBounds(nil, nil, []Authority{MergePR}, b); err != nil {
		t.Errorf("the changer's share bounded a right: %v", err)
	}
}

// A grant addition and a right given in one change are each held to their
// own bound, and the refusal names the one that failed.
func TestCheckBounds_AGrantAndARightTogether(t *testing.T) {
	b := rightBounds()
	b.Dispatcher.Held = []Authority{MergePR, CloseIssue}
	var be *BoundError
	err := CheckBounds([]Authority{CloseIssue}, nil, []Authority{CloseIssue}, b)
	if !errors.As(err, &be) || be.Bound != BoundDispatcher {
		t.Fatalf("err = %v, want the dispatcher bound", err)
	}
	if !strings.Contains(be.Detail, "the right to pass on close-issue") || strings.Contains(be.Detail, "authority close-issue") {
		t.Errorf("detail = %q, want only the right named", be.Detail)
	}

	b = rightBounds()
	err = CheckBounds([]Authority{CloseIssue}, nil, []Authority{MergePR}, b)
	if !errors.As(err, &be) || be.Bound != BoundDispatcher {
		t.Fatalf("err = %v, want the dispatcher bound", err)
	}
	if !strings.Contains(be.Detail, "authority close-issue is past") || strings.Contains(be.Detail, "the right to pass on") {
		t.Errorf("detail = %q, want only the grant named", be.Detail)
	}

	if err := CheckBounds([]Authority{MergePR}, nil, []Authority{MergePR}, rightBounds()); err != nil {
		t.Errorf("a grant and a right inside their bounds: %v", err)
	}
}

// A grant addition may name what the changer and the target's dispatcher
// pass on without holding; past both lists it is refused, the refusal
// naming what the share may pass on.
func TestCheckBounds_AGrantAdditionCountsWhatTheSharesPassOn(t *testing.T) {
	none := []Authority{}
	b := ChangeBounds{
		Ceiling: []Authority{MergePR, CloseIssue, CutRelease}, CeilingSource: LayerWorkspace,
		LevelCeiling: Autonomous, LevelCeilingSource: LayerBuiltIn,
		Changer:         &ShareBound{Held: none, PassOn: []Authority{MergePR}, Level: Autonomous, Who: "the carrier"},
		Dispatcher:      ShareBound{Held: none, PassOn: []Authority{MergePR}, Level: Autonomous, Who: "the dispatcher"},
		RightDispatcher: ShareBound{Held: none, Level: Autonomous, Who: "the dispatcher"},
	}
	if err := CheckBounds([]Authority{MergePR}, nil, nil, b); err != nil {
		t.Errorf("an addition the carrier passes on was refused: %v", err)
	}
	var be *BoundError
	err := CheckBounds([]Authority{CloseIssue}, nil, nil, b)
	if !errors.As(err, &be) || be.Bound != BoundChanger || !strings.Contains(be.Detail, "the carrier holds (none) or may pass on (merge-pr)") {
		t.Errorf("err = %v, want past-changer naming what the carrier may pass on", err)
	}
	b.Changer.PassOn = nil
	err = CheckBounds([]Authority{MergePR}, nil, nil, b)
	if !errors.As(err, &be) || be.Bound != BoundChanger || !strings.Contains(be.Detail, "authority merge-pr is past what the carrier holds (none)") {
		t.Errorf("err = %v, want past-changer for a changer without the right", err)
	}
	b.Changer = nil
	if err := CheckBounds([]Authority{MergePR}, nil, nil, b); err != nil {
		t.Errorf("a person's addition of what the dispatcher passes on was refused: %v", err)
	}
}

// An addition is recorded with the source a dispatch would give it: a
// pass-on source for what the dispatchers only pass on or hold only through
// one, dispatch otherwise.
func TestApply_RecordsAnAdditionWithItsPassOnSource(t *testing.T) {
	share := ShareBound{Held: []Authority{CloseIssue, CutRelease}, Derived: []Authority{CutRelease}, PassOn: []Authority{MergePR}}
	sources := AdditionSources([]Authority{MergePR, CloseIssue, CutRelease}, share)
	if want := map[Authority]Source{MergePR: SourcePassOnDispatcher, CutRelease: SourcePassOnLineage}; !reflect.DeepEqual(sources, want) {
		t.Errorf("AdditionSources = %v, want %v", sources, want)
	}
	if got := AdditionSources([]Authority{CloseIssue}, share); got != nil {
		t.Errorf("AdditionSources for a held authority = %v, want none", got)
	}
	rec := emptyCarrier()
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{MergePR, CloseIssue, CutRelease}, AddSources: sources}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	want := []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourcePassOnDispatcher}},
		{Authority: CloseIssue, Sources: []Source{SourceDispatch}},
		{Authority: CutRelease, Sources: []Source{SourcePassOnLineage}},
	}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant = %+v, want %+v", rec.Grant, want)
	}
}

// A share may hold an authority it may also pass on. A refusal names it once,
// as held.
func TestHoldsTextNamesAnAuthorityHeldAndPassedOnOnce(t *testing.T) {
	s := ShareBound{Held: []Authority{MergePR}, PassOn: []Authority{MergePR}}
	if got, want := s.holdsText(), "holds (merge-pr)"; got != want {
		t.Errorf("holdsText() = %q, want %q", got, want)
	}
	s.PassOn = append(s.PassOn, CloseIssue)
	if got, want := s.holdsText(), "holds (merge-pr) or may pass on (close-issue)"; got != want {
		t.Errorf("holdsText() = %q, want %q", got, want)
	}
}
