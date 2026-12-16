package cli

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A coordinator at the workspace root that dispatches with --parent-from
// naming its own instance must be able to retire what it dispatched. These
// tests pin when the anchored parent dispatch link is keyed: only when a
// caller key bound the caller and that session's own mapping names the same
// dispatch the anchor does. Every other anchor stays handed.

// anchorOtherDispatchID is the dispatch of an instance that isn't the
// caller's.
const anchorOtherDispatchID = "3c3c3c3c-3333-4333-8333-3c3c3c3c3c3c"

// anchorWorkerSession is the session id the tests file the dispatched
// worker's mapping under, as its SessionStart would.
const anchorWorkerSession = "a7a7a7a7-7777-4777-8777-a7a7a7a7a7a7"

// recordWithDispatch is a valid v1 record whose dispatch id is id.
func recordWithDispatch(t *testing.T, id string) string {
	t.Helper()
	rec, err := authority.Resolve(authority.Policy{}, authority.Request{})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = id
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDispatchLineage_AnchoredParentFromAKeyBoundCaller(t *testing.T) {
	cases := []struct {
		name string
		// anchor returns the instance --parent-from names.
		anchor     func(t *testing.T, root string) string
		key        string
		wantParent lineage.Link
		// inSubtree: the worker is in the caller's dispatch subtree, which
		// is what lets the caller retire it.
		inSubtree bool
	}{
		{"anchor is the caller's own instance", func(t *testing.T, root string) string {
			return filepath.Join(root, "test-ws-caller")
		}, callerTestKey, lineage.Link{ID: parentDispatchID, Source: lineage.SourceKeyed}, true},
		{"anchor is an instance of another dispatch", func(t *testing.T, root string) string {
			return installedInstance(t, root, "test-ws-third", recordWithDispatch(t, anchorOtherDispatchID))
		}, callerTestKey, lineage.Link{ID: anchorOtherDispatchID, Source: lineage.SourceHanded}, false},
		{"caller with no key", func(t *testing.T, root string) string {
			return filepath.Join(root, "test-ws-caller")
		}, "", lineage.Link{ID: parentDispatchID, Source: lineage.SourceHanded}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, keyedPrincipalHost)
			twoDispatchedSessions(t, root)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", tc.key)
			dispatchParentFrom, dispatchParentFromSet = tc.anchor(t, root), true
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			e := dispatchedEntry(t, root, f).Parsed.Entry
			if e.ParentDispatch != tc.wantParent {
				t.Errorf("parent_dispatch = %+v, want %+v", e.ParentDispatch, tc.wantParent)
			}
			if lineage.IsObserved(e.ParentDispatch.Source) {
				t.Errorf("an anchored parent dispatch reads as observed: %+v", e.ParentDispatch)
			}
			// The authority record still says where the id came from.
			rec := readRecord(t, f)
			if rec.ParentDispatchID != e.ParentDispatch.ID || rec.ParentDispatchSource != authority.ParentSourceAnchor {
				t.Errorf("record parent dispatch = %q (%q), want %q (%q)", rec.ParentDispatchID, rec.ParentDispatchSource, e.ParentDispatch.ID, authority.ParentSourceAnchor)
			}
			// File the worker's mapping, as its SessionStart would, and ask
			// the subtree retire asks.
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: anchorWorkerSession, InstanceName: "test-ws-worker", InstancePath: filepath.Join(root, "test-ws-worker"),
				DispatchID: rec.DispatchID, Created: time.Now().UTC(), Origin: workspace.MappingOriginDispatch,
			}); err != nil {
				t.Fatal(err)
			}
			// Dispatch's reap removed the caller's mapping, since no live
			// session holds it in this test; a running coordinator keeps it.
			keyedMapping(t, root, callerSessionID, filepath.Join(root, "test-ws-caller"), callerTestKey)
			sub, err := callerplace.Subtree(root, callerSessionID)
			if err != nil {
				t.Fatal(err)
			}
			if sub[anchorWorkerSession] != tc.inSubtree {
				t.Errorf("worker in the caller's subtree = %v, want %v (parent_dispatch %+v)", sub[anchorWorkerSession], tc.inSubtree, e.ParentDispatch)
			}
		})
	}
}
