package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests here are about a session the observer watches whose id changed.
// Claude Code goes on with it under retaskResumedSID while niwa's records
// still name resumeTestSessionID, or niwa resume brought it back under
// retaskResumedSID and niwa's records name that. Both come from the retask
// fixture, whose job entry holds the first id and names the second.

// continuedMarker is the marker of the fixture's session once the watcher has
// moved it to the id Claude Code continued it under.
func continuedMarker(rf *retaskFixture) observe.Marker {
	return observe.Marker{
		SessionID: retaskResumedSID, RecordedID: resumeTestSessionID, PreviousID: resumeTestSessionID,
		DispatchID: resumeTestDispatchID, WorkspaceRoot: rf.root, Instance: rf.instancePath(),
	}
}

// resumedByNiwa turns the fixture into a session niwa resume brought back
// under retaskResumedSID: its launch record, its mapping and a fresh job entry
// all name that id. What Claude Code writes into a fresh entry after such a
// resume is assumed here, not measured.
func (rf *retaskFixture) resumedByNiwa(t *testing.T) {
	t.Helper()
	rf.launchRecordNames(t, retaskResumedSID)
	m := rf.mapping
	m.SessionID = retaskResumedSID
	if err := workspace.WriteSessionMapping(rf.root, m); err != nil {
		t.Fatal(err)
	}
	rf.editJobState(t, func(doc map[string]any) {
		doc["sessionId"] = retaskResumedSID
		delete(doc, "resumeSessionId")
	})
}

// removeMapping removes the session mapping of id.
func removeMapping(t *testing.T, rf *retaskFixture, id string) {
	t.Helper()
	if err := os.Remove(filepath.Join(workspace.SessionsDir(rf.root), id+".json")); err != nil {
		t.Fatal(err)
	}
}

// launchRecordNames rewrites the launch record to name id.
func (rf *retaskFixture) launchRecordNames(t *testing.T, id string) {
	t.Helper()
	rec := rf.rec
	rec.SessionID = id
	if err := workspace.WriteLaunchRecord(rf.root, rec); err != nil {
		t.Fatal(err)
	}
}

