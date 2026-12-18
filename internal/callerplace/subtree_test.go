package callerplace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// dispatchOf is the dispatch id the tests give the session first dispatched
// as name.
func dispatchOf(name string) string {
	sum := sha256.Sum256([]byte(name))
	h := hex.EncodeToString(sum[:])
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// sessionOf is a session id for name.
func sessionOf(name string) string {
	sum := sha256.Sum256([]byte("session " + name))
	h := hex.EncodeToString(sum[:])
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// addSession writes a mapping under session for the dispatch first named name and,
// with a source, a lineage entry whose parent_dispatch is parent's dispatch.
func addSession(t *testing.T, root, name, session, parent, source string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: session, Origin: workspace.MappingOriginDispatch, DispatchID: dispatchOf(name)}); err != nil {
		t.Fatal(err)
	}
	if source == "" {
		return
	}
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     dispatchOf(name),
		Instance:       "ws-" + name,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-14T12:00:00Z",
		SessionID:      session,
		ParentSession:  lineage.Link{Source: source},
		ParentDispatch: lineage.Link{ID: dispatchOf(parent), Source: source},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sorted(s ...string) []string {
	sort.Strings(s)
	return s
}

// TestSubtree: the subtree follows parent_dispatch links marked keyed or
// observed, over dispatch ids, so it holds across a resumed parent; links
// the dispatcher only claimed, and missing or unreadable lineage entries,
// aren't followed.
func TestSubtree(t *testing.T) {
	root := t.TempDir()
	// The coordinator was resumed: its mapping is under a new session id and
	// keeps its dispatch id. Its children's entries name that dispatch.
	coord := sessionOf("coord resumed")
	addSession(t, root, "coord", coord, "", "")
	addSession(t, root, "keyed", sessionOf("keyed"), "coord", linksource.Keyed)
	addSession(t, root, "observed", sessionOf("observed"), "coord", linksource.Observed)
	addSession(t, root, "grandchild", sessionOf("grandchild"), "keyed", linksource.Observed)
	addSession(t, root, "handed", sessionOf("handed"), "coord", linksource.Handed)
	addSession(t, root, "mapped", sessionOf("mapped"), "coord", linksource.Mapped)
	addSession(t, root, "unverified", sessionOf("unverified"), "coord", linksource.Unverified)
	addSession(t, root, "below-handed", sessionOf("below-handed"), "handed", linksource.Keyed)
	addSession(t, root, "no-entry", sessionOf("no-entry"), "", "")
	addSession(t, root, "sibling", sessionOf("sibling"), "other", linksource.Keyed)
	// An entry that can't be read: wider than its owner.
	addSession(t, root, "unreadable", sessionOf("unreadable"), "coord", linksource.Keyed)
	if err := os.Chmod(filepath.Join(workspace.LineageDir(root), dispatchOf("unreadable")+".json"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Subtree(root, coord)
	if err != nil {
		t.Fatal(err)
	}
	want := sorted(coord, sessionOf("keyed"), sessionOf("observed"), sessionOf("grandchild"))
	if !reflect.DeepEqual(keys(got), want) {
		t.Errorf("subtree = %v, want %v", keys(got), want)
	}

	// A worker reaches its own subtree only, never its coordinator or a
	// sibling.
	got, err = Subtree(root, sessionOf("keyed"))
	if err != nil {
		t.Fatal(err)
	}
	if want := sorted(sessionOf("keyed"), sessionOf("grandchild")); !reflect.DeepEqual(keys(got), want) {
		t.Errorf("worker's subtree = %v, want %v", keys(got), want)
	}

	// A session with no mapping is its own subtree.
	got, err = Subtree(root, sessionOf("stranger"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{sessionOf("stranger")}; !reflect.DeepEqual(keys(got), want) {
		t.Errorf("stranger's subtree = %v, want %v", keys(got), want)
	}
}

// TestSubtree_Cycle: links that loop end the walk rather than spinning.
func TestSubtree_Cycle(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "a", sessionOf("a"), "b", linksource.Keyed)
	addSession(t, root, "b", sessionOf("b"), "a", linksource.Keyed)
	got, err := Subtree(root, sessionOf("a"))
	if err != nil {
		t.Fatal(err)
	}
	if want := sorted(sessionOf("a"), sessionOf("b")); !reflect.DeepEqual(keys(got), want) {
		t.Errorf("subtree = %v, want %v", keys(got), want)
	}
}

// TestLinks_Children: the direct children only, through followed links.
func TestLinks_Children(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "p", sessionOf("p"), "", "")
	addSession(t, root, "c", sessionOf("c"), "p", linksource.Keyed)
	addSession(t, root, "g", sessionOf("g"), "c", linksource.Keyed)
	addSession(t, root, "h", sessionOf("h"), "p", linksource.Handed)
	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Children(sessionOf("p")); !reflect.DeepEqual(got, []string{sessionOf("c")}) {
		t.Errorf("children = %v, want only the keyed child", got)
	}
	if got := l.Children(sessionOf("nobody")); got != nil {
		t.Errorf("children of an unmapped session = %v, want none", got)
	}
}

// TestLinks_NamedChildren: the refusal's relation is the union of the
// verified children and every mapping naming the session as its
// parent_session_id, while Subtree, which grants authority, still follows
// verified links only.
func TestLinks_NamedChildren(t *testing.T) {
	root := t.TempDir()
	// The parent was resumed: its children's mappings name its first id,
	// and only the keyed one's lineage entry reaches its dispatch.
	first, resumed := sessionOf("p first"), sessionOf("p resumed")
	addSession(t, root, "p", resumed, "", "")
	named := func(name, source string) string {
		s := sessionOf(name)
		addSession(t, root, name, s, "p", source)
		m, err := workspace.ReadSessionMapping(root, s)
		if err != nil {
			t.Fatalf("mapping for %s: %v", name, err)
		}
		m.ParentSessionID = first
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
		return s
	}
	keyed := named("keyed", linksource.Keyed)
	unverified := named("unverified", linksource.Unverified)
	noEntry := named("no-entry", "")
	// A mapping naming the resumed id directly, with no lineage entry.
	direct := sessionOf("direct")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: direct, Origin: workspace.MappingOriginDispatch, ParentSessionID: resumed}); err != nil {
		t.Fatal(err)
	}

	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sorted(l.NamedChildren(resumed)...), sorted(keyed, direct); !reflect.DeepEqual(got, want) {
		t.Errorf("named children of the resumed id = %v, want %v", got, want)
	}
	if got, want := sorted(l.NamedChildren(first)...), sorted(keyed, unverified, noEntry); !reflect.DeepEqual(got, want) {
		t.Errorf("named children of the first id = %v, want %v", got, want)
	}

	sub, err := Subtree(root, resumed)
	if err != nil {
		t.Fatal(err)
	}
	if want := sorted(resumed, keyed); !reflect.DeepEqual(keys(sub), want) {
		t.Errorf("subtree = %v, want only the verified child %v", keys(sub), want)
	}
}

// addRecordWorker writes a dispatch-written mapping and a lineage entry for
// the worker first dispatched as name, whose parent links are parentSource
// with no id (or parent's dispatch, when parentID is set), and a launch
// record whose RecordParentDispatch is recordParent's dispatch, attributed
// with evidence.
func addRecordWorker(t *testing.T, root, name, parentSource, parentID, recordParent, evidence string) string {
	t.Helper()
	return addRecordWorkerPlacedOn(t, root, name, parentSource, parentID, recordParent, recordParent, evidence)
}

// addRecordWorkerPlacedOn is addRecordWorker with the launch record's
// placement naming placedOn's session rather than recordParent's.
func addRecordWorkerPlacedOn(t *testing.T, root, name, parentSource, parentID, recordParent, placedOn, evidence string) string {
	t.Helper()
	session := sessionOf(name)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: session, Origin: workspace.MappingOriginDispatch, DispatchID: dispatchOf(name)}); err != nil {
		t.Fatal(err)
	}
	link := lineage.Link{Source: parentSource}
	if parentID != "" {
		link.ID = dispatchOf(parentID)
	}
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     dispatchOf(name),
		Instance:       "ws-" + name,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-14T12:00:00Z",
		SessionID:      session,
		ParentSession:  lineage.Link{Source: linksource.None},
		ParentDispatch: link,
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	rec := workspace.LaunchRecord{
		DispatchID:   dispatchOf(name),
		SessionID:    session,
		Agent:        "claude",
		InstanceName: "ws-" + name,
		Attribution:  &attribution.Attribution{Kind: attribution.Agent, Session: sessionOf(placedOn), Evidence: evidence},
	}
	if recordParent != "" {
		rec.RecordParentDispatch = dispatchOf(recordParent)
	}
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	return session
}

