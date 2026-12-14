package authority

import (
	"errors"
	"testing"
)

const (
	bindSessionA  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	bindDispatchA = "11111111-1111-4111-8111-111111111111"
	bindDispatchB = "22222222-2222-4222-8222-222222222222"
)

// fakeBindReader answers Bind's reads from fields.
type fakeBindReader struct {
	mapping      *BindMapping
	mappingErr   error
	record       *Record
	recordErr    error
	pending      *BindPending
	lineage      map[string]BindLineage
	running      bool
	recordsMatch bool
	resumed      string
	policyErr    error
	grantCalls   int
}

func (f *fakeBindReader) SessionMapping(_, _, _ string) (BindMapping, bool, error) {
	if f.mappingErr != nil {
		return BindMapping{}, true, f.mappingErr
	}
	if f.mapping == nil {
		return BindMapping{}, false, nil
	}
	return *f.mapping, true, nil
}

func (f *fakeBindReader) Record(string) (Record, bool, error) {
	if f.recordErr != nil {
		return Record{}, true, f.recordErr
	}
	if f.record == nil {
		return Record{}, false, nil
	}
	return *f.record, true, nil
}

func (f *fakeBindReader) CapturePending(string) (BindPending, bool) {
	if f.pending == nil {
		return BindPending{}, false
	}
	return *f.pending, true
}

func (f *fakeBindReader) Lineage(_, id string) (BindLineage, bool) {
	e, ok := f.lineage[id]
	return e, ok
}

func (f *fakeBindReader) ScanLineage(_ string, match func(BindLineage) bool) (string, bool) {
	for id, e := range f.lineage {
		if match(e) {
			return id, true
		}
	}
	return "", false
}

func (f *fakeBindReader) CaptureRunning(BindPending) bool { return f.running }

func (f *fakeBindReader) RecordsMatch(string, Instance, BindPending) bool { return f.recordsMatch }

func (f *fakeBindReader) ResumedDispatch(string, Instance) (string, bool) {
	return f.resumed, f.resumed != ""
}

func (f *fakeBindReader) NoRecordLevel(string) (Level, Layer, error) {
	return Autonomous, LayerBuiltIn, f.policyErr
}

func (f *fakeBindReader) Grant(_ string, rec Record) ([]GrantEntry, error) {
	f.grantCalls++
	return rec.Grant, f.policyErr
}

func (f *fakeBindReader) LaunchPermission(string, string) LaunchPermission { return LaunchPermission{} }

func (f *fakeBindReader) Parent(string, Record) *CheckParent { return nil }

func bindRecord(dispatchID string) *Record {
	return &Record{Schema: SchemaV1, Present: true, DispatchID: dispatchID, Level: Autonomous, LevelSource: LayerWorkspace,
		Grant: []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch}}}}
}

var bindInst = Instance{WorkspaceRoot: "/ws", Path: "/ws/ws-1"}

func TestBindEvidenceOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		r       *fakeBindReader
		state   CheckState
		binding Binding
		reason  string
	}{
		{"dispatch mapping", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA)},
			StateBound, BindingMapping, ""},
		{"hook mapping", &fakeBindReader{mapping: &BindMapping{NamesInstance: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA)},
			StateNotDispatched, "", ReasonHookMapping},
		{"other instance", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA)},
			StateNotDispatched, "", ReasonOtherInstance},
		{"mapping, record missing", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}},
			StateRecordUnusable, "", ReasonRecordMissing},
		{"mapping, record malformed", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, recordErr: errors.New("bad")},
			StateRecordUnusable, "", ReasonRecordMalformed},
		{"mapping, other dispatch", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchB}, record: bindRecord(bindDispatchA)},
			StateRecordUnusable, "", ReasonRecordOtherDispatch},
		{"lineage", &fakeBindReader{record: bindRecord(bindDispatchA), lineage: map[string]BindLineage{bindDispatchA: {Instance: "ws-1", SessionID: bindSessionA}}},
			StateBound, BindingLineage, ""},
		{"lineage for another instance", &fakeBindReader{record: bindRecord(bindDispatchA), lineage: map[string]BindLineage{bindDispatchA: {Instance: "ws-2", SessionID: bindSessionA}}},
			StateNotDispatched, "", ReasonNoMapping},
		{"records while pending", &fakeBindReader{record: bindRecord(bindDispatchA), pending: &BindPending{DispatchID: bindDispatchA}, running: true, recordsMatch: true},
			StateBound, BindingRecords, ""},
		{"records with the capture gone", &fakeBindReader{record: bindRecord(bindDispatchA), pending: &BindPending{DispatchID: bindDispatchA}, recordsMatch: true},
			StateNotDispatched, "", ReasonNoMapping},
		{"records after the lineage names a session", &fakeBindReader{record: bindRecord(bindDispatchA), pending: &BindPending{DispatchID: bindDispatchA}, running: true, recordsMatch: true,
			lineage: map[string]BindLineage{bindDispatchA: {Instance: "ws-1", SessionID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc"}}},
			StateNotDispatched, "", ReasonNoMapping},
		{"resumed", &fakeBindReader{record: bindRecord(bindDispatchA), resumed: bindDispatchA},
			StateBound, BindingResumed, ""},
		{"nothing", &fakeBindReader{record: bindRecord(bindDispatchA)},
			StateNotDispatched, "", ReasonNoMapping},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Bind(bindSessionA, bindInst, nil, tc.r)
			if err != nil {
				t.Fatal(err)
			}
			if doc.State != tc.state || doc.Binding != tc.binding || doc.Reason != tc.reason {
				t.Errorf("state %q binding %q reason %q, want %q %q %q", doc.State, doc.Binding, doc.Reason, tc.state, tc.binding, tc.reason)
			}
			if doc.Session == nil || doc.Session.SessionID != bindSessionA || doc.Session.Instance != "ws-1" {
				t.Errorf("session = %+v", doc.Session)
			}
		})
	}
}