// secondJobEntry adds a job entry like the worker's, with edit applied.
func (rf *retaskFixture) secondJobEntry(t *testing.T, edit func(map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(rf.jobStatePath())
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	if err := rf.stub.WriteJobState("0ddba115", doc); err != nil {
		t.Fatal(err)
	}
}

// TestObserverCurrentID reads both ids of a watched session, and calls them
// certain only when every record they come from is there, can be read and ties
// them to the session's instance. retask's own lookup, which answers with the
// recorded id where the tie fails, goes on answering as it did.
func TestObserverCurrentID(t *testing.T) {
	const first, second, third = resumeTestSessionID, retaskResumedSID, "44444444-4444-4444-8444-444444444444"
	launchRecord := func(rf *retaskFixture) string {
		return filepath.Join(workspace.LaunchDir(rf.root), resumeTestDispatchID+".json")
	}
	remap := func(edit func(*workspace.SessionMapping)) func(*testing.T, *retaskFixture) {
		return func(t *testing.T, rf *retaskFixture) {
			m := rf.mapping
			edit(&m)
			writeRawMapping(t, rf.root, first, m)
		}
	}
	movedMapping := func(edit func(*workspace.SessionMapping)) func(*testing.T, *retaskFixture) {
		return func(t *testing.T, rf *retaskFixture) {
			m := rf.mapping
			m.SessionID = second
			edit(&m)
			writeRawMapping(t, rf.root, second, m)
			removeMapping(t, rf, first)
		}
	}
	job := func(edit func(rf *retaskFixture, doc map[string]any)) func(*testing.T, *retaskFixture) {
		return func(t *testing.T, rf *retaskFixture) {
			rf.editJobState(t, func(doc map[string]any) { edit(rf, doc) })
		}
	}
	for _, tc := range []struct {
		name   string
		setup  func(*testing.T, *retaskFixture)
		marker func(*observe.Marker)
		want   observe.CurrentIDs
	}{
		{"continued", nil, nil, observe.CurrentIDs{Running: second, Recorded: first, Certain: true}},
		{"continued, and already moved", nil, func(m *observe.Marker) { m.SessionID, m.RecordedID = second, first },
			observe.CurrentIDs{Running: second, Recorded: first, Certain: true}},
		// Assumed: nobody has seen what the entry holds after a second one.
		{"continued a second time", job(func(_ *retaskFixture, doc map[string]any) { doc["resumeSessionId"] = third }),
			func(m *observe.Marker) { m.SessionID, m.RecordedID = second, first },
			observe.CurrentIDs{Running: third, Recorded: first, Certain: true}},
		{"never continued", job(func(_ *retaskFixture, doc map[string]any) { delete(doc, "resumeSessionId") }), nil,
			observe.CurrentIDs{Running: first, Recorded: first, Certain: true}},
		{"resumed by niwa", func(t *testing.T, rf *retaskFixture) { rf.resumedByNiwa(t) }, nil,
			observe.CurrentIDs{Running: second, Recorded: second, Certain: true}},
		{"the launch record names the new id, and no mapping is left", func(t *testing.T, rf *retaskFixture) {
			rf.launchRecordNames(t, second)
			removeMapping(t, rf, first)
		}, nil, observe.CurrentIDs{Recorded: second}},
		// niwa resume writes the mapping first, so the mapping is the newer one.
		{"the launch record names an id the mapping doesn't", func(t *testing.T, rf *retaskFixture) { rf.launchRecordNames(t, second) }, nil,
			observe.CurrentIDs{}},
		{"a marker under the new id, and the old launch record", movedMapping(func(*workspace.SessionMapping) {}),
			func(m *observe.Marker) { m.SessionID = second }, observe.CurrentIDs{}},
		{"only the mapping moved, and a launch record that doesn't parse", func(t *testing.T, rf *retaskFixture) {
			movedMapping(func(*workspace.SessionMapping) {})(t, rf)
			writeTestFile(t, launchRecord(rf), "{")
		}, nil, observe.CurrentIDs{Recorded: second}},
		{"niwa resume has written only the mapping", movedMapping(func(*workspace.SessionMapping) {}), nil,
			observe.CurrentIDs{Recorded: second}},
		{"the only mapping left is another dispatch's", movedMapping(func(m *workspace.SessionMapping) { m.DispatchID = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3" }), nil,
			observe.CurrentIDs{}},
		{"the only mapping left is of another instance", movedMapping(func(m *workspace.SessionMapping) { m.InstancePath = filepath.Dir(m.InstancePath) }), nil,
			observe.CurrentIDs{}},
		{"two mappings of the dispatch are left", func(t *testing.T, rf *retaskFixture) {
			movedMapping(func(*workspace.SessionMapping) {})(t, rf)
			m := rf.mapping
			m.SessionID = third
			writeRawMapping(t, rf.root, third, m)
		}, nil, observe.CurrentIDs{}},
		{"neither the marker nor the only mapping left names a dispatch", movedMapping(func(m *workspace.SessionMapping) { m.DispatchID = "" }),
			func(m *observe.Marker) { m.DispatchID = "" }, observe.CurrentIDs{}},
		{"no launch record", func(t *testing.T, rf *retaskFixture) {
			if err := os.Remove(launchRecord(rf)); err != nil {
				t.Fatal(err)
			}
		}, nil, observe.CurrentIDs{Running: second, Recorded: first, Certain: true}},
		{"a marker with no dispatch id of its own", nil, func(m *observe.Marker) { m.DispatchID = fillInDispatchID },
			observe.CurrentIDs{Running: second, Recorded: first, Certain: true}},
		{"a launch record that doesn't parse", func(t *testing.T, rf *retaskFixture) { writeTestFile(t, launchRecord(rf), "{") }, nil,
			observe.CurrentIDs{}},
		{"no mapping", func(t *testing.T, rf *retaskFixture) {
			if err := os.Remove(filepath.Join(workspace.SessionsDir(rf.root), first+".json")); err != nil {
				t.Fatal(err)
			}
		}, nil, observe.CurrentIDs{}},
		{"a mapping dispatch didn't write", remap(func(m *workspace.SessionMapping) { m.Origin = "" }), nil, observe.CurrentIDs{}},
		{"a mapping of another instance", remap(func(m *workspace.SessionMapping) { m.InstancePath = filepath.Dir(m.InstancePath) }), nil,
			observe.CurrentIDs{}},
		{"no job entry", func(t *testing.T, rf *retaskFixture) {
			if err := os.Remove(rf.jobStatePath()); err != nil {
				t.Fatal(err)
			}
		}, nil, observe.CurrentIDs{Recorded: first}},
		{"a job entry that doesn't parse", func(t *testing.T, rf *retaskFixture) { writeTestFile(t, rf.jobStatePath(), "{") }, nil,
			observe.CurrentIDs{Recorded: first}},
		{"a job entry of another instance", job(func(rf *retaskFixture, doc map[string]any) { doc["cwd"] = rf.root }), nil,
			observe.CurrentIDs{Running: second, Recorded: first}},
		{"a second id that isn't one", job(func(_ *retaskFixture, doc map[string]any) { doc["resumeSessionId"] = "../x" }), nil,
			observe.CurrentIDs{Recorded: first}},
		{"two entries that name different second ids", func(t *testing.T, rf *retaskFixture) {
			rf.secondJobEntry(t, func(doc map[string]any) { doc["resumeSessionId"] = third })
		}, nil, observe.CurrentIDs{Recorded: first}},
		{"two entries that name the second id", func(t *testing.T, rf *retaskFixture) {
			rf.secondJobEntry(t, func(doc map[string]any) { doc["sessionId"] = third })
		}, nil, observe.CurrentIDs{Running: second, Recorded: first}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			if tc.setup != nil {
				tc.setup(t, rf)
			}
			m := unstickMarker(rf)
			m.DispatchID = resumeTestDispatchID
			if tc.marker != nil {
				tc.marker(&m)
			}
			got := observerCurrentID(rf.home)(m)
			if got != tc.want {
				t.Errorf("observerCurrentID = %+v, want %+v", got, tc.want)
			}
			if got.Recorded == "" {
				return
			}
			want := got.Recorded
			if got.Certain {
				want = got.Running
			}
			if id := removalpass.ResumedRunningID(got.Recorded, rf.instancePath(), rf.root); id != want {
				t.Errorf("ResumedRunningID = %s, want %s", id, want)
			}
		})
	}
}

// TestObserverOwnDispatchID gives a marker with no dispatch id of its own the
// one its session's mapping holds, and only when that mapping is dispatch's
// and names the marker's session and instance.
func TestObserverOwnDispatchID(t *testing.T) {
	const other = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
	for name, c := range map[string]struct {
		mapping func(*workspace.SessionMapping)
		marker  func(*observe.Marker)
		want    string
	}{
		"filled in":                         {want: resumeTestDispatchID},
		"filled in, and continued since":    {marker: func(m *observe.Marker) { m.SessionID, m.RecordedID = retaskResumedSID, resumeTestSessionID }, want: resumeTestDispatchID},
		"a valid id already":                {marker: func(m *observe.Marker) { m.DispatchID = other }},
		"a mapping with no dispatch id":     {mapping: func(m *workspace.SessionMapping) { m.DispatchID = "" }},
		"a mapping with one that isn't one": {mapping: func(m *workspace.SessionMapping) { m.DispatchID = "d-0001" }},
		"a mapping dispatch didn't write":   {mapping: func(m *workspace.SessionMapping) { m.Origin = "" }},
		"a mapping of another instance":     {mapping: func(m *workspace.SessionMapping) { m.InstancePath = filepath.Dir(m.InstancePath) }},
		"a mapping of another session":      {mapping: func(m *workspace.SessionMapping) { m.SessionID = retaskResumedSID }},
		"no mapping":                        {marker: func(m *observe.Marker) { m.SessionID = retaskResumedSID }},
		"another workspace":                 {marker: func(m *observe.Marker) { m.WorkspaceRoot = filepath.Dir(m.WorkspaceRoot) }},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			if c.mapping != nil {
				mapping := rf.mapping
				c.mapping(&mapping)
				writeRawMapping(t, rf.root, resumeTestSessionID, mapping)
			}
			m := unstickMarker(rf)
			m.DispatchID = fillInDispatchID
			if c.marker != nil {
				c.marker(&m)
			}
			if got := observerOwnDispatchID(m); got != c.want {
				t.Errorf("observerOwnDispatchID = %q, want %q", got, c.want)
			}
		})
	}
}

