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
	mapping    *BindMapping
	mappingErr error
	record     *Record
	recordErr  error
	// instanceOnly models a dispatch an older niwa made: the record exists
	// only in the instance copy, with no copy at the workspace root.
	instanceOnly bool
	pending      *BindPending
	lineage      map[string]BindLineage
	running      bool
	recordsMatch bool
	resumed      string
	policyErr    error
	grantCalls   int
	// ceiling and ceilingLayer are the live effective level NoRecordLevel
	// reports; an empty layer reports the built-in autonomous.
	ceiling      Level
	ceilingLayer Layer
	levelDirs    []string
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

// RootRecord answers with the same record Record does, as a dispatch writes
// both copies, unless instanceOnly says there is no root copy. It ignores the
// dispatch asked for, so a record naming another dispatch models a root copy
// whose content names another dispatch than the one it is kept under.
func (f *fakeBindReader) RootRecord(string, string) (Record, bool, error) {
	if f.instanceOnly {
		return Record{}, false, nil
	}
	return f.Record("")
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

func (f *fakeBindReader) NoRecordLevel(dir string) (Level, Layer, error) {
	f.levelDirs = append(f.levelDirs, dir)
	if f.ceilingLayer == "" {
		return Autonomous, LayerBuiltIn, f.policyErr
	}
	return f.ceiling, f.ceilingLayer, f.policyErr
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
		{"watch mapping", &fakeBindReader{mapping: &BindMapping{FromWatch: true, NamesInstance: true}, record: bindRecord(bindDispatchA)},
			StateNotDispatched, "", ReasonWatchMapping},
		{"watch mapping for another instance", &fakeBindReader{mapping: &BindMapping{FromWatch: true}},
			StateNotDispatched, "", ReasonWatchMapping},
		{"other instance", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA)},
			StateNotDispatched, "", ReasonOtherInstance},
		{"mapping, record missing", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}},
			StateRecordUnusable, "", ReasonRecordMissing},
		{"mapping, record malformed", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, recordErr: errors.New("bad")},
			StateRecordUnusable, "", ReasonRecordMalformed},
		{"mapping, other dispatch", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchB}, record: bindRecord(bindDispatchA)},
			StateRecordUnusable, "", ReasonRecordOtherDispatch},
		{"mapping, instance copy only", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, record: bindRecord(bindDispatchA), instanceOnly: true},
			StateRecordUnusable, "", ReasonRootCopyMissing},
		{"mapping, instance copy only of another dispatch", &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchB}, record: bindRecord(bindDispatchA), instanceOnly: true},
			StateRecordUnusable, "", ReasonRecordMissing},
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

// boundReader is a reader binding bindSessionA through its dispatch mapping
// to a record at level from source holding grants, with the live effective
// level ceiling from layer.
func boundReader(level Level, source Layer, ceiling Level, layer Layer, grants ...Authority) *fakeBindReader {
	rec := &Record{Schema: SchemaV1, Present: true, DispatchID: bindDispatchA, Level: level, LevelSource: source, Grant: []GrantEntry{}}
	for _, a := range grants {
		rec.Grant = append(rec.Grant, GrantEntry{Authority: a, Sources: []Source{SourceDispatch}})
	}
	return &fakeBindReader{mapping: &BindMapping{FromDispatch: true, NamesInstance: true, DispatchID: bindDispatchA}, record: rec,
		ceiling: ceiling, ceilingLayer: layer}
}

