package callerplace

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// addRepeatingWorker writes the records niwa dispatch leaves for a worker
// that a manager with no caller key dispatched with --parent-from naming its
// own instance: a keyed, dispatch-written mapping for the worker, a lineage
// entry whose parent session is stripped and whose parent dispatch is
// entryParent's dispatch under source (no id when entryParent is ""), and a
// launch record placed on the manager's Claude Code session record whose
// RecordParentDispatch is recordParent's dispatch (none when recordParent is
// "").
func addRepeatingWorker(t *testing.T, root, name, source, entryParent, recordParent, placedOn string) string {
	t.Helper()
	session := sessionOf(name)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:       session,
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      dispatchOf(name),
		CallerKeySHA256: strings.Repeat("b", 64),
	}); err != nil {
		t.Fatal(err)
	}
	link := lineage.Link{Source: source}
	if entryParent != "" {
		link.ID = dispatchOf(entryParent)
	}
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     dispatchOf(name),
		Instance:       "ws-" + name,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-18T12:00:00Z",
		SessionID:      session,
		ParentSession:  lineage.Link{Source: linksource.Stripped},
		ParentDispatch: link,
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}); err != nil {
		t.Fatal(err)
	}
	rec := workspace.LaunchRecord{
		DispatchID:   dispatchOf(name),
		SessionID:    session,
		Agent:        "claude",
		InstanceName: "ws-" + name,
		Attribution:  &attribution.Attribution{Kind: attribution.Agent, Session: sessionOf(placedOn), Evidence: EvidenceSessionRecordPrefix + "4242"},
	}
	if recordParent != "" {
		rec.RecordParentDispatch = dispatchOf(recordParent)
	}
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	return session
}

// TestLinks_RecordParentRepeatedByTheEntry: a worker whose lineage entry
// claims the same parent dispatch its launch record links (handed, from
// --parent-from naming the manager's own instance, or mapped, from an older
// dispatch) is placed under the keyless manager the record names. The claim
// only repeats the record's link. A claim naming any other dispatch, a
// record with no link, a record placed on another session, and a keyed
// manager still get no link. The manager's mapping names a parent session,
// as a dispatched manager's does.
func TestLinks_RecordParentRepeatedByTheEntry(t *testing.T) {
	root := t.TempDir()
	manager := sessionOf("manager")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:       manager,
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      dispatchOf("manager"),
		ParentSessionID: sessionOf("director"),
	}); err != nil {
		t.Fatal(err)
	}
	keyedManager := sessionOf("keyed-manager")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:       keyedManager,
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      dispatchOf("keyed-manager"),
		CallerKeySHA256: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatal(err)
	}
	other := sessionOf("other-manager")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:  other,
		Origin:     workspace.MappingOriginDispatch,
		DispatchID: dispatchOf("other-manager"),
	}); err != nil {
		t.Fatal(err)
	}

	handed := addRepeatingWorker(t, root, "handed", linksource.Handed, "manager", "manager", "manager")
	mapped := addRepeatingWorker(t, root, "mapped", linksource.Mapped, "manager", "manager", "manager")
	claimsOther := addRepeatingWorker(t, root, "claims-other", linksource.Handed, "other-manager", "manager", "manager")
	noLink := addRepeatingWorker(t, root, "no-link", linksource.Handed, "manager", "", "manager")
	placedElsewhere := addRepeatingWorker(t, root, "placed-elsewhere", linksource.Handed, "manager", "manager", "other-manager")
	underKeyed := addRepeatingWorker(t, root, "under-keyed", linksource.Handed, "keyed-manager", "keyed-manager", "keyed-manager")

	l, err := ReadLinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(l.Subtree(manager)), sorted(manager, handed, mapped); !reflect.DeepEqual(got, want) {
		t.Errorf("manager's subtree = %v, want %v", got, want)
	}
	if got := keys(l.Subtree(other)); !reflect.DeepEqual(got, []string{other}) {
		t.Errorf("other manager's subtree = %v, want only itself: an unfollowed claim never places a worker", got)
	}
	if got := keys(l.Subtree(keyedManager)); !reflect.DeepEqual(got, []string{keyedManager}) {
		t.Errorf("keyed manager's subtree = %v, want only itself: a record never links a keyed session", got)
	}
	for name, s := range map[string]string{"handed": handed, "mapped": mapped} {
		if !l.HasDispatcher(s) {
			t.Errorf("%s: HasDispatcher = false, want true", name)
		}
	}
	for name, s := range map[string]string{"claims-other": claimsOther, "no-link": noLink, "placed-elsewhere": placedElsewhere, "under-keyed": underKeyed} {
		if l.HasDispatcher(s) {
			t.Errorf("%s: HasDispatcher = true, want false", name)
		}
	}
}