// TestAMarkerWithNoDispatchIDFollowsNiwaResume starts the observer on a marker
// an earlier niwa filled in without a dispatch id, and brings its session back
// under a new id with niwa resume. The start gives the marker the id its
// mapping holds, so the session is watched on under the new id with its count.
// A marker whose mapping can't give one stays byte for byte as it was, and its
// session is recorded gone, as the guide says.
func TestAMarkerWithNoDispatchIDFollowsNiwaResume(t *testing.T) {
	const first, second = resumeTestSessionID, retaskResumedSID
	for name, c := range map[string]struct {
		mapping func(*workspace.SessionMapping)
		follows bool
	}{
		"the mapping holds it":               {func(*workspace.SessionMapping) {}, true},
		"the mapping holds none":             {func(m *workspace.SessionMapping) { m.DispatchID = "" }, false},
		"the mapping names another instance": {func(m *workspace.SessionMapping) { m.InstancePath = filepath.Dir(m.InstancePath) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			mapping := rf.mapping
			c.mapping(&mapping)
			writeRawMapping(t, rf.root, first, mapping)
			if err := hostdir.EnsureObserverTree(rf.home); err != nil {
				t.Fatal(err)
			}
			dir := hostdir.ObserverWatchedDir(rf.home)
			marker := unstickMarker(rf)
			marker.DispatchID, marker.DispatchedAt = fillInDispatchID, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			if err := observe.WriteMarker(dir, marker); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, first+".json")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			firstPassSessions(t, rf.home, &fillInReader{listing: listed(first)})
			want := marker
			if c.follows {
				want.DispatchID = resumeTestDispatchID
			} else if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
				t.Fatalf("the marker was rewritten:\n%s\n%s (%v)", before, after, err)
			}
			if ms, bad := observe.ReadMarkers(dir); len(bad) != 0 || len(ms) != 1 || ms[0] != want {
				t.Fatalf("markers after the start = %+v (bad %v), want %+v", ms, bad, want)
			}

			now := time.Now().UTC()
			if err := observe.WriteUnstickState(rf.home, first, observe.UnstickState{Attempts: 2, LastAttempt: now, Updated: now}); err != nil {
				t.Fatal(err)
			}
			rf.resumedByNiwa(t)
			if err := os.Remove(filepath.Join(workspace.SessionsDir(rf.root), first+".json")); err != nil {
				t.Fatal(err)
			}
			cfg := observerConfig(rf.home, "", &strings.Builder{})
			cfg.Reader = &fillInReader{listing: listed(second)}
			cfg.Trees = func(_ context.Context, queries []observe.TreeQuery) map[string]observe.TreeReading {
				out := map[string]observe.TreeReading{}
				for _, q := range queries {
					out[q.Session] = observe.TreeReading{Tree: observe.TreeQuiet, Liveness: observe.LivenessGone, Process: observe.ProcessGone}
				}
				return out
			}
			if err := observe.NewWatcher(cfg, "v").Pass(context.Background()); err != nil {
				t.Fatal(err)
			}

			got := readingsOf(t, rf.home)
			if !c.follows {
				if got[first].Class != observe.ClassGone {
					t.Fatalf("the old id reads %+v, want gone", got[first])
				}
				return
			}
			if got[first].Class == observe.ClassGone || got[second].Class != observe.ClassWorking || got[second].PreviousSession != first {
				t.Fatalf("readings = %+v, want the session working under its new id and never gone", got)
			}
			if st, err := observe.ReadUnstickState(rf.home, second); err != nil || st.Attempts != 2 {
				t.Errorf("kept state = %+v (%v), want its two attempts", st, err)
			}
		})
	}
}

