package cli

import (
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// capFor runs dispatcherCap the way resolveDispatchAuthority does, from dir
// with sessionVar, after dispatchParent found (or didn't find) a parent. The
// policy's ceiling holds every authority, so a dispatcher's resolved grant is
// what its record grants.
func capFor(t *testing.T, root, dir, sessionVar string) *authority.DispatcherCap {
	t.Helper()
	parent, _, cwdInstance, cwdInInstance, err := dispatchParent(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	all := authority.Authorities()
	grants := authcheck.GrantResolver{Root: root, Policy: authority.Policy{BaseCeiling: &all}}
	records := &dispatchRecords{root: root}
	anchored, err := instanceCap(grants, records, parent, cwdInstance, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	cap, err := dispatcherCap(grants, records, sessionVar, anchored, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	return cap
}

func resetParentFrom(t *testing.T) {
	t.Helper()
	prev, prevSet := dispatchParentFrom, dispatchParentFromSet
	dispatchParentFrom, dispatchParentFromSet = "", false
	t.Cleanup(func() { dispatchParentFrom, dispatchParentFromSet = prev, prevSet })
}

func TestDispatcherCap(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	granted := w.instance(t, "ws-granted")
	writeShowRecord(t, granted, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, w.root, showSessionA, granted, workspace.MappingOriginDispatch, showDispatchA)

	lost := w.instance(t, "ws-lost")
	checkMapping(t, w.root, showSessionB, lost, workspace.MappingOriginDispatch, showDispatchB)

	created := w.instance(t, "ws-created")

	newer := w.instance(t, "ws-newer")
	writeRawRecord(t, newer, `{"schema": "niwa.authority.record/v2", "dispatch_id": "`+parentDispatchID+`"}`)

	const handSession = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	checkMapping(t, w.root, handSession, created, "", "")

	held := func(as ...authority.Authority) *authority.DispatcherCap {
		return &authority.DispatcherCap{DispatchID: showDispatchA, Held: as, Level: authority.CapLevel(authority.Autonomous), MayDispatch: true}
	}
	for _, tc := range []struct {
		name, dir, sessionVar string
		want                  *authority.DispatcherCap
	}{
		{"inside a granted instance", granted, "", held(authority.MergePR)},
		{"a repo inside a granted instance, any session variable", granted + "/tools/app", showSessionB, held(authority.MergePR)},
		{"inside a dispatched instance with no record", lost, "", &authority.DispatcherCap{DispatchID: showDispatchB, Missing: true}},
		{"inside an instance niwa create made", created, "", nil},
		{"inside an instance with a later-version record", newer, "", &authority.DispatcherCap{DispatchID: parentDispatchID, Held: []authority.Authority{}, Level: authority.CapLevel(authority.Strict)}},
		{"at the root, as a mapped dispatched session", w.root, showSessionA, held(authority.MergePR)},
		{"at the root, as a dispatched session whose record is gone", w.root, showSessionB, &authority.DispatcherCap{DispatchID: showDispatchB, Missing: true}},
		{"at the root, as a hook-mapped session", w.root, handSession, nil},
		{"at the root, as a session with no mapping", w.root, "dddddddd-dddd-4ddd-8ddd-dddddddddddd", nil},
		{"at the root, with no session variable", w.root, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := capFor(t, w.root, tc.dir, tc.sessionVar)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("cap = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestDispatcherCapRootRecordForAnotherDispatch: a root session's mapping
// names a dispatch other than its instance's record does, so the record isn't
// the dispatcher's, and the cap holds nothing.
func TestDispatcherCapRootRecordForAnotherDispatch(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue))
	checkMapping(t, w.root, showSessionA, inst, workspace.MappingOriginDispatch, showDispatchA)
	got := capFor(t, w.root, w.root, showSessionA)
	want := &authority.DispatcherCap{DispatchID: showDispatchA, Missing: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cap = %+v, want %+v", got, want)
	}
}

// TestDispatcherCapParentFromNeverWidensTheCaller: from the workspace root,
// --parent-from naming an instance can narrow the calling session's cap but
// never lift it.
func TestDispatcherCapParentFromNeverWidensTheCaller(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	narrow := w.instance(t, "ws-narrow")
	writeShowRecord(t, narrow, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, w.root, showSessionA, narrow, workspace.MappingOriginDispatch, showDispatchA)
	wide := w.instance(t, "ws-wide")
	writeShowRecord(t, wide, showRecord(showDispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue))
	created := w.instance(t, "ws-created")

	merge := &authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{authority.MergePR}, Level: authority.CapLevel(authority.Autonomous), MayDispatch: true}
	for _, tc := range []struct {
		name, anchor, sessionVar string
		want                     *authority.DispatcherCap
	}{
		{"an instance nothing dispatched", created, showSessionA, merge},
		{"a wider dispatched instance", wide, showSessionA, merge},
		{"the caller's own instance", narrow, showSessionA, merge},
		{"a wider instance with no mapped caller", wide, "", &authority.DispatcherCap{DispatchID: showDispatchB, Held: []authority.Authority{authority.MergePR, authority.CloseIssue}, Level: authority.CapLevel(authority.Autonomous), MayDispatch: true}},
		{"an instance nothing dispatched, no mapped caller", created, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dispatchParentFrom, dispatchParentFromSet = tc.anchor, true
			got := capFor(t, w.root, w.root, tc.sessionVar)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("cap = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestDispatcherCapRootRecordUnusable: at the root, a mapped session whose
// instance's record is in a later version holds nothing, and one whose record
// can't be read passes on nothing.
func TestDispatcherCapRootRecordUnusable(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	newer := w.instance(t, "ws-newer")
	writeRawRecord(t, newer, `{"schema": "niwa.authority.record/v2", "dispatch_id": "`+showDispatchA+`"}`)
	checkMapping(t, w.root, showSessionA, newer, workspace.MappingOriginDispatch, showDispatchA)
	broken := w.instance(t, "ws-broken")
	writeRawRecord(t, broken, "{")
	checkMapping(t, w.root, showSessionB, broken, workspace.MappingOriginDispatch, showDispatchB)

	if got, want := capFor(t, w.root, w.root, showSessionA), (&authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{}, Level: authority.CapLevel(authority.Strict)}); !reflect.DeepEqual(got, want) {
		t.Errorf("later version: cap = %+v, want %+v", got, want)
	}
	if got, want := capFor(t, w.root, w.root, showSessionB), (&authority.DispatcherCap{DispatchID: showDispatchB, Missing: true}); !reflect.DeepEqual(got, want) {
		t.Errorf("unreadable record: cap = %+v, want %+v", got, want)
	}
}

// TestDispatcherCapThroughParentFrom: --parent-from names the dispatcher the
// same way the working directory does.
func TestDispatcherCapThroughParentFrom(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	lost := w.instance(t, "ws-lost")
	checkMapping(t, w.root, showSessionB, lost, workspace.MappingOriginDispatch, showDispatchB)
	dispatchParentFrom, dispatchParentFromSet = lost, true
	got := capFor(t, w.root, w.root, "")
	want := &authority.DispatcherCap{DispatchID: showDispatchB, Missing: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cap = %+v, want %+v", got, want)
	}
}

// capCopies writes one instance whose own record and root copy are the ones
// given, with no root copy when root is nil, and returns the workspace and
// the instance.
func capCopies(t *testing.T, root *authority.Record, instance authority.Record) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	writeInstanceCopy(t, inst, instance)
	if root != nil {
		if err := workspace.WriteAuthorityCopy(w.root, *root); err != nil {
			t.Fatal(err)
		}
	}
	return w, inst
}

// The two copies of one dispatch's record a change that stopped after its
// first write leaves, and the cap each gives.
func differingCopies() (wide, narrow authority.Record, wideCap, narrowCap *authority.DispatcherCap) {
	wide = showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue)
	narrow = showRecord(showDispatchA, authority.Supervised, authority.LayerWorkspace, authority.MergePR)
	wideCap = &authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{authority.MergePR, authority.CloseIssue}, Level: authority.CapLevel(authority.Autonomous), MayDispatch: true}
	narrowCap = &authority.DispatcherCap{DispatchID: showDispatchA, Held: []authority.Authority{authority.MergePR}, Level: authority.CapLevel(authority.Supervised), MayDispatch: true}
	return wide, narrow, wideCap, narrowCap
}

// TestInstanceCapReadsTheRootCopy: inside a dispatched instance whose two
// record copies differ, the cap is the root copy's, whichever is wider. No
// mapping names the instance.
func TestInstanceCapReadsTheRootCopy(t *testing.T) {
	resetParentFrom(t)
	wide, narrow, wideCap, narrowCap := differingCopies()
	w, inst := capCopies(t, &narrow, wide)
	if got := capFor(t, w.root, inst, ""); !reflect.DeepEqual(got, narrowCap) {
		t.Errorf("narrower root copy: cap = %+v, want %+v", got, narrowCap)
	}
	w, inst = capCopies(t, &wide, narrow)
	if got := capFor(t, w.root, inst, ""); !reflect.DeepEqual(got, wideCap) {
		t.Errorf("wider root copy: cap = %+v, want %+v", got, wideCap)
	}
}

// TestSessionCapReadsTheRootCopy: at the workspace root, a mapped calling
// session whose instance's record differs from the root copy is capped by the
// root copy, whichever is wider, and with no root copy it holds nothing.
func TestSessionCapReadsTheRootCopy(t *testing.T) {
	resetParentFrom(t)
	wide, narrow, wideCap, narrowCap := differingCopies()
	for _, tc := range []struct {
		name     string
		root     *authority.Record
		instance authority.Record
		want     *authority.DispatcherCap
	}{
		{"narrower root copy", &narrow, wide, narrowCap},
		{"wider root copy", &wide, narrow, wideCap},
		{"no root copy", nil, wide, &authority.DispatcherCap{DispatchID: showDispatchA, Missing: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := capCopies(t, tc.root, tc.instance)
			checkMapping(t, w.root, showSessionA, inst, workspace.MappingOriginDispatch, showDispatchA)
			if got := capFor(t, w.root, w.root, showSessionA); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("cap = %+v, want %+v", got, tc.want)
			}
		})
	}
}
