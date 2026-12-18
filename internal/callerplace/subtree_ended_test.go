package callerplace

import (
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// endSession removes a session's mapping, as a reap does when the session's
// unit is removed. Its lineage entry stays: nothing removes one.
func endSession(t *testing.T, root, session string) {
	t.Helper()
	if err := workspace.DeleteSessionMapping(root, session); err != nil {
		t.Fatal(err)
	}
}

// TestSubtreeThroughAnEndedDispatcher: a session's subtree takes in every
// session below it through verified links, including the sessions an
// ended intermediate dispatched. The intermediate's mapping is gone, but its
// lineage entry still names the dispatch that started it, so the walk goes
// through it.
func TestSubtreeThroughAnEndedDispatcher(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "coord", sessionOf("coord"), "", "")
	addSession(t, root, "worker", sessionOf("worker"), "coord", linksource.Keyed)
	addSession(t, root, "child", sessionOf("child"), "worker", linksource.Observed)
	addSession(t, root, "grandchild", sessionOf("grandchild"), "child", linksource.Keyed)
	addSession(t, root, "great", sessionOf("great"), "grandchild", linksource.Observed)
	endSession(t, root, sessionOf("child"))

	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	// The worker that dispatched the ended child reaches its grandchild.
	if want := sorted(sessionOf("worker"), sessionOf("grandchild"), sessionOf("great")); !reflect.DeepEqual(keys(links.Subtree(sessionOf("worker"))), want) {
		t.Errorf("worker's subtree = %v, want %v", keys(links.Subtree(sessionOf("worker"))), want)
	}
	// The coordinator reaches the grandchild and its child too.
	if want := sorted(sessionOf("coord"), sessionOf("worker"), sessionOf("grandchild"), sessionOf("great")); !reflect.DeepEqual(keys(links.Subtree(sessionOf("coord"))), want) {
		t.Errorf("coordinator's subtree = %v, want %v", keys(links.Subtree(sessionOf("coord"))), want)
	}
	// The grandchild still has a dispatcher niwa can name, though it ended.
	if !links.HasDispatcher(sessionOf("grandchild")) {
		t.Error("the grandchild of an ended dispatcher reads as having none")
	}
	// Two ended levels in a row.
	endSession(t, root, sessionOf("grandchild"))
	links, err = ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if !links.Subtree(sessionOf("worker"))[sessionOf("great")] {
		t.Error("the walk stops at a second ended dispatcher")
	}
}

// TestSubtreeAfterTheDispatcherSessionIDChanged: a dispatcher whose session
// id changed (niwa resume re-keys its mapping to the new id and keeps its
// dispatch id) keeps its subtree, including below an ended intermediate.
func TestSubtreeAfterTheDispatcherSessionIDChanged(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "coord", sessionOf("coord"), "", "")
	addSession(t, root, "worker", sessionOf("worker"), "coord", linksource.Keyed)
	addSession(t, root, "child", sessionOf("child"), "worker", linksource.Keyed)
	// The coordinator is resumed under a new id, and so is the worker.
	endSession(t, root, sessionOf("coord"))
	addSession(t, root, "coord", sessionOf("coord resumed"), "", "")
	endSession(t, root, sessionOf("worker"))
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: sessionOf("worker resumed"), Origin: workspace.MappingOriginDispatch, DispatchID: dispatchOf("worker")}); err != nil {
		t.Fatal(err)
	}
	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	got := links.Subtree(sessionOf("coord resumed"))
	for _, s := range []string{sessionOf("worker resumed"), sessionOf("child")} {
		if !got[s] {
			t.Errorf("the resumed coordinator's subtree %v leaves out %s", keys(got), s)
		}
	}
	// The worker's ended dispatcher id doesn't change its child's.
	endSession(t, root, sessionOf("worker resumed"))
	links, err = ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if !links.Subtree(sessionOf("coord resumed"))[sessionOf("child")] {
		t.Error("the resumed coordinator loses the child once the resumed worker ends")
	}
}