// TestAResumeWithARecordMissing brings a watched session back under a new id
// with niwa resume, and spoils what the watcher follows it by: the new id's job
// entry alone, or with niwa's launch record, which resume writes last, still on
// the old id or not parsing, or with no mapping under the new one. No process is seen
// in the instance. The lookup and removal's verdict are the real ones. The
// session is never called gone while something is left of it under the new id,
// and it moves with its count once everything can be read.
func TestAResumeWithARecordMissing(t *testing.T) {
	const first, second = resumeTestSessionID, retaskResumedSID
	badEntry := func(t *testing.T, rf *retaskFixture, entry string) { writeTestFile(t, entry, "{") }
	noEntry := func(t *testing.T, rf *retaskFixture, entry string) {
		if err := os.Remove(entry); err != nil {
			t.Fatal(err)
		}
	}
	// An entry that reads and is live keeps removal from calling the instance's
	// session gone, so the halves of a resume matter only without one.
	oldRecord := func(t *testing.T, rf *retaskFixture, entry string) {
		badEntry(t, rf, entry)
		rf.launchRecordNames(t, first)
	}
	badRecord := func(t *testing.T, rf *retaskFixture, entry string) {
		badEntry(t, rf, entry)
		writeTestFile(t, filepath.Join(workspace.LaunchDir(rf.root), resumeTestDispatchID+".json"), "{")
	}
	noMapping := func(t *testing.T, rf *retaskFixture, entry string) {
		badEntry(t, rf, entry)
		removeMapping(t, rf, second)
	}
	for name, c := range map[string]struct {
		spoil   func(t *testing.T, rf *retaskFixture, entry string)
		listing runner.Listing
		want    observe.Class
	}{
		"an entry that doesn't parse, listed":      {badEntry, listed(second), observe.ClassCantTell},
		"an entry that doesn't parse, not listed":  {badEntry, runner.Listing{}, observe.ClassCantTell},
		"no entry, listed":                         {noEntry, listed(second), observe.ClassCantTell},
		"no entry, not listed":                     {noEntry, runner.Listing{}, observe.ClassGone},
		"the old launch record, listed":            {oldRecord, listed(second), observe.ClassCantTell},
		"the old launch record, not listed":        {oldRecord, runner.Listing{}, observe.ClassCantTell},
		"no mapping, listed":                       {noMapping, listed(second), observe.ClassCantTell},
		"no mapping, not listed":                   {noMapping, runner.Listing{}, observe.ClassCantTell},
		"no launch record that parses, listed":     {badRecord, listed(second), observe.ClassCantTell},
		"no launch record that parses, not listed": {badRecord, runner.Listing{}, observe.ClassCantTell},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			if err := hostdir.EnsureObserverTree(rf.home); err != nil {
				t.Fatal(err)
			}
			countListings(t, func() *removal.Listing { return &removal.Listing{} })
			dir := hostdir.ObserverWatchedDir(rf.home)
			m := unstickMarker(rf)
			m.DispatchID, m.DispatchedAt = resumeTestDispatchID, time.Now().UTC()
			if err := observe.WriteMarker(dir, m); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			if err := observe.WriteUnstickState(rf.home, first, observe.UnstickState{Attempts: 2, LastAttempt: now, Updated: now}); err != nil {
				t.Fatal(err)
			}

			rf.resumedByNiwa(t)
			removeMapping(t, rf, first)
			// The runner files the new job under the new id's short id.
			good, err := os.ReadFile(rf.jobStatePath())
			if err != nil {
				t.Fatal(err)
			}
			jobs := jobsDirFor(rf.home)
			if err := os.Rename(filepath.Join(jobs, retaskTestShort), filepath.Join(jobs, second[:8])); err != nil {
				t.Fatal(err)
			}
			entry := filepath.Join(jobs, second[:8], filepath.Base(rf.jobStatePath()))
			c.spoil(t, rf, entry)

			cfg := observerConfig(rf.home, "", &strings.Builder{})
			reader := &fillInReader{listing: c.listing}
			cfg.Reader = reader
			w := observe.NewWatcher(cfg, "v")
			pass := func() map[string]observe.SessionLine {
				t.Helper()
				if err := w.Pass(context.Background()); err != nil {
					t.Fatal(err)
				}
				return readingsOf(t, rf.home)
			}
			got := pass()
			if len(got) != 1 || got[first].Class != c.want {
				t.Fatalf("readings = %+v, want the old id alone, %s", got, c.want)
			}
			if c.want == observe.ClassGone {
				if ms, bad := observe.ReadMarkers(dir); len(ms)+len(bad) != 0 {
					t.Fatalf("markers = %v (bad %v), want none left to keep the watcher running", ms, bad)
				}
				return
			}

			writeTestFile(t, entry, string(good))
			rf.launchRecordNames(t, second)
			mapping := rf.mapping
			mapping.SessionID = second
			writeRawMapping(t, rf.root, second, mapping)
			reader.listing = listed(second)
			got = pass()
			if got[second].Class != observe.ClassWorking || got[second].PreviousSession != first {
				t.Fatalf("readings = %+v, want the session working under its new id", got)
			}
			if st, err := observe.ReadUnstickState(rf.home, second); err != nil || st.Attempts != 2 {
				t.Errorf("kept state = %+v (%v), want its two attempts", st, err)
			}
		})
	}
}

// TestAMarkerUnderTheNewIDOutlivesAnOldLaunchRecord has niwa resume move the
// mapping and fail to rewrite the launch record, and the session watched under
// its new id. Removal has to be asked about that one, whose job entry is still
// there, not about the old id the launch record gives.
func TestAMarkerUnderTheNewIDOutlivesAnOldLaunchRecord(t *testing.T) {
	const first, second = resumeTestSessionID, retaskResumedSID
	rf := newRetaskFixture(t, nil)
	if err := hostdir.EnsureObserverTree(rf.home); err != nil {
		t.Fatal(err)
	}
	countListings(t, func() *removal.Listing { return &removal.Listing{} })
	rf.resumedByNiwa(t)
	removeMapping(t, rf, first)
	rf.launchRecordNames(t, first)
	jobs := jobsDirFor(rf.home)
	if err := os.Rename(filepath.Join(jobs, retaskTestShort), filepath.Join(jobs, second[:8])); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(jobs, second[:8], filepath.Base(rf.jobStatePath())), "{")
	m := unstickMarker(rf)
	m.SessionID, m.DispatchID, m.DispatchedAt = second, resumeTestDispatchID, time.Now().UTC()
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(rf.home), m); err != nil {
		t.Fatal(err)
	}
	cfg := observerConfig(rf.home, "", &strings.Builder{})
	cfg.Reader = &fillInReader{}
	if err := observe.NewWatcher(cfg, "v").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readingsOf(t, rf.home); len(got) != 1 || got[second].Class != observe.ClassCantTell {
		t.Fatalf("readings = %+v, want the new id alone, can't tell", got)
	}
}

