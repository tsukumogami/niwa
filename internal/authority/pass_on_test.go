package authority

import (
	"reflect"
	"strings"
	"testing"
)

func TestPassOnMemberRoundTrip(t *testing.T) {
	// A record without the right is written without the member.
	b, err := goldenRecord().MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "pass_on") {
		t.Errorf("a record without the right writes pass_on:\n%s", b)
	}
	if got := mustParse(t, b).PassOn; got != nil {
		t.Errorf("a record without the member reads PassOn %v, want nil", got)
	}

	rec := goldenRecord()
	rec.PassOn = []PassOnEntry{{Authority: MergePR, Since: "2026-12-16T21:04:00Z"}}
	b, err = rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"pass_on": [`) {
		t.Errorf("the right isn't written:\n%s", b)
	}
	if got := mustParse(t, b); !reflect.DeepEqual(got, rec) {
		t.Errorf("round trip =\n%+v\nwant\n%+v", got, rec)
	}

	// A right taken away is written as an empty member, not dropped.
	rec.PassOn = []PassOnEntry{}
	b, _ = rec.MarshalJSON()
	if !strings.Contains(string(b), `"pass_on": []`) {
		t.Errorf("an emptied right isn't written as []:\n%s", b)
	}
	if got := mustParse(t, b).PassOn; got == nil || len(got) != 0 {
		t.Errorf("an emptied right reads %v, want an empty non-nil list", got)
	}
}

func TestPassOnMemberReadsLeniently(t *testing.T) {
	for _, tc := range []struct {
		name   string
		member any
		want   []PassOnEntry
	}{
		{"not an array", "merge-pr", []PassOnEntry{}},
		{"entries kept in R3 order, bad ones dropped", []any{
			map[string]any{"authority": "cut-release", "since": "t2"},
			map[string]any{"authority": "deploy-prod", "since": "t3"},
			"merge-pr",
			map[string]any{"authority": "close-issue"},
			map[string]any{"authority": "merge-pr", "since": "t1"},
			map[string]any{"authority": "merge-pr", "since": "t9"},
		}, []PassOnEntry{{MergePR, "t1"}, {CutRelease, "t2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustParse(t, doc(t, map[string]any{"pass_on": tc.member})).PassOn
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("PassOn = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPassOnSourcesAreKnown(t *testing.T) {
	b := doc(t, map[string]any{"grant": grantJSON(
		[]string{"merge-pr", "pass-on:dispatcher"},
		[]string{"close-issue", "pass-on:lineage"},
	)})
	rec := mustParse(t, b)
	want := []GrantEntry{entry(MergePR, SourcePassOnDispatcher), entry(CloseIssue, SourcePassOnLineage)}
	if !reflect.DeepEqual(rec.Grant, want) || len(rec.UnknownGrant) != 0 {
		t.Errorf("Grant = %v, UnknownGrant = %v; want %v and none", rec.Grant, rec.UnknownGrant, want)
	}
}

func TestCurrentGrantPassOnSources(t *testing.T) {
	all := []Authority{MergePR, CloseIssue, CutRelease}
	p := currentTestPolicy(all)
	rec := Record{Grant: []GrantEntry{
		entry(MergePR, SourcePassOnDispatcher),
		entry(CloseIssue, SourcePassOnLineage),
		entry(CutRelease, SourceDispatch),
	}}
	for _, tc := range []struct {
		name   string
		policy Policy
		cap    *DispatcherCap
		want   []GrantEntry
	}{
		{"no dispatcher holds no passed entry", p, nil,
			[]GrantEntry{entry(CutRelease, SourceDispatch)}},
		{"a dispatcher that passes merge-pr on and holds the rest", p,
			&DispatcherCap{Held: []Authority{CloseIssue, CutRelease}, PassOn: []Authority{MergePR}},
			[]GrantEntry{entry(MergePR, SourcePassOnDispatcher), entry(CloseIssue, SourcePassOnLineage), entry(CutRelease, SourceDispatch)}},
		{"a dispatcher holding merge-pr doesn't confirm pass-on:dispatcher", p,
			&DispatcherCap{Held: []Authority{MergePR}},
			[]GrantEntry{}},
		{"a dispatcher passing close-issue on doesn't confirm pass-on:lineage", p,
			&DispatcherCap{PassOn: []Authority{CloseIssue, CutRelease}},
			[]GrantEntry{}},
		{"the ceiling still bounds a passed entry", currentTestPolicy([]Authority{CutRelease}),
			&DispatcherCap{Held: []Authority{CutRelease}, PassOn: []Authority{MergePR}},
			[]GrantEntry{entry(CutRelease, SourceDispatch)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CurrentGrant(tc.policy, rec, tc.cap); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("CurrentGrant =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

func TestRecordedHeldLeavesPassedEntriesOut(t *testing.T) {
	rec := Record{Grant: []GrantEntry{
		entry(MergePR, SourcePassOnDispatcher),
		entry(CloseIssue, SourcePassOnLineage),
		entry(CutRelease, SourceDispatch),
	}}
	if got := RecordedHeld(Policy{}, rec); !reflect.DeepEqual(got, []Authority{CutRelease}) {
		t.Errorf("RecordedHeld = %v, want [cut-release]", got)
	}
	if got := DerivedAuthorities(rec.Grant); !reflect.DeepEqual(got, []Authority{MergePR, CloseIssue}) {
		t.Errorf("DerivedAuthorities = %v, want [merge-pr close-issue]", got)
	}
}

func TestCapByDispatcherMarksPassedEntries(t *testing.T) {
	resolved := Record{Grant: []GrantEntry{
		entry(MergePR, SourceDispatch),
		entry(CloseIssue, SourceDispatch),
		entry(CutRelease, SourceDispatch),
	}}
	level := Autonomous
	cap := &DispatcherCap{
		DispatchID: testParentID, Level: &level, MayDispatch: true,
		Held: []Authority{CloseIssue, CutRelease}, Derived: []Authority{CloseIssue}, PassOn: []Authority{MergePR},
	}
	got, err := CapByDispatcher(resolved, Request{}, cap)
	if err != nil {
		t.Fatalf("CapByDispatcher: %v", err)
	}
	want := []GrantEntry{
		entry(MergePR, SourcePassOnDispatcher),
		entry(CloseIssue, SourcePassOnLineage),
		entry(CutRelease, SourceDispatch),
	}
	if !reflect.DeepEqual(got.Grant, want) {
		t.Errorf("Grant = %v, want %v", got.Grant, want)
	}
	if !reflect.DeepEqual(resolved.Grant[0], entry(MergePR, SourceDispatch)) {
		t.Error("CapByDispatcher changed the resolved record it was given")
	}

	// An authority in neither Held nor PassOn is still refused.
	cap.PassOn = nil
	if _, err := CapByDispatcher(resolved, Request{}, cap); err == nil || !strings.Contains(err.Error(), "authority merge-pr (requested by --grant) is wider than the dispatcher's grant") {
		t.Errorf("err = %v, want the wider-than-dispatcher refusal for merge-pr", err)
	}
}

func TestCombineShares(t *testing.T) {
	holds := DispatcherCap{Held: []Authority{MergePR, CloseIssue}, Derived: []Authority{CloseIssue}}
	passes := DispatcherCap{Held: []Authority{CloseIssue}, PassOn: []Authority{MergePR, CutRelease}}
	held, passOn, derived := CombineShares(holds, passes)
	if !reflect.DeepEqual(held, []Authority{CloseIssue}) || !reflect.DeepEqual(passOn, []Authority{MergePR}) || !reflect.DeepEqual(derived, []Authority{CloseIssue}) {
		t.Errorf("CombineShares = held %v, passOn %v, derived %v; want [close-issue], [merge-pr], [close-issue]", held, passOn, derived)
	}
}

// Two dispatchers' shares keep a right to pass on beside a holding: a child
// whose grant came through the right loses it only when the right or one
// dispatcher's allowance goes, never because a dispatcher came to hold the
// authority too.
func TestCombineSharesKeepsARightBesideAHolding(t *testing.T) {
	merge := []Authority{MergePR}
	for _, tc := range []struct {
		name         string
		a, b         DispatcherCap
		held, passOn []Authority
	}{
		{"both hold it, one may pass it on", DispatcherCap{Held: merge, PassOn: merge}, DispatcherCap{Held: merge}, merge, merge},
		{"both hold it, neither may pass it on", DispatcherCap{Held: merge}, DispatcherCap{Held: merge}, merge, nil},
		{"one holds it, the other only passes it on", DispatcherCap{Held: merge}, DispatcherCap{PassOn: merge}, []Authority{}, merge},
		{"one holds it and may pass it on, the other has neither", DispatcherCap{Held: merge, PassOn: merge}, DispatcherCap{}, []Authority{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, pair := range [][2]DispatcherCap{{tc.a, tc.b}, {tc.b, tc.a}} {
				held, passOn, _ := CombineShares(pair[0], pair[1])
				if !reflect.DeepEqual(held, tc.held) || !reflect.DeepEqual(passOn, tc.passOn) {
					t.Errorf("CombineShares = held %v, passes on %v; want %v and %v", held, passOn, tc.held, tc.passOn)
				}
			}
		})
	}
}