// TestBindNarrowsToTheLiveLevel: a bound session answers at the stricter of
// its record's level and the live effective level ceiling, which names the
// narrowing layer; a ceiling no stricter than the record changes nothing.
func TestBindNarrowsToTheLiveLevel(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		r                    *fakeBindReader
		level, source        string
		decider, pointSource string
	}{
		{"machine strict over autonomous", boundReader(Autonomous, LayerWorkspace, Strict, LayerMachine, MergePR), "strict", "machine", "person", "machine"},
		{"overlay strict over supervised", boundReader(Supervised, LayerFlag, Strict, LayerOverlay, MergePR), "strict", "overlay", "person", "overlay"},
		{"workspace supervised over autonomous", boundReader(Autonomous, LayerFlag, Supervised, LayerWorkspace, MergePR), "supervised", "workspace", "dispatcher", "workspace"},
		{"equal level keeps the record", boundReader(Strict, LayerFlag, Strict, LayerMachine, MergePR), "strict", "flag", "person", "flag"},
		{"a wider ceiling keeps the record", boundReader(Supervised, LayerWorkspace, Autonomous, LayerMachine, MergePR), "supervised", "workspace", "dispatcher", "workspace"},
		{"no level anywhere keeps the record", boundReader(Autonomous, LayerFlag, Autonomous, "", MergePR), "autonomous", "flag", "session", "flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Bind(bindSessionA, bindInst, []string{"merge-pr"}, tc.r)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Level != tc.level || doc.LevelSource != tc.source {
				t.Errorf("a lowered configured level does not reach the running session: level %s from %s, want %s from %s", doc.Level, doc.LevelSource, tc.level, tc.source)
			}
			if len(doc.Points) != 1 || doc.Points[0].Decider != tc.decider || doc.Points[0].Source != tc.pointSource {
				t.Errorf("a lowered configured level does not reach the running session: points %+v, want decider %s from %s", doc.Points, tc.decider, tc.pointSource)
			}
			if len(tc.r.levelDirs) != 1 || tc.r.levelDirs[0] != bindInst.WorkspaceRoot {
				t.Errorf("live level read from %v, want once from the workspace root the grant is read from", tc.r.levelDirs)
			}
		})
	}
}

// TestBindNarrowingKeepsTheNotHeldSource: a point named after a grant the
// session lacks keeps its holds/needs source under a narrowed level.
func TestBindNarrowingKeepsTheNotHeldSource(t *testing.T) {
	r := boundReader(Autonomous, LayerWorkspace, Strict, LayerMachine, MergePR, CloseIssue)
	doc, err := Bind(bindSessionA, bindInst, []string{"release", "cut-release", "merge-pr"}, r)
	if err != nil {
		t.Fatal(err)
	}
	want := []CheckPoint{
		{Point: "release", Decider: "person", AuthorExclusion: "on", Source: "holds merge-pr,close-issue; needs cut-release"},
		{Point: "cut-release", Decider: "person", AuthorExclusion: "on", Source: "holds merge-pr,close-issue; needs cut-release"},
		{Point: "merge-pr", Decider: "person", AuthorExclusion: "on", Source: "machine"},
	}
	if len(doc.Points) != len(want) {
		t.Fatalf("points = %+v", doc.Points)
	}
	for i := range want {
		if doc.Points[i] != want[i] {
			t.Errorf("a lowered configured level does not reach the running session: point %d = %+v, want %+v", i, doc.Points[i], want[i])
		}
	}
}

// TestBindNeverWidensTheRecord: for every record level against every live
// level, the reported level is never wider than the record's and no point's
// decider widens.
func TestBindNeverWidensTheRecord(t *testing.T) {
	rank := map[string]int{"session": 0, "dispatcher": 1, "person": 2}
	points := []string{"merge-pr", "close-issue", "teardown", "observe-unstick"}
	for _, recLevel := range []Level{Autonomous, Supervised, Strict} {
		base, err := Bind(bindSessionA, bindInst, points, boundReader(recLevel, LayerFlag, Autonomous, "", MergePR, CloseIssue))
		if err != nil {
			t.Fatal(err)
		}
		for _, live := range []Level{Autonomous, Supervised, Strict} {
			doc, err := Bind(bindSessionA, bindInst, points, boundReader(recLevel, LayerFlag, live, LayerMachine, MergePR, CloseIssue))
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ParseLevel(doc.Level)
			if err != nil {
				t.Fatal(err)
			}
			got := *parsed
			if got < recLevel || got != Narrower(recLevel, live) {
				t.Errorf("record %s, machine %s: level %s, want %s", recLevel, live, doc.Level, Narrower(recLevel, live))
			}
			for i, p := range doc.Points {
				if rank[p.Decider] < rank[base.Points[i].Decider] {
					t.Errorf("record %s, machine %s: %s widened from %s to %s", recLevel, live, p.Point, base.Points[i].Decider, p.Decider)
				}
			}
		}
	}
}