// TestTheCurrentIDIsReadWhereTheJobStatesAre gives the watcher a jobs
// directory that isn't under the account's home, by its own home and by Claude
// Code's variable. The account's home holds an entry that names a third id. The
// watcher reads the directory it was given and nothing else, for the stop note
// as for the id, and the lookup every other command uses reads the account's
// home alone.
func TestTheCurrentIDIsReadWhereTheJobStatesAre(t *testing.T) {
	const third = "44444444-4444-4444-8444-444444444444"
	for _, byVariable := range []bool{false, true} {
		t.Run(fmt.Sprintf("by variable %v", byVariable), func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			m := unstickMarker(rf)
			m.DispatchID = resumeTestDispatchID
			data, err := os.ReadFile(rf.jobStatePath())
			if err != nil {
				t.Fatal(err)
			}
			given := t.TempDir()
			job := filepath.Base(filepath.Dir(rf.jobStatePath()))
			writeTestFile(t, filepath.Join(given, ".claude", "jobs", job, "state.json"), string(data))
			rf.editJobState(t, func(doc map[string]any) { doc["resumeSessionId"] = third })

			home := given
			if byVariable {
				home = rf.home
				t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(given, ".claude"))
			} else {
				t.Setenv("CLAUDE_CONFIG_DIR", "")
			}
			prev := enginebase.HomeDir
			t.Cleanup(func() { enginebase.HomeDir = prev })
			enginebase.HomeDir = func() string { return home }
			want := observe.CurrentIDs{Running: retaskResumedSID, Recorded: resumeTestSessionID, Certain: true}
			if got := observerCurrentID(home)(m); got != want {
				t.Errorf("CurrentID = %+v, want %+v", got, want)
			}
			if got := observerView(m).running(); got != retaskResumedSID {
				t.Errorf("the stop note is read for %s, want %s", got, retaskResumedSID)
			}
			filled, errs := fillInWorkspace(context.Background(), home, rf.root, map[string]bool{retaskResumedSID: true, third: true})
			if len(errs) != 0 || len(filled) != 1 || filled[0].SessionID != retaskResumedSID {
				t.Errorf("filled in %+v, %v, want one marker under %s", filled, errs, retaskResumedSID)
			}
			if id := removalpass.ResumedRunningID(resumeTestSessionID, rf.instancePath(), rf.root); id != third {
				t.Errorf("ResumedRunningID = %s, want the account's %s", id, third)
			}
		})
	}
}

// TestTheObserverIsGivenTheCurrentID wires the read into the watcher.
func TestTheObserverIsGivenTheCurrentID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	cfg := observerConfig(rf.home, "", &strings.Builder{})
	if cfg.CurrentID == nil {
		t.Fatal("the watcher can't follow a session whose id changes")
	}
	m := unstickMarker(rf)
	m.DispatchID = resumeTestDispatchID
	if got := cfg.CurrentID(m); got != (observe.CurrentIDs{Running: retaskResumedSID, Recorded: resumeTestSessionID, Certain: true}) {
		t.Errorf("CurrentID = %+v", got)
	}
}

// TestAContinuedSessionsRecordsAreReadUnderTheRecordedID keeps the session's
// mode, wait record, launch record, stop note and wake record where niwa has
// them, under the first id, and reads each one through the moved marker. Every
// one of them reads otherwise under the running id, which has none.
func TestAContinuedSessionsRecordsAreReadUnderTheRecordedID(t *testing.T) {
	owned := writePlugin(t, map[string]string{pluginHooksDefault: bunkiStyleHooks})
	setup := resumedRetaskSetup(t)
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		setup(rf, s)
		s.Record.DispatchMode, s.Mapping.DispatchMode = "auto", "auto"
		s.Record.Environment = &workspace.LaunchEnvironment{PluginDirs: []string{owned}}
	})
	if _, err := workspace.WriteHold(rf.root, resumeTestSessionID, "needs a decision"); err != nil {
		t.Fatal(err)
	}
	m, now := continuedMarker(rf), time.Now()
	for name, facts := range map[string]func(observe.Marker, time.Time) observe.SessionFacts{
		"a dialog": observerFacts, "a stop": observerBringBackFacts(newTranscriptMemory()),
	} {
		got := facts(m, now)
		if got.Mode != (observe.Fact[string]{Value: "auto", OK: true}) {
			t.Errorf("%s: mode = %+v, want auto", name, got.Mode)
		}
		if got.Wait != (observe.Fact[bool]{Value: true, OK: true}) {
			t.Errorf("%s: wait = %+v, want one", name, got.Wait)
		}
	}
	if own, _ := modeOwnFacts(m, now); own.Value != "auto" || own.Unreadable {
		t.Errorf("the mode command is given %+v, want auto", own)
	}
	if got := observerPromptOwner(m); got != observe.PromptOwnerOther {
		t.Errorf("prompt owner = %v, want another", got)
	}

	r := wake.Record{SessionID: resumeTestSessionID, Instance: rf.instancePath(), WaitID: "w-1", State: wake.StateHeld, Reason: wakeReasonStoppedOnPurpose}
	if err := wake.WriteRecord(rf.home, wake.HeldInstanceLock(r.Instance), r); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
	writeTestFile(t, p, labelledTurn(at.Add(-time.Hour), "human"))
	rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: at})
	facts := observerStopFacts(rf.home, nil)
	got := facts(m, time.Now())
	if want := (observe.WakeFact{Known: true, Found: true, State: wake.StateHeld, Reason: wakeReasonStoppedOnPurpose}); got.WakeRecord != want {
		t.Errorf("wake record = %+v, want %+v", got.WakeRecord, want)
	}
	if got.StopNote.Kind != observe.NoteStanding {
		t.Errorf("stop note = %v, want a standing stop", got.StopNote.Kind)
	}
	// Whether it still stands is read from the transcript the session writes.
	appendFile(t, p, labelledTurn(at.Add(time.Second), "human"))
	if got := facts(m, time.Now()).StopNote.Kind; got != observe.NoteNone {
		t.Errorf("after a person's turn under the running id: %v, want none", got)
	}
	// The marker holds both ids, so this needs no job entry.
	if err := os.Remove(rf.jobStatePath()); err != nil {
		t.Fatal(err)
	}
	if got := facts(m, time.Now()).StopNote.Kind; got != observe.NoteNone {
		t.Errorf("the same with no job entry: %v, want none", got)
	}
}