// TestLinks_RecordParent: a worker a manager with no caller key dispatched
// is placed under that manager by its launch record, when niwa placed the
// manager by its Claude Code session record at dispatch and the worker's
// lineage entry names no other parent. A keyed manager, a placement by any
// other evidence, and a worker whose entry claims another parent get no
// such link, and a session with no link has no dispatcher.
func TestLinks_RecordParent(t *testing.T) {
	root := t.TempDir()
	byRecord := EvidenceSessionRecordPrefix + "4242"
	manager := sessionOf("manager")
	addSession(t, root, "manager", manager, "", "")
	keyedManager := sessionOf("keyed-manager")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: keyedManager, Origin: workspace.MappingOriginDispatch, DispatchID: dispatchOf("keyed-manager"), CallerKeySHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}

	linked := addRecordWorker(t, root, "linked", linksource.None, "", "manager", byRecord)
	stripped := addRecordWorker(t, root, "stripped", linksource.Stripped, "", "manager", byRecord)
	underKeyed := addRecordWorker(t, root, "under-keyed", linksource.None, "", "keyed-manager", byRecord)
	byKey := addRecordWorker(t, root, "by-key", linksource.None, "", "manager", EvidenceCallerKey)
	claimsOther := addRecordWorker(t, root, "claims-other", linksource.Handed, "someone", "manager", byRecord)
	pre := addRecordWorker(t, root, "pre-fix", linksource.None, "", "", byRecord)
	grandchild := addRecordWorker(t, root, "grandchild", linksource.None, "", "linked", byRecord)
	// The record links the manager's dispatch, but its placement names
	// another session: the two disagree, so the link isn't followed.
	mismatched := addRecordWorkerPlacedOn(t, root, "mismatched", linksource.None, "", "manager", "someone-else", byRecord)

	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(l.Subtree(manager)), sorted(manager, linked, stripped, grandchild); !reflect.DeepEqual(got, want) {
		t.Errorf("manager's subtree = %v, want %v", got, want)
	}
	// The linked worker has no key either, so a worker it dispatched the
	// same way is its child, and the top manager's through it.
	if got, want := keys(l.Subtree(linked)), sorted(linked, grandchild); !reflect.DeepEqual(got, want) {
		t.Errorf("linked worker's subtree = %v, want %v", got, want)
	}
	if got := keys(l.Subtree(keyedManager)); !reflect.DeepEqual(got, []string{keyedManager}) {
		t.Errorf("keyed manager's subtree = %v, want only itself: a record never links a keyed session", got)
	}
	for name, s := range map[string]string{"linked": linked, "stripped": stripped, "grandchild": grandchild} {
		if !l.HasDispatcher(s) {
			t.Errorf("%s: HasDispatcher = false, want true", name)
		}
	}
	for name, s := range map[string]string{"under-keyed": underKeyed, "by-key": byKey, "claims-other": claimsOther, "pre-fix": pre, "mismatched": mismatched, "manager": manager} {
		if l.HasDispatcher(s) {
			t.Errorf("%s: HasDispatcher = true, want false", name)
		}
	}
}

// TestLinks_HasDispatcherFollowsVerifiedLinksOnly: a keyed or observed link
// gives a session a dispatcher; a claimed one doesn't.
func TestLinks_HasDispatcherFollowsVerifiedLinksOnly(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "p", sessionOf("p"), "", "")
	addSession(t, root, "keyed", sessionOf("keyed"), "p", linksource.Keyed)
	addSession(t, root, "observed", sessionOf("observed"), "p", linksource.Observed)
	addSession(t, root, "handed", sessionOf("handed"), "p", linksource.Handed)
	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"keyed": true, "observed": true, "handed": false, "p": false} {
		if got := l.HasDispatcher(sessionOf(name)); got != want {
			t.Errorf("%s: HasDispatcher = %v, want %v", name, got, want)
		}
	}
}
