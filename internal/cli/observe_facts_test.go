package cli

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

func TestFactsFromDocumentMapsEachField(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		doc  clidoc.SessionFacts
		want observe.SessionFacts
	}{
		{
			name: "auto, no hold, no activity",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch},
				Activity: clidoc.Activity{State: clidoc.ActivityNone},
			},
			want: observe.SessionFacts{
				Mode:                     observe.Fact[string]{Value: "auto", OK: true},
				Wait:                     observe.Fact[bool]{OK: true},
				LastPersonActivity:       observe.Fact[time.Time]{OK: true},
				LastUnattributedActivity: observe.Fact[time.Time]{OK: true},
			},
		},
		{
			name: "mode not recorded reads interactive, a hold, activity at a time",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "interactive", SetBy: clidoc.ModeSetByNotRecorded, Reason: sessionlist.ModeNotRecordedReason},
				Wait:     &clidoc.HeldForPerson{Reason: "asked", SetAt: at.Format(time.RFC3339)},
				Activity: clidoc.Activity{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)},
			},
			want: observe.SessionFacts{
				Mode:                     observe.Fact[string]{Value: "interactive", OK: true},
				Wait:                     observe.Fact[bool]{Value: true, OK: true},
				LastPersonActivity:       observe.Fact[time.Time]{Value: at, OK: true},
				LastUnattributedActivity: observe.Fact[time.Time]{OK: true},
			},
		},
		{
			name: "every fact unreadable",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Unreadable: true},
				Wait:     &clidoc.HeldForPerson{Unreadable: true},
				Activity: clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonNoTranscript, UnattributedReason: clidoc.ActivityReasonNoTranscript},
			},
			want: observe.SessionFacts{},
		},
		{
			name: "an ambiguous claim is unreadable activity",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch},
				Activity: clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim, UnattributedReason: clidoc.ActivityReasonAmbiguousClaim},
			},
			want: observe.SessionFacts{
				Mode: observe.Fact[string]{Value: "auto", OK: true},
				Wait: observe.Fact[bool]{OK: true},
			},
		},
		{
			name: "an unattributed turn at a time",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch},
				Activity: clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: at.Format(time.RFC3339)},
			},
			want: observe.SessionFacts{
				Mode:                     observe.Fact[string]{Value: "auto", OK: true},
				Wait:                     observe.Fact[bool]{OK: true},
				LastPersonActivity:       observe.Fact[time.Time]{OK: true},
				LastUnattributedActivity: observe.Fact[time.Time]{Value: at, OK: true},
			},
		},
		{
			name: "an unattributed reason is an unreadable fact beside a readable person fact",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch},
				Activity: clidoc.Activity{State: clidoc.ActivityAt, At: at.Format(time.RFC3339), UnattributedReason: clidoc.ActivityReasonBeyondRead},
			},
			want: observe.SessionFacts{
				Mode:               observe.Fact[string]{Value: "auto", OK: true},
				Wait:               observe.Fact[bool]{OK: true},
				LastPersonActivity: observe.Fact[time.Time]{Value: at, OK: true},
			},
		},
		{
			name: "an unattributed time that doesn't parse is unreadable",
			doc: clidoc.SessionFacts{
				Mode:     clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch},
				Activity: clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: "yesterday"},
			},
			want: observe.SessionFacts{
				Mode:               observe.Fact[string]{Value: "auto", OK: true},
				Wait:               observe.Fact[bool]{OK: true},
				LastPersonActivity: observe.Fact[time.Time]{OK: true},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := factsFromDocument(c.doc)
			if got.Mode != c.want.Mode || got.Wait != c.want.Wait ||
				got.LastPersonActivity.OK != c.want.LastPersonActivity.OK ||
				!got.LastPersonActivity.Value.Equal(c.want.LastPersonActivity.Value) ||
				got.LastUnattributedActivity.OK != c.want.LastUnattributedActivity.OK ||
				!got.LastUnattributedActivity.Value.Equal(c.want.LastUnattributedActivity.Value) {
				t.Fatalf("factsFromDocument = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestObserverFactsOfAnUnknownSessionAreUnreadable(t *testing.T) {
	root := t.TempDir()
	got := observerFacts(observe.Marker{SessionID: "0b5e0b5e-0000-4000-8000-000000000001", WorkspaceRoot: root}, time.Now())
	if got.Mode.OK || got.Wait.OK || got.LastPersonActivity.OK || got.LastUnattributedActivity.OK {
		t.Fatalf("facts of a session no record names = %+v", got)
	}
}