// TestTheTranscriptIsFoundUnderTheRunningID gives the pass the transcript the
// session writes now, also when it only has the project folder of its job.
func TestTheTranscriptIsFoundUnderTheRunningID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	cfg := observerConfig(rf.home, "", &strings.Builder{})
	want := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
	if got := cfg.Transcript(continuedMarker(rf)); got != want {
		t.Errorf("transcript = %s, want %s", got, want)
	}

	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(rf.instancePath(), "wt")
	rf.editJobState(t, func(doc map[string]any) { doc["cwd"] = dir })
	want = sessionattach.TranscriptPath(rf.home, dir, retaskResumedSID)
	writeTestFile(t, want, fmt.Sprintf("{\"cwd\":%q}\n", dir))
	if got := cfg.Transcript(continuedMarker(rf)); got != want {
		t.Errorf("transcript in the folder the job names = %s, want %s", got, want)
	}
}

// TestAContinuedSessionsActivityIsReadFromBothTranscripts takes the later of
// what the two transcripts show. The first id's says nothing when it's
// missing, and leaves the activity untold when it's there and can't be read.
func TestAContinuedSessionsActivityIsReadFromBothTranscripts(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	prompt := labelledTurn(ago(5*time.Hour), "human")
	typed := func(d time.Duration) string { return labelledTurn(ago(d), "human") }
	at := func(d time.Duration) observe.Fact[time.Time] { return observe.Fact[time.Time]{Value: ago(d), OK: true} }
	none, cantTell := observe.Fact[time.Time]{OK: true}, observe.Fact[time.Time]{}
	ledger := func(id string, d time.Duration) func(*testing.T, *retaskFixture) {
		return func(t *testing.T, rf *retaskFixture) {
			ledgerEntry(t, rf.root, id, workspace.LedgerKindRetask, ago(d).Add(-2*time.Second))
		}
	}
	const missing, unreadable, elsewhere = "missing", "unreadable", "elsewhere"
	for _, tc := range []struct {
		name          string
		first, second string
		setup         func(*testing.T, *retaskFixture)
		want          observe.Fact[time.Time]
	}{
		{"nobody since the dispatch", prompt, "{}\n", nil, none},
		{"typed right before the change", prompt + typed(20*time.Minute), "{}\n", nil, at(20 * time.Minute)},
		{"typed after it, as the first turn there", prompt, typed(10 * time.Minute), nil, at(10 * time.Minute)},
		{"typed before and after", prompt + typed(20*time.Minute), typed(10 * time.Minute), nil, at(10 * time.Minute)},
		{"a copied turn older than the last one before", prompt + typed(20*time.Minute), typed(3 * time.Hour), nil, at(20 * time.Minute)},
		{"the first is missing", missing, typed(10 * time.Minute), nil, at(10 * time.Minute)},
		{"the first is missing, nobody typed", missing, "{}\n", nil, none},
		{"the first can't be read", unreadable, typed(10 * time.Minute), nil, cantTell},
		{"the first is there, but isn't this instance's", elsewhere, typed(10 * time.Minute), nil, cantTell},
		{"the second is missing", prompt + typed(20*time.Minute), missing, nil, cantTell},
		{"the second can't be read", prompt + typed(20*time.Minute), unreadable, nil, cantTell},
		{"niwa's own prompt after the change", prompt, typed(10 * time.Minute), ledger(retaskResumedSID, 10*time.Minute), none},
		{"the same, noted under the first id", prompt, typed(10 * time.Minute), ledger(resumeTestSessionID, 10*time.Minute), at(10 * time.Minute)},
		{"niwa's own prompt before the change", prompt + typed(20*time.Minute), "{}\n", ledger(resumeTestSessionID, 20*time.Minute), none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			for id, body := range map[string]string{resumeTestSessionID: tc.first, retaskResumedSID: tc.second} {
				p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), id)
				switch body {
				case missing, unreadable, elsewhere:
					if err := os.Remove(p); err != nil {
						t.Fatal(err)
					}
					if body == unreadable {
						if err := os.Mkdir(p, 0o700); err != nil {
							t.Fatal(err)
						}
					}
					if body == elsewhere {
						writeTestFile(t, filepath.Join(filepath.Dir(p)+"-x", filepath.Base(p)), fmt.Sprintf("{\"cwd\":%q}\n", rf.home))
					}
				default:
					writeTestFile(t, p, body)
				}
			}
			if tc.setup != nil {
				tc.setup(t, rf)
			}
			m := continuedMarker(rf)
			same := func(name string, got observe.Fact[time.Time]) {
				t.Helper()
				if got.OK != tc.want.OK || !got.Value.Equal(tc.want.Value) {
					t.Errorf("%s: activity = %+v, want %+v", name, got, tc.want)
				}
			}
			same("a dialog", observerFacts(m, now).LastPersonActivity)
			same("a stop", observerBringBackFacts(newTranscriptMemory())(m, now).LastPersonActivity)
			_, act := modeOwnFacts(m, now)
			same("the mode command", factsFromDocument(clidoc.SessionFacts{Activity: act}).LastPersonActivity)
		})
	}
}

