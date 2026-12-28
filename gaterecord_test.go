package niwa

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// gateRecordOnlyInDocument lists the members of a stored entry that no
// exported field has, each with the reason.
var gateRecordOnlyInDocument = map[string]string{
	"v": "the entry's version; Kind names an entry of a later one",
}

// recordSteps records an answer that s holds nothing, and then a merge that
// passed because it held merge-pr.
func recordSteps(t *testing.T, s fixturews.Session) {
	t.Helper()
	dir := gaterecord.Dir(enginebase.HomeDir())
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, e := range []gaterecord.Entry{
		{Time: at, Session: s.ID, Dispatch: s.DispatchID, Instance: s.Instance, Kind: gaterecord.KindAnswer, State: AuthorityBound, Level: "autonomous"},
		{Time: at.Add(time.Minute), Session: s.ID, Dispatch: s.DispatchID, Instance: s.Instance, Kind: gaterecord.KindStep, Verdict: "none", State: AuthorityBound, Level: "autonomous",
			Steps: []gaterecord.Step{{Operation: "pr-merge", Verdict: "none", Needs: []gaterecord.Need{{Authority: "merge-pr", Held: true}}, Reason: "holds merge-pr"}}},
	} {
		must(t, gaterecord.Append(dir, e))
	}
}

// recorded is ReadGateRecord's document for the session id.
func recorded(ctx context.Context, id string) (string, error) {
	r, err := ReadGateRecord(ctx, id)
	if err != nil {
		if r != nil {
			err = fmt.Errorf("a record came with the error %v", err)
		}
		return "", err
	}
	var doc strings.Builder
	err = r.WriteJSON(&doc)
	return doc.String(), err
}

// Every member of a stored entry has an exported field or is listed as
// document only.
func TestEveryGateRecordMemberIsProjectedOrListed(t *testing.T) {
	n := 0
	var e gaterecord.Entry
	fill(reflect.ValueOf(&e).Elem(), &n)
	fields := func() string { return fmt.Sprintf("%+v", projectGateEntry(gaterecord.Read{Entry: e})) }
	before := fields()
	seen := map[string]bool{}
	leaves(reflect.ValueOf(&e).Elem(), "", func(name string, v reflect.Value) {
		seen[name] = true
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		switch {
		case v.Kind() == reflect.Bool:
			v.SetBool(!v.Bool())
		case name == "failure":
			v.SetString(gaterecord.FailureBind) // the field stands for this word alone
		default:
			fill(v, &n)
		}
		projected := fields() != before
		v.Set(old)
		if reason := gateRecordOnlyInDocument[name]; projected == (reason != "") {
			t.Errorf("the entry's member %s: has an exported field is %t, and the reason it has none is %q", name, projected, reason)
		}
	})
	for name := range gateRecordOnlyInDocument {
		if !seen[name] {
			t.Errorf("gateRecordOnlyInDocument's entry %s names nothing in an entry", name)
		}
	}
	if got := projectGateEntry(gaterecord.Read{Disagrees: []string{GateDisagreesLevel}}); !slices.Equal(got.Disagrees, []string{"level"}) {
		t.Errorf("Disagrees = %q", got.Disagrees)
	}
}

// The library's words are the ones the record holds.
func TestGateRecordWords(t *testing.T) {
	for got, want := range map[string]string{
		GateStep: gaterecord.KindStep, GateAnswer: gaterecord.KindAnswer, GateAnswerUnknown: gaterecord.StateUnknown,
		GateDisagreesState: gaterecord.DisagreesState, GateDisagreesLevel: gaterecord.DisagreesLevel, GateDisagreesAuthority: gaterecord.DisagreesAuthority,
	} {
		if got != want {
			t.Errorf("the library's %q is %q in the record", got, want)
		}
	}
}

func TestReadGateRecord(t *testing.T) {
	w := inside(t)
	s := w.Running
	r, err := ReadGateRecord(t.Context(), s.ID)
	if err != nil || len(r.Entries) != 0 || r.Unread != 0 || !slices.Equal(r.Sessions, []string{s.ID}) {
		t.Fatalf("with no record: %+v, %v", r, err)
	}
	recordSteps(t, s)
	r, err = ReadGateRecord(t.Context(), s.ID)
	must(t, err)
	if len(r.Entries) != 2 {
		t.Fatalf("got %+v", r.Entries)
	}
	a, step := r.Entries[0], r.Entries[1]
	if a.Kind != GateAnswer || a.State != AuthorityBound || a.SessionID != s.ID || a.DispatchID != s.DispatchID || a.Instance != s.Instance || len(a.Held) != 0 {
		t.Errorf("the answer is %+v", a)
	}
	want := []GuardedStep{{Operation: "pr-merge", Verdict: "none", Needs: []NeededAuthority{{"merge-pr", true}}, Reason: "holds merge-pr"}}
	if step.Kind != GateStep || step.Verdict != "none" || !reflect.DeepEqual(step.Steps, want) || !slices.Equal(step.Disagrees, []string{GateDisagreesAuthority}) {
		t.Errorf("the step is %+v", step)
	}
	// Changing a field doesn't change the document.
	doc, err := recorded(t.Context(), s.ID)
	must(t, err)
	r.Entries[1].Steps[0].Operation, r.Sessions[0] = "changed", "changed"
	var after strings.Builder
	must(t, r.WriteJSON(&after))
	if after.String() != doc {
		t.Errorf("the document is\n%s\nafter a change to a field, and was\n%s", after.String(), doc)
	}
}

func TestReadGateRecordRefusals(t *testing.T) {
	w := inside(t)
	for _, id := range []string{"", "session", strings.ToUpper("abcdefab-0000-4000-8000-000000000001"), w.Running.ID + "\n", "../" + w.Running.ID} {
		if _, err := recorded(t.Context(), id); reasonOf(err) != "session-id-invalid" {
			t.Errorf("the id %q: got %v, want the reason session-id-invalid", id, err)
		}
	}
	recordSteps(t, w.Running)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := recorded(ctx, w.Running.ID); err == nil || ctx.Err() == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("an ended context gave %v", err)
	}
	file := filepath.Join(gaterecord.Dir(enginebase.HomeDir()), w.Running.ID+".jsonl")
	must(t, os.Chmod(file, 0))
	if _, err := recorded(t.Context(), w.Running.ID); reasonOf(err) != "failed" {
		t.Errorf("a record that can't be read gave %v, want the reason failed", err)
	}
}

// Text a program put into the record comes back cleaned in a field.
func TestGateRecordTextIsCleaned(t *testing.T) {
	w := inside(t)
	e := gaterecord.Entry{Time: time.Now(), Session: w.Running.ID, Kind: gaterecord.KindStep, ReasonCode: escape + "a " + token,
		Steps: []gaterecord.Step{{Operation: escape + "op", Reason: escape + "a " + token}}}
	must(t, gaterecord.Append(gaterecord.Dir(enginebase.HomeDir()), e))
	r, err := ReadGateRecord(t.Context(), w.Running.ID)
	must(t, err)
	got := fmt.Sprintf("%+v", r.Entries)
	if strings.Contains(got, token) || strings.Contains(got, "\x1b") || strings.Count(got, "[redacted]") != 2 {
		t.Errorf("the entry came back as %s", got)
	}
}