// TestSubtreeLeavesASiblingOut: going through ended dispatchers never
// reaches a sibling's subtree: another coordinator's grandchild below an
// ended child stays out, and so does a session whose ended dispatcher's own
// link was only claimed.
func TestSubtreeLeavesASiblingOut(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "a", sessionOf("a"), "", "")
	addSession(t, root, "b", sessionOf("b"), "", "")
	addSession(t, root, "a-child", sessionOf("a-child"), "a", linksource.Keyed)
	addSession(t, root, "a-grandchild", sessionOf("a-grandchild"), "a-child", linksource.Keyed)
	addSession(t, root, "claimed", sessionOf("claimed"), "b", linksource.Handed)
	addSession(t, root, "below-claimed", sessionOf("below-claimed"), "claimed", linksource.Keyed)
	endSession(t, root, sessionOf("a-child"))
	endSession(t, root, sessionOf("claimed"))

	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := sorted(sessionOf("b")); !reflect.DeepEqual(keys(links.Subtree(sessionOf("b"))), want) {
		t.Errorf("b's subtree = %v, want only b", keys(links.Subtree(sessionOf("b"))))
	}
	if links.Subtree(sessionOf("a-grandchild"))[sessionOf("a")] {
		t.Error("a grandchild's subtree reaches up to its coordinator")
	}
}

// TestSubtreeLeavesAPreParentRecordWorkerOut: a worker dispatched before
// dispatch recorded a parent has a lineage entry naming none and no launch
// record link. Its mapping's parent_session_id is the dispatcher's own word,
// which any session could have written, so it puts the worker in no one's
// subtree: no session can show it may remove it, and a person does.
func TestSubtreeLeavesAPreParentRecordWorkerOut(t *testing.T) {
	root := t.TempDir()
	addSession(t, root, "manager", sessionOf("manager"), "", "")
	// No lineage entry: the dispatch predates them.
	addSession(t, root, "old-worker", sessionOf("old-worker"), "", "")
	m, err := workspace.ReadSessionMapping(root, sessionOf("old-worker"))
	if err != nil {
		t.Fatal(err)
	}
	m.ParentSessionID = sessionOf("manager")
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if links.Subtree(sessionOf("manager"))[sessionOf("old-worker")] {
		t.Error("a worker with no recorded dispatcher is in the subtree of the session its mapping claims")
	}
	if links.HasDispatcher(sessionOf("old-worker")) {
		t.Error("a worker with no recorded dispatcher reads as having one")
	}
}

// TestSubtreeThroughAnEndedRecordWorker: a worker a keyless manager
// dispatched is linked to it by its launch record. Once that worker ends,
// its mapping is gone but its lineage entry and launch record stay, so the
// sessions it dispatched stay in the manager's subtree.
func TestSubtreeThroughAnEndedRecordWorker(t *testing.T) {
	root := t.TempDir()
	byRecord := EvidenceSessionRecordPrefix + "4242"
	manager := sessionOf("manager")
	addSession(t, root, "manager", manager, "", "")
	worker := addRecordWorker(t, root, "worker", linksource.None, "", "manager", byRecord)
	addSession(t, root, "child", sessionOf("child"), "worker", linksource.Observed)
	endSession(t, root, worker)

	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := sorted(manager, sessionOf("child")); !reflect.DeepEqual(keys(links.Subtree(manager)), want) {
		t.Errorf("manager's subtree = %v, want %v", keys(links.Subtree(manager)), want)
	}
}

// TestSubtreeRecordLinkBesideAMappedLink: a keyless manager that dispatched
// from the workspace root under a niwa that recorded the link from its own
// session's mapping left the worker's entry naming the manager's dispatch as
// mapped, which isn't followed, beside a launch record that placed the
// manager by its Claude Code session record. The record's link names the
// same dispatch the entry does, so the entry names no other parent and the
// record's link is followed: the manager reaches its own direct worker. A
// mapped link naming another dispatch still gives no link.
func TestSubtreeRecordLinkBesideAMappedLink(t *testing.T) {
	root := t.TempDir()
	byRecord := EvidenceSessionRecordPrefix + "4242"
	manager := sessionOf("manager")
	addSession(t, root, "manager", manager, "", "")
	addSession(t, root, "other", sessionOf("other"), "", "")
	worker := addRecordWorker(t, root, "worker", linksource.Mapped, "manager", "manager", byRecord)
	elsewhere := addRecordWorker(t, root, "elsewhere", linksource.Mapped, "other", "manager", byRecord)

	links, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	got := links.Subtree(manager)
	if !got[worker] {
		t.Errorf("manager's subtree %v leaves out its own worker", keys(got))
	}
	if got[elsewhere] {
		t.Error("a record link is followed beside a mapped link naming another dispatch")
	}
	if !links.HasDispatcher(worker) {
		t.Error("the worker reads as having no dispatcher")
	}
}