// TestLaterActivity keeps the unknown one, whichever side it's on, with the
// later time a person may have been active at.
func TestLaterActivity(t *testing.T) {
	early, late := time.Unix(1000, 0), time.Unix(2000, 0)
	at := func(when time.Time) activity.Activity { return activity.Activity{State: activity.StateAt, At: when} }
	none := activity.Activity{State: activity.StateNone}
	unknown := activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonBeyondRead}
	ambiguous := activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
	maybe := func(a activity.Activity, when time.Time) activity.Activity { a.MaybeAt = when; return a }
	for _, tc := range []struct{ a, b, want activity.Activity }{
		{at(early), at(late), at(late)}, {none, at(early), at(early)}, {none, none, none},
		{unknown, at(late), unknown}, {unknown, none, unknown},
		{maybe(at(late), early), none, maybe(at(late), early)}, {maybe(none, early), at(late), maybe(at(late), early)},
		{maybe(none, early), maybe(none, late), maybe(none, late)}, {maybe(unknown, early), maybe(at(late), late), maybe(unknown, late)},
		// One of these can't be settled by when an entry was written.
		{unknown, ambiguous, ambiguous}, {maybe(unknown, late), ambiguous, maybe(ambiguous, late)},
	} {
		if got := laterActivity(tc.a, tc.b); got != tc.want {
			t.Errorf("laterActivity(%+v, %+v) = %+v", tc.a, tc.b, got)
		}
		if got := laterActivity(tc.b, tc.a); got != tc.want {
			t.Errorf("laterActivity(%+v, %+v) = %+v", tc.b, tc.a, got)
		}
	}
}

// TestAnAnswerCommandIsGivenTheRunningID asks a moved session's mode command
// about the id its hooks and its transcript have.
func TestAnAnswerCommandIsGivenTheRunningID(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive"`))
	f.writeConfig(t, modeFinalSay(cmd))
	m := observe.Marker{SessionID: answerTestSession, RecordedID: resumeTestSessionID, PreviousID: resumeTestSessionID,
		DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(f.home), m); err != nil {
		t.Fatal(err)
	}
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "question": "mode"})
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "last-mode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(data, &req); err != nil || req.SessionID != answerTestSession {
		t.Errorf("the command was asked about %q (%v), want %s", req.SessionID, err, answerTestSession)
	}
}

// TestObserverFillInOfAContinuedSession fills in a marker for a session the
// listing has under the id Claude Code continued it under, and none for one
// whose two ids can't be tied.
func TestObserverFillInOfAContinuedSession(t *testing.T) {
	for _, tied := range []bool{true, false} {
		rf := newRetaskFixture(t, resumedRetaskSetup(t))
		if !tied {
			rf.editJobState(t, func(doc map[string]any) { doc["cwd"] = rf.root })
		}
		got, errs := fillInWorkspace(context.Background(), rf.home, rf.root, map[string]bool{retaskResumedSID: true})
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		if !tied {
			if len(got) != 0 {
				t.Errorf("filled in %+v for a session niwa can't tie to its id", got)
			}
			continue
		}
		if len(got) != 1 || got[0].SessionID != retaskResumedSID || got[0].RecordedID != resumeTestSessionID || got[0].DispatchID != resumeTestDispatchID {
			t.Errorf("filled in %+v, want one marker under the running id with the recorded one", got)
		}
	}
}

// TestObserverFillInTakesTheMappingsDispatchID prefers the id the mapping
// holds to the lineage entry's, and leaves the recorded id out of a marker
// whose session runs under it.
func TestObserverFillInTakesTheMappingsDispatchID(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	writeLineage(t, rf.root, fillDispatchA, resumeTestInstance, resumeTestSessionID)
	got, errs := fillInWorkspace(context.Background(), rf.home, rf.root, map[string]bool{resumeTestSessionID: true})
	if len(errs) != 0 || len(got) != 1 {
		t.Fatalf("fill-in = %+v, %v", got, errs)
	}
	if got[0].DispatchID != resumeTestDispatchID || got[0].SessionID != resumeTestSessionID || got[0].RecordedID != "" {
		t.Errorf("filled in %+v", got[0])
	}
}

// TestASessionBackAfterGoneIsFilledInAfresh starts the observer on a session
// niwa resume brought back under a new id once its old marker was gone: it is
// watched under the new id, with its own dispatch id, and nothing is kept of
// it from before.
func TestASessionBackAfterGoneIsFilledInAfresh(t *testing.T) {
	root := fillInRoot(t, "inst-1")
	home := fillInHome(t, root)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: fillSessB, InstanceName: "inst-1", InstancePath: filepath.Join(root, "inst-1"), DispatchID: fillDispatchA,
		Created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Ephemeral: true, Origin: workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	old := observe.UnstickState{Attempts: 2, Updated: time.Now().UTC()}
	if err := observe.WriteUnstickState(home, fillSessA, old); err != nil {
		t.Fatal(err)
	}
	got, log := firstPassSessions(t, home, &fillInReader{listing: listed(fillSessB)})
	if len(got) != 1 || got[fillSessB] == nil {
		t.Fatalf("watched %v; log:\n%s", keys(got), log)
	}
	markers, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(markers) != 1 || markers[0].DispatchID != fillDispatchA || markers[0].PreviousID != "" {
		t.Errorf("markers = %+v", markers)
	}
	if st, err := observe.ReadUnstickState(home, fillSessB); err != nil || st.Attempts != 0 {
		t.Errorf("kept state = %+v (%v), want no counts", st, err)
	}
}

