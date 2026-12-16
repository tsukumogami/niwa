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
	n := Notice(rec, nil)
	for _, want := range []string{"gave the right to pass on merge-pr", "took away the right to pass on merge-pr", "Authorities held now: none"} {
		if !strings.Contains(n, want) {
			t.Errorf("the notice lacks %q:\n%s", want, n)
		}
	}
}
