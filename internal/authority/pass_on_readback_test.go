package authority

import (
	"strings"
	"testing"
	"time"
)

// A bound answer given the live passable set writes it as pass_on and marks
// the point naming it, leaving its decider and source as a session without
// the right reads them.
func TestCheckDocSetPassOnMarksThePointAndKeepsItsAnswer(t *testing.T) {
	rec := emptyCarrier()
	rec.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-16T00:00:00Z"}}
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, []string{"merge-pr", "close-issue"})
	want := d.Points[0]
	d.SetPassOn([]Authority{MergePR})
	if d.PassOn == nil || strings.Join(*d.PassOn, ",") != "merge-pr" {
		t.Errorf("pass_on = %v", d.PassOn)
	}
	if !d.Points[0].MayPassOn || d.Points[1].MayPassOn {
		t.Errorf("points = %+v, want only merge-pr marked", d.Points)
	}
	got := d.Points[0]
	got.MayPassOn = false
	if got != want {
		t.Errorf("the merge-pr point moved: %+v, want %+v", d.Points[0], want)
	}
	b, err := d.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`"pass_on": [`, `"may_pass_on": true`} {
		if !strings.Contains(string(b), w) {
			t.Errorf("the document lacks %s:\n%s", w, b)
		}
	}
	if !strings.Contains(d.Text(), "point merge-pr: may pass merge-pr on to the sessions it dispatches, and doesn't hold it\n") {
		t.Errorf("text:\n%s", d.Text())
	}
}

// A record carrying a pass_on member whose right doesn't count reads as an
// empty pass_on with no point marked; a record with no member and nothing
// passable is written exactly as before.
func TestCheckDocSetPassOnWithNothingPassable(t *testing.T) {
	rec := emptyCarrier()
	rec.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-16T00:00:00Z"}}
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, []string{"merge-pr"})
	d.SetPassOn(nil)
	if d.PassOn == nil || len(*d.PassOn) != 0 || d.Points[0].MayPassOn {
		t.Errorf("pass_on = %v, points %+v, want an empty set and no mark", d.PassOn, d.Points)
	}

	plain := CheckBound(BindingMapping, emptyCarrier(), nil, LaunchPermission{}, []string{"merge-pr"})
	want, _ := plain.MarshalJSON()
	wantText := plain.Text()
	plain.SetPassOn(nil)
	got, _ := plain.MarshalJSON()
	if string(got) != string(want) || plain.Text() != wantText {
		t.Errorf("a session with no right reads differently:\n%s\nwant\n%s", got, want)
	}
}

// A session that holds an authority and may pass it on too isn't told it
// doesn't hold it.
func TestCheckDocPassOnLineForAHeldAuthority(t *testing.T) {
	rec := emptyCarrier()
	rec.Grant = []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch}}}
	d := CheckBound(BindingMapping, rec, nil, LaunchPermission{}, []string{"merge-pr"})
	d.SetPassOn([]Authority{MergePR})
	if text := d.Text(); !strings.Contains(text, "point merge-pr: may pass merge-pr on to the sessions it dispatches\n") {
		t.Errorf("text:\n%s", text)
	}
}

func TestShowJSONCarriesMayPassOnOnlyWithARight(t *testing.T) {
	plain := emptyCarrier()
	want, _ := plain.MarshalJSON()
	if got, _ := plain.ShowJSON(nil); string(got) != string(want) {
		t.Errorf("a record with no right reads differently:\n%s", got)
	}
	carrier := emptyCarrier()
	carrier.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-16T00:00:00Z"}}
	got, _ := carrier.ShowJSON(nil)
	if !strings.Contains(string(got), `"may_pass_on": []`) {
		t.Errorf("a right that doesn't count isn't an empty may_pass_on:\n%s", got)
	}
	got, _ = carrier.ShowJSON([]Authority{MergePR})
	if !strings.Contains(string(got), "\"may_pass_on\": [\n    \"merge-pr\"\n  ]") {
		t.Errorf("may_pass_on lacks merge-pr:\n%s", got)
	}
	if stored, _ := carrier.MarshalJSON(); strings.Contains(string(stored), "may_pass_on") {
		t.Errorf("the stored record carries may_pass_on:\n%s", stored)
	}
}

func TestRecordTextPrintsHeldNowWithoutAChange(t *testing.T) {
	rec := emptyCarrier()
	if strings.Contains(rec.Text(""), "held now") {
		t.Error("an empty held printed a line")
	}
	if !strings.Contains(rec.Text("none"), "\nheld now: none\n") {
		t.Errorf("text:\n%s", rec.Text("none"))
	}
	if MayPassOnText(nil) != "" || MayPassOnText([]Authority{MergePR, CloseIssue}) != "May pass on: merge-pr, close-issue\n" {
		t.Errorf("MayPassOnText = %q", MayPassOnText([]Authority{MergePR, CloseIssue}))
	}
}

// The notice that ends a change giving or taking away the right names the
// whole passable set after it, or says it is empty; a notice with no such
// change has no line for it.
func TestNoticeNamesThePassableSet(t *testing.T) {
	rec := emptyCarrier()
	if _, err := Apply(&rec, ChangeRequest{AddPassOn: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	const line = "May pass on now, to the sessions you dispatch, without holding: "
	if n := Notice(rec, nil, []Authority{MergePR, CloseIssue}); !strings.Contains(n, "\n"+line+"merge-pr, close-issue\n") {
		t.Errorf("notice:\n%s", n)
	}
	if n := Notice(rec, nil, nil); !strings.Contains(n, "\n"+line+"none\n") {
		t.Errorf("notice:\n%s", n)
	}

	plain := emptyCarrier()
	if _, err := Apply(&plain, ChangeRequest{Add: []Authority{MergePR}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if n := Notice(plain, []Authority{MergePR}, []Authority{CloseIssue}); strings.Contains(n, "May pass on") {
		t.Errorf("a notice with no pass-on change names the set:\n%s", n)
	}
}