// TestModeAnsweredOfAContinuedSession finds the answer the observer keeps
// under the running id for a session niwa's records name by the first one, in
// niwa sessions <target> and in niwa sessions --json, which read it alike. Two
// markers that name one recorded id give no answer.
func TestModeAnsweredOfAContinuedSession(t *testing.T) {
	const running, other = "55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666"
	f := newModeFixture(t, "auto")
	probeWriteFile(t, filepath.Join(f.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n\n"+modeFinalSay("mode.sh"))
	home := enginebase.HomeDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	keep := func(id, answer string) {
		st := observe.UnstickState{ModeAnswer: &observe.ModeNote{Answer: answer, Command: "mode.sh", At: time.Now().UTC()}, Updated: time.Now().UTC()}
		if err := observe.WriteUnstickState(home, id, st); err != nil {
			t.Fatal(err)
		}
	}
	watch := func(id string) {
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), observe.Marker{
			SessionID: id, RecordedID: modeTestSession, DispatchID: modeTestDispatch, WorkspaceRoot: f.root,
			Instance: filepath.Join(f.root, "inst-mode"), DispatchedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when, answer string) {
		t.Helper()
		doc, _ := f.facts(t, modeTestSession)
		list, _, _ := sessionsList(t)
		row := sessionsRow(t, list, modeTestSession)
		if row.Mode == nil {
			t.Fatalf("%s: the row has no mode", when)
		}
		for name, got := range map[string]*clidoc.ModeAnswered{"the facts": doc.Mode.Answered, "the listing": row.Mode.Answered} {
			if answer == "" && got != nil || answer != "" && (got == nil || got.Answer != answer) {
				t.Errorf("%s: %s show %+v, want %q", when, name, got, answer)
			}
		}
	}
	keep(running, "interactive")
	want("no marker", "")
	watch(running)
	want("one marker", "interactive")
	keep(modeTestSession, "auto")
	want("one marker, and an answer of its own", "auto")
	if err := os.Remove(filepath.Join(observe.UnstickDir(home), modeTestSession+".json")); err != nil {
		t.Fatal(err)
	}
	watch(other)
	want("two markers", "")
}

// TestModeAnswersReadTheMarkersOnce asks about two sessions and writes the
// second one's marker in between, which only a second read would see.
func TestModeAnswersReadTheMarkersOnce(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	st := observe.UnstickState{ModeAnswer: &observe.ModeNote{Answer: "auto", Command: "mode.sh", At: time.Now().UTC()}, Updated: time.Now().UTC()}
	if err := observe.WriteUnstickState(home, fillSessB, st); err != nil {
		t.Fatal(err)
	}
	answers := sessionlist.NewModeAnswers(home, true)
	if got := answers.For(fillSessC); got != nil {
		t.Fatalf("an answer for a session nobody watches: %+v", got)
	}
	m := observe.Marker{SessionID: fillSessB, RecordedID: fillSessA, DispatchID: fillDispatchA, WorkspaceRoot: home, Instance: filepath.Join(home, "i"), DispatchedAt: time.Now().UTC()}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	if got := answers.For(fillSessA); got != nil {
		t.Errorf("the markers were read a second time: %+v", got)
	}
	if got := sessionlist.NewModeAnswers(home, true).For(fillSessA); got == nil || got.Answer != "auto" {
		t.Errorf("a new listing shows %+v, want auto", got)
	}
}

// TestTheListingRowIsLookedUpUnderTheRunningID runs the watcher as observe run
// configures it on a session that was continued before the observer started:
// its first pass records the running id's row.
func TestTheListingRowIsLookedUpUnderTheRunningID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	if err := hostdir.EnsureObserverTree(rf.home); err != nil {
		t.Fatal(err)
	}
	m := unstickMarker(rf)
	m.DispatchID, m.DispatchedAt = resumeTestDispatchID, time.Now().UTC()
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(rf.home), m); err != nil {
		t.Fatal(err)
	}
	l := runner.Listing{Rows: []runner.Row{{ID: retaskTestShort, SessionID: retaskResumedSID, PID: 4243, Status: "busy", State: "working"}}}
	got, log := firstPassSessions(t, rf.home, &fillInReader{listing: l})
	line := got[retaskResumedSID]
	if len(got) != 1 || line == nil || line["class"] != string(observe.ClassWorking) || line["previous_session"] != resumeTestSessionID {
		t.Fatalf("the first pass recorded %v; log:\n%s", got, log)
	}
}

// TestAUnitThatIsOverReadsSoAfterItsSessionMoved looks the over mark up by the
// instance, so no change of the session's id hides it.
func TestAUnitThatIsOverReadsSoAfterItsSessionMoved(t *testing.T) {
	f := newRetireFixture(t, false)
	if _, _, err := f.run(t, "test-ws-pass"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []observe.Marker{
		{SessionID: resumeTestSessionID, WorkspaceRoot: f.root, Instance: f.inst},
		{SessionID: retaskResumedSID, RecordedID: resumeTestSessionID, PreviousID: resumeTestSessionID, WorkspaceRoot: f.root, Instance: f.inst},
		{SessionID: retaskResumedSID, PreviousID: resumeTestSessionID, WorkspaceRoot: f.root, Instance: f.inst},
	} {
		if got := observerStopFacts(f.home, nil)(m, time.Now()).Over; got != observe.OverYes {
			t.Errorf("under %s, recorded as %s: %v, want over", m.SessionID, m.Recorded(), got)
		}
	}
}

// TestAContinuedWorkerHasTheSameParent looks a worker's parent and ancestors
// up by its dispatch, which a new id doesn't change.
func TestAContinuedWorkerHasTheSameParent(t *testing.T) {
	moved := orphanMarker
	moved.SessionID, moved.RecordedID, moved.PreviousID = retaskResumedSID, orphanWorkerS, orphanWorkerS
	f := orphanChain().facts()
	parent := f.parent(moved)
	if parent.SessionID != orphanParentS || parent != f.parent(orphanMarker) {
		t.Fatalf("parent = %+v, want %+v", parent, f.parent(orphanMarker))
	}
	if got, want := f.ancestors(moved, orphanParentS), f.ancestors(orphanMarker, orphanParentS); got != want {
		t.Fatalf("ancestors = %+v, want %+v", got, want)
	}
}