func TestBindErrorsClaimNoState(t *testing.T) {
	var mu *MappingUnreadableError
	_, err := Bind(bindSessionA, bindInst, nil, &fakeBindReader{mappingErr: errors.New("denied")})
	if !errors.As(err, &mu) || err.Error() != "the session mapping for --session "+bindSessionA+" can't be read" {
		t.Errorf("unreadable mapping: err = %v", err)
	}
	r := &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA), policyErr: errors.New("no policy")}
	if _, err := Bind(bindSessionA, bindInst, nil, r); err == nil || r.grantCalls != 1 {
		t.Errorf("bound with no policy: err = %v, grant reads %d", err, r.grantCalls)
	}
	// A not-dispatched session reads the policy only for points.
	r = &fakeBindReader{policyErr: errors.New("no policy")}
	if _, err := Bind(bindSessionA, bindInst, nil, r); err != nil {
		t.Errorf("not dispatched, no points: %v", err)
	}
	if _, err := Bind(bindSessionA, bindInst, []string{"merge-pr"}, r); err == nil {
		t.Error("not dispatched with a point and no policy answered")
	}
}

// TestBindDispatchedPointsSkipsNotDispatched: BindDispatchedPoints answers
// no point for a not-dispatched session, so a policy that can't load doesn't
// fail it, through every not-dispatched route; a dispatched session still
// gets its points, and a bound one still fails on that policy.
func TestBindDispatchedPointsSkipsNotDispatched(t *testing.T) {
	points := []string{"merge-pr"}
	noPolicy := errors.New("no policy")
	for _, tc := range []struct {
		name string
		r    *fakeBindReader
	}{
		{"no mapping", &fakeBindReader{policyErr: noPolicy}},
		{"hook mapping", &fakeBindReader{mapping: &BindMapping{NamesInstance: true, DispatchID: bindDispatchA}, policyErr: noPolicy}},
		{"other instance", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, DispatchID: bindDispatchA}, policyErr: noPolicy}},
	} {
		doc, err := BindDispatchedPoints(bindSessionA, bindInst, points, tc.r)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if doc.State != StateNotDispatched || len(doc.Points) != 0 || doc.Session == nil {
			t.Errorf("%s: doc = %+v, want not-dispatched with no points", tc.name, doc)
		}
		if _, err := Bind(bindSessionA, bindInst, points, tc.r); err == nil {
			t.Errorf("%s: Bind answered a point with no policy", tc.name)
		}
	}
	r := &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}}
	doc, err := BindDispatchedPoints(bindSessionA, bindInst, points, r)
	if err != nil || doc.State != StateRecordUnusable || len(doc.Points) != 1 {
		t.Errorf("record missing: doc = %+v err %v, want record-unusable with its point", doc, err)
	}
	r = &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA), policyErr: noPolicy}
	if _, err := BindDispatchedPoints(bindSessionA, bindInst, points, r); err == nil {
		t.Error("bound with no policy answered")
	}
}

func TestBindNotDispatchedPointsNarrowToTheRecord(t *testing.T) {
	r := &fakeBindReader{recordErr: errors.New("bad")}
	doc, err := Bind(bindSessionA, bindInst, []string{"merge-pr"}, r)
	if err != nil {
		t.Fatal(err)
	}
	if doc.State != StateNotDispatched || len(doc.Points) != 1 || doc.Points[0].Decider != "person" {
		t.Errorf("doc = %+v, want a not-dispatched answer settled by person", doc)
	}
}
