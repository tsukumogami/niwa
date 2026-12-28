package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The policies a role change moves between. Every one declares the whole
// ceiling unless it says otherwise.
const (
	policyBefore   = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n[authority.roles.coordinator]\nauthorities = [\"merge-pr\", \"close-issue\"]\n"
	policyWidened  = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n[authority.roles.coordinator]\nauthorities = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n"
	policyNarrowed = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n\n[authority.roles.coordinator]\nauthorities = [\"merge-pr\"]\n"
	policyNoRole   = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n"
	policyCeiling  = "[authority]\nceiling = [\"close-issue\"]\n\n[authority.roles.coordinator]\nauthorities = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n"
)

// The dispatches of a test lineage, root first.
const (
	dispatchA = "a0a0a0a0-a0a0-4a0a-8a0a-a0a0a0a0a0a0"
	dispatchB = "b0b0b0b0-b0b0-4b0b-8b0b-b0b0b0b0b0b0"
	dispatchC = "c0c0c0c0-c0c0-4c0c-8c0c-c0c0c0c0c0c0"
	sessionB  = "b1b1b1b1-b1b1-4b1b-8b1b-b1b1b1b1b1b1"
	sessionC  = "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1"
)

func setPolicy(t *testing.T, w *showWorkspace, body string) {
	t.Helper()
	writeShowFile(t, filepath.Join(w.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n"+body, 0o644)
}

// writeEntry writes dispatchID's lineage entry, naming instance, with the
// parent links given.
func writeEntry(t *testing.T, root, dispatchID, instance string, parentSession, parentDispatch lineage.Link) {
	t.Helper()
	e := lineage.Entry{
		DispatchID:     dispatchID,
		Instance:       instance,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-10-26T05:00:00Z",
		ParentSession:  parentSession,
		ParentDispatch: parentDispatch,
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}
	if err := workspace.CreateLineageEntry(root, e); err != nil {
		t.Fatal(err)
	}
}

var noLink = lineage.Link{Source: lineage.SourceNone}

// coordinatorRecord is a record dispatched with --role coordinator while the
// role named merge-pr and close-issue, with --grant adding the authorities
// in grants, and the parent link given.
func coordinatorRecord(dispatchID, parentID, parentSource string, grants ...authority.Authority) authority.Record {
	rec := showRecord(dispatchID, authority.Autonomous, authority.LayerWorkspace)
	rec.ParentDispatchID, rec.ParentDispatchSource = parentID, parentSource
	rec.Roles = []string{"coordinator"}
	byFlag := map[authority.Authority]bool{}
	for _, g := range grants {
		byFlag[g] = true
	}
	for _, a := range []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease} {
		var sources []authority.Source
		if byFlag[a] {
			sources = append(sources, authority.SourceDispatch)
		}
		if a != authority.CutRelease {
			sources = append(sources, authority.RoleSource("coordinator"))
		}
		if len(sources) > 0 {
			rec.Grant = append(rec.Grant, authority.GrantEntry{Authority: a, Sources: sources})
		}
	}
	return rec
}

// rootCoordinator is one instance dispatched from an operator's terminal at
// the workspace root (no dispatcher), bound to sessionC.
func rootCoordinator(t *testing.T, grants ...authority.Authority) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, policyBefore)
	inst := w.instance(t, "ws-c")
	writeShowRecord(t, inst, coordinatorRecord(dispatchC, "", authority.ParentSourceNone, grants...))
	writeEntry(t, w.root, dispatchC, "ws-c", noLink, noLink)
	checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
	return w, inst
}

func grantLine(t *testing.T, inst string) string {
	t.Helper()
	r := runAuthorityCmd(t, inst, "check", "--session", sessionC, "-C", inst).mustSucceed(t)
	for _, line := range splitLines(r.stdout) {
		if len(line) > 7 && line[:7] == "grant: " {
			return line
		}
	}
	t.Fatalf("no grant line in\n%s", r.stdout)
	return ""
}

func TestCheckResolvesTheGrantAgainstTheCurrentPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, policy, want string
	}{
		{"unchanged", policyBefore, "grant: merge-pr (dispatch, role coordinator), close-issue (role coordinator)"},
		{"a widened role reaches the running session", policyWidened, "grant: merge-pr (dispatch, role coordinator), close-issue (role coordinator), cut-release (role coordinator)"},
		{"a narrowed role takes effect", policyNarrowed, "grant: merge-pr (dispatch, role coordinator)"},
		{"a removed role grants nothing and --grant stays", policyNoRole, "grant: merge-pr (dispatch)"},
		{"a narrowed ceiling caps --grant too", policyCeiling, "grant: close-issue (role coordinator)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := rootCoordinator(t, authority.MergePR)
			setPolicy(t, w, tc.policy)
			if got := grantLine(t, inst); got != tc.want {
				t.Errorf("%s\nwant %s", got, tc.want)
			}
		})
	}
}

// childOf adds instance ws-c, dispatched from inside parent's instance with
// --role coordinator and --grant grants, bound to sessionC.
func childOf(t *testing.T, w *showWorkspace, parentID string, grants ...authority.Authority) string {
	t.Helper()
	inst := w.instance(t, "ws-c")
	writeShowRecord(t, inst, coordinatorRecord(dispatchC, parentID, authority.ParentSourceCwd, grants...))
	writeEntry(t, w.root, dispatchC, "ws-c", noLink, lineage.Link{ID: parentID, Source: lineage.SourceObserved})
	checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
	return inst
}

func TestCheckCapsTheGrantByAParentNarrowerThanTheRole(t *testing.T) {
	w := newShowWorkspace(t, policyBefore)
	parent := w.instance(t, "ws-b")
	writeShowRecord(t, parent, showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	writeEntry(t, w.root, dispatchB, "ws-b", noLink, noLink)
	inst := childOf(t, w, dispatchB)
	setPolicy(t, w, policyWidened)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
		t.Errorf("%s\nwant %s: the parent holds only merge-pr", got, want)
	}
}

// A dispatcher that rewrites its own instance copy to hold more than
// dispatch gave it widens nothing below it: its children are capped by the
// copy of its record at the workspace root.
func TestCheckIgnoresADispatchersEditedInstanceCopy(t *testing.T) {
	w := newShowWorkspace(t, policyBefore)
	parent := w.instance(t, "ws-b")
	writeShowRecord(t, parent, showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	writeEntry(t, w.root, dispatchB, "ws-b", noLink, noLink)
	inst := childOf(t, w, dispatchB)
	setPolicy(t, w, policyWidened)
	writeInstanceCopy(t, parent, showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace,
		authority.MergePR, authority.CloseIssue, authority.CutRelease))
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
		t.Errorf("%s\nwant %s: the dispatcher's root copy holds only merge-pr", got, want)
	}
}

func TestCheckFollowsTheParentsCurrentGrant(t *testing.T) {
	w := newShowWorkspace(t, policyBefore)
	parent := w.instance(t, "ws-b")
	writeShowRecord(t, parent, coordinatorRecord(dispatchB, "", authority.ParentSourceNone))
	writeEntry(t, w.root, dispatchB, "ws-b", noLink, noLink)
	inst := childOf(t, w, dispatchB, authority.CloseIssue)

	setPolicy(t, w, policyWidened)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (dispatch, role coordinator), cut-release (role coordinator)"; got != want {
		t.Errorf("widened:\n%s\nwant %s", got, want)
	}
	// The parent loses close-issue with the role, so the child loses it too,
	// --grant and all.
	setPolicy(t, w, policyNarrowed)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
		t.Errorf("narrowed:\n%s\nwant %s", got, want)
	}
}

func TestCheckReadsAnOldRecordAgainstTheCurrentPolicy(t *testing.T) {
	// A record as niwa 0.38.0 wrote it, from the root with no dispatcher.
	w := newShowWorkspace(t, policyWidened)
	inst := w.instance(t, "ws-c")
	writeRawRecord(t, inst, `{
  "schema": "niwa.authority.record/v1",
  "record": true,
  "dispatch_id": "`+dispatchC+`",
  "parent_session_id": "",
  "parent_dispatch_id": "",
  "parent_dispatch_source": "none",
  "parent_session_source": "none",
  "principal": {"name": "", "source": "none", "trust": "observed"},
  "level": "autonomous",
  "level_source": "workspace",
  "level_ceiling": "autonomous",
  "level_ceiling_source": "workspace",
  "grant_ceiling": ["merge-pr", "close-issue"],
  "grant_ceiling_source": "workspace",
  "roles": ["coordinator"],
  "grant": [
    {"authority": "merge-pr", "sources": ["role:coordinator"]},
    {"authority": "close-issue", "sources": ["role:coordinator"]}
  ],
  "unknown_grant": []
}
`)
	writeEntry(t, w.root, dispatchC, "ws-c", noLink, noLink)
	checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (role coordinator), cut-release (role coordinator)"; got != want {
		t.Errorf("widened:\n%s\nwant %s", got, want)
	}
	setPolicy(t, w, policyNarrowed)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
		t.Errorf("narrowed:\n%s\nwant %s", got, want)
	}
}

func TestCheckFailsTheLookupWhenThePolicyCantBeLoaded(t *testing.T) {
	w, inst := rootCoordinator(t)
	writeShowFile(t, filepath.Join(w.root, ".niwa", "workspace.toml"), "[workspace\n", 0o644)
	r := runAuthorityCmd(t, inst, "check", "--json", "--session", sessionC, "-C", inst).mustFail(t, 1)
	if r.stdout != "" {
		t.Errorf("a failed policy load printed an answer:\n%s", r.stdout)
	}
}

func TestCheckLookupFailuresCapAtTheRecordedGrant(t *testing.T) {
	const recorded = "grant: merge-pr (role coordinator), close-issue (role coordinator)"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, w *showWorkspace) string
	}{
		{"the dispatcher's record can't be read", func(t *testing.T, w *showWorkspace) string {
			parent := w.instance(t, "ws-b")
			writeRawRecord(t, parent, "{not json")
			writeEntry(t, w.root, dispatchB, "ws-b", noLink, noLink)
			return childOf(t, w, dispatchB)
		}},
		{"the dispatcher's instance holds another dispatch's record", func(t *testing.T, w *showWorkspace) string {
			parent := w.instance(t, "ws-b")
			writeShowRecord(t, parent, coordinatorRecord(dispatchA, "", authority.ParentSourceNone))
			writeEntry(t, w.root, dispatchB, "ws-b", noLink, noLink)
			return childOf(t, w, dispatchB)
		}},
		{"the session's own lineage entry is missing", func(t *testing.T, w *showWorkspace) string {
			inst := w.instance(t, "ws-c")
			writeShowRecord(t, inst, coordinatorRecord(dispatchC, "", authority.ParentSourceNone))
			checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
			return inst
		}},
		{"the record and the entry name different parents", func(t *testing.T, w *showWorkspace) string {
			inst := w.instance(t, "ws-c")
			writeShowRecord(t, inst, coordinatorRecord(dispatchC, dispatchB, authority.ParentSourceCwd))
			writeEntry(t, w.root, dispatchC, "ws-c", noLink, lineage.Link{ID: dispatchA, Source: lineage.SourceObserved})
			checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
			return inst
		}},
		{"dispatched inside an instance that had lost its record", func(t *testing.T, w *showWorkspace) string {
			inst := w.instance(t, "ws-c")
			writeShowRecord(t, inst, coordinatorRecord(dispatchC, "", authority.ParentSourceNone))
			writeEntry(t, w.root, dispatchC, "ws-c", lineage.Link{ID: sessionB, Source: lineage.SourceObserved}, noLink)
			checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
			return inst
		}},
		{"the lineage is a cycle", func(t *testing.T, w *showWorkspace) string {
			parent := w.instance(t, "ws-b")
			writeShowRecord(t, parent, coordinatorRecord(dispatchB, dispatchC, authority.ParentSourceCwd))
			writeEntry(t, w.root, dispatchB, "ws-b", noLink, lineage.Link{ID: dispatchC, Source: lineage.SourceObserved})
			return childOf(t, w, dispatchB)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, policyBefore)
			inst := tc.setup(t, w)
			// Widened, the failed lookup keeps the session at what it was
			// granted; narrowed, it still narrows.
			setPolicy(t, w, policyWidened)
			if got := grantLine(t, inst); got != recorded {
				t.Errorf("widened:\n%s\nwant %s", got, recorded)
			}
			setPolicy(t, w, policyNarrowed)
			if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
				t.Errorf("narrowed:\n%s\nwant %s", got, want)
			}
		})
	}
}

// reapedChain builds a coordinator lineage A -> B -> C, each dispatched with
// --role coordinator while the role named merge-pr and close-issue: A from an
// operator's terminal at the workspace root, B by A and C by B, each from
// the root with --parent-from its dispatcher's instance. A and B have been
// reaped: their instances and session mappings are gone, their lineage
// entries kept, and no copies of their records, which a test adds when it
// wants them. C runs, bound to sessionC.
func reapedChain(t *testing.T) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, policyBefore)
	const sessionA = "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
	writeEntry(t, w.root, dispatchA, "ws-a", noLink, noLink)
	writeEntry(t, w.root, dispatchB, "ws-b",
		lineage.Link{ID: sessionA, Source: lineage.SourceHanded}, lineage.Link{ID: dispatchA, Source: lineage.SourceHanded})
	inst := w.instance(t, "ws-c")
	writeShowRecord(t, inst, coordinatorRecord(dispatchC, dispatchB, authority.ParentSourceAnchor))
	writeEntry(t, w.root, dispatchC, "ws-c",
		lineage.Link{ID: sessionB, Source: lineage.SourceHanded}, lineage.Link{ID: dispatchB, Source: lineage.SourceHanded})
	checkMapping(t, w.root, sessionC, inst, workspace.MappingOriginDispatch, dispatchC)
	return w, inst
}

// capUnder runs dispatcherCap as resolveDispatchAuthority does, against the
// workspace's own policy.
func capUnder(t *testing.T, w *showWorkspace, dir, sessionVar string) (*authority.DispatcherCap, authority.Policy) {
	t.Helper()
	policy, _, err := loadAuthorityPolicy(w.root)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, cwdInstance, cwdInInstance, err := dispatchParent(dir, w.root)
	if err != nil {
		t.Fatal(err)
	}
	grants, records := authcheck.GrantResolver{Root: w.root, Policy: policy}, &dispatchRecords{root: w.root}
	anchored, err := instanceCap(grants, records, parent, cwdInstance, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	cap, err := dispatcherCap(grants, records, sessionVar, anchored, cwdInInstance)
	if err != nil {
		t.Fatal(err)
	}
	return cap, policy
}

func TestReapedCoordinatorChainTakesAWidenedRole(t *testing.T) {
	for _, copies := range []bool{true, false} {
		name := "with copies"
		if !copies {
			name = "with no copies, as an older niwa left them"
		}
		t.Run(name, func(t *testing.T) { reapedChainTakesAWidenedRole(t, copies) })
	}
}

func reapedChainTakesAWidenedRole(t *testing.T, copies bool) {
	resetParentFrom(t)
	w, inst := reapedChain(t)
	if copies {
		writeCopy(t, w.root, coordinatorRecord(dispatchA, "", authority.ParentSourceNone))
		writeCopy(t, w.root, coordinatorRecord(dispatchB, dispatchA, authority.ParentSourceAnchor))
	}
	setPolicy(t, w, policyWidened)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (role coordinator), cut-release (role coordinator)"; got != want {
		t.Errorf("C reads\n%s\nwant %s", got, want)
	}

	// C dispatches D with the widened role, from inside its instance and
	// from the root as its own session.
	for _, tc := range []struct{ name, dir, sessionVar string }{
		{"from inside C's instance", inst, ""},
		{"from the root as C's session", w.root, sessionC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cap, policy := capUnder(t, w, tc.dir, tc.sessionVar)
			child, err := authority.Resolve(policy, authority.Request{Roles: []string{"coordinator"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authority.CapByDispatcher(child, authority.Request{Roles: []string{"coordinator"}}, cap); err != nil {
				t.Errorf("D was refused: %v", err)
			}
		})
	}
}

func TestDispatchCapFollowsANarrowedRole(t *testing.T) {
	resetParentFrom(t)
	w, inst := rootCoordinator(t)
	setPolicy(t, w, policyNarrowed)
	cap, policy := capUnder(t, w, inst, "")
	child, err := authority.Resolve(policy, authority.Request{Grants: []authority.Authority{authority.CloseIssue}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authority.CapByDispatcher(child, authority.Request{Grants: []authority.Authority{authority.CloseIssue}}, cap); err == nil {
		t.Error("a child got close-issue from a dispatcher whose role no longer names it")
	}
}

// writeCopy keeps rec's copy at the workspace root, as dispatch does.
func writeCopy(t *testing.T, root string, rec authority.Record) {
	t.Helper()
	if err := workspace.WriteAuthorityCopy(root, rec); err != nil {
		t.Fatal(err)
	}
}

func TestReapedDispatcherIsResolvedFromItsCopy(t *testing.T) {
	// A, with the role, dispatched B with --grant merge-pr,close-issue and no
	// role; B dispatched C with the role. Both are reaped, their copies kept.
	// Widening the role can't give C what B never held.
	w, inst := reapedChain(t)
	writeCopy(t, w.root, coordinatorRecord(dispatchA, "", authority.ParentSourceNone))
	b := showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue)
	b.ParentDispatchID, b.ParentDispatchSource = dispatchA, authority.ParentSourceAnchor
	writeCopy(t, w.root, b)
	setPolicy(t, w, policyWidened)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (role coordinator)"; got != want {
		t.Errorf("C reads\n%s\nwant %s: B never held cut-release", got, want)
	}

	// With the role on B too, the widened role reaches C through the copies.
	writeCopy(t, w.root, coordinatorRecord(dispatchB, dispatchA, authority.ParentSourceAnchor))
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (role coordinator), cut-release (role coordinator)"; got != want {
		t.Errorf("C reads\n%s\nwant %s", got, want)
	}

	// A narrowing on the way up reaches C as well.
	setPolicy(t, w, policyNarrowed)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator)"; got != want {
		t.Errorf("C reads\n%s\nwant %s", got, want)
	}
}

func TestReapedDispatcherWithAnUnreadableCopyCapsAtTheRecordedGrant(t *testing.T) {
	w, inst := reapedChain(t)
	writeShowFile(t, workspace.AuthorityCopyPath(w.root, dispatchB), "{not json", 0o600)
	setPolicy(t, w, policyWidened)
	if got, want := grantLine(t, inst), "grant: merge-pr (role coordinator), close-issue (role coordinator)"; got != want {
		t.Errorf("C reads\n%s\nwant %s", got, want)
	}
}

func TestDispatchKeepsACopyOfTheRecordAtTheRoot(t *testing.T) {
	root, f := authorityWorkspace(t, r8aExample, "")
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	rec := readRecord(t, f)
	stored, err := os.ReadFile(workspace.AuthorityRecordPath(f.instancePath))
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(workspace.AuthorityCopyPath(root, rec.DispatchID))
	if err != nil {
		t.Fatalf("no copy of the record at the root: %v", err)
	}
	if !bytes.Equal(stored, copied) {
		t.Errorf("the copy differs from the record:\n%s\nwant\n%s", copied, stored)
	}
}

func TestDispatchRollbackRemovesTheCopy(t *testing.T) {
	root, _ := authorityWorkspace(t, r8aExample, "")
	prev := launchreg.CreateLineageEntry
	launchreg.CreateLineageEntry = func(string, lineage.Entry) error { return errors.New("no space left on device") }
	t.Cleanup(func() { launchreg.CreateLineageEntry = prev })
	if _, _, err := runDispatchCmd(t, "do a thing"); err == nil {
		t.Fatal("dispatch succeeded with the lineage write failing")
	}
	entries, err := os.ReadDir(filepath.Join(root, workspace.AuthorityCopyDirName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the rollback left %d copies behind", len(entries))
	}
}

func TestPassableIsEmptyWhenTheCarriersDispatcherIsGone(t *testing.T) {
	// A dispatched B with --pass-on merge-pr; A's instance is gone with no
	// copy kept and no dispatchers of its own, so nothing bounds B's right:
	// B passes nothing on, and reading it doesn't fail.
	w := newShowWorkspace(t, policyBefore)
	writeEntry(t, w.root, dispatchA, "ws-a", noLink, noLink)
	writeEntry(t, w.root, dispatchB, "ws-b", noLink, lineage.Link{ID: dispatchA, Source: lineage.SourceHanded})
	inst := w.instance(t, "ws-b")
	b := showRecord(dispatchB, authority.Autonomous, authority.LayerWorkspace)
	b.ParentDispatchID, b.ParentDispatchSource = dispatchA, authority.ParentSourceAnchor
	b.PassOn = []authority.PassOnEntry{{Authority: authority.MergePR, Since: "2026-12-16T00:00:00Z"}}
	writeShowRecord(t, inst, b)
	writeCopy(t, w.root, b)
	policy, _, err := loadAuthorityPolicy(w.root)
	if err != nil {
		t.Fatal(err)
	}
	r := authcheck.GrantResolver{Root: w.root, Policy: policy}
	if _, ok := r.Held(dispatchA, map[string]bool{}); !ok {
		t.Skip("held no longer reads a gone dispatcher as found")
	}
	if got := r.Passable(dispatchB, map[string]bool{}); len(got) != 0 {
		t.Errorf("passable = %v, want nothing while the dispatcher's share can't be read", got)
	}
}

// The dispatches of a pass-on lineage: a carrier K, its worker, the worker's
// grandchild, and a holder that holds merge-pr outright.
const (
	dispatchK      = "d0d0d0d0-d0d0-4d0d-8d0d-d0d0d0d0d0d0"
	dispatchW      = "e0e0e0e0-e0e0-4e0e-8e0e-e0e0e0e0e0e0"
	dispatchG      = "f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f0f0"
	dispatchH      = "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1"
	sessionH       = "a2a2a2a2-a2a2-4a2a-8a2a-a2a2a2a2a2a2"
	passOnSinceFix = "2026-12-16T00:00:00Z"
)

// passOnDispatch writes dispatch id's record in instance inst and its copy
// at the root, with its lineage entry: parent is its parent dispatch ("" for
// none, linked as observed), grant the authorities it was granted with the
// source given, and passOn the right it carries.
func passOnDispatch(t *testing.T, w *showWorkspace, id, inst, parent string, src authority.Source, grant []authority.Authority, passOn ...authority.Authority) authority.Record {
	t.Helper()
	rec := showRecord(id, authority.Autonomous, authority.LayerWorkspace)
	link := noLink
	if parent != "" {
		rec.ParentDispatchID, rec.ParentDispatchSource = parent, authority.ParentSourceCwd
		link = lineage.Link{ID: parent, Source: lineage.SourceObserved}
	}
	for _, a := range grant {
		rec.Grant = append(rec.Grant, authority.GrantEntry{Authority: a, Sources: []authority.Source{src}})
	}
	for _, a := range passOn {
		rec.PassOn = append(rec.PassOn, authority.PassOnEntry{Authority: a, Since: passOnSinceFix})
	}
	writeShowRecord(t, w.instance(t, inst), rec)
	writeCopy(t, w.root, rec)
	writeEntry(t, w.root, id, inst, noLink, link)
	return rec
}

func passOnResolver(t *testing.T, w *showWorkspace) authcheck.GrantResolver {
	t.Helper()
	policy, _, err := loadAuthorityPolicy(w.root)
	if err != nil {
		t.Fatal(err)
	}
	return authcheck.GrantResolver{Root: w.root, Policy: policy}
}

// grantSources is what the resolver says rec's dispatch holds, as
// "authority(source,source)" items.
func grantSources(r authcheck.GrantResolver, rec authority.Record) []string {
	var out []string
	for _, g := range r.Grant(rec) {
		s := string(g.Authority) + "("
		for i, src := range g.Sources {
			if i > 0 {
				s += ","
			}
			s += string(src)
		}
		out = append(out, s+")")
	}
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPassedAuthorityReachesTheGrandchildThroughTheLineage(t *testing.T) {
	// K carries the right to pass merge-pr on and holds nothing; W, its
	// worker, holds merge-pr through the right; G, W's child, was given it
	// onward. G holds it as pass-on:lineage, and W carries no right itself.
	w := newShowWorkspace(t, policyBefore)
	passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, nil, authority.MergePR)
	worker := passOnDispatch(t, w, dispatchW, "ws-w", dispatchK, authority.SourcePassOnDispatcher, []authority.Authority{authority.MergePR})
	grandchild := passOnDispatch(t, w, dispatchG, "ws-g", dispatchW, authority.SourcePassOnLineage, []authority.Authority{authority.MergePR})
	r := passOnResolver(t, w)

	if got, want := grantSources(r, worker), []string{"merge-pr(pass-on:dispatcher)"}; !sameStrings(got, want) {
		t.Errorf("the worker holds %v, want %v", got, want)
	}
	if got, want := grantSources(r, grandchild), []string{"merge-pr(pass-on:lineage)"}; !sameStrings(got, want) {
		t.Errorf("the grandchild holds %v, want %v", got, want)
	}
	if got := r.Passable(dispatchW, map[string]bool{}); len(got) != 0 {
		t.Errorf("the worker may pass on %v, want nothing: the right is one hop", got)
	}
	share, ok := r.ChildShare(dispatchW, map[string]bool{})
	if !ok || share == nil || len(share.PassOn) != 0 || !sameStrings(authorityStrings(share.Derived), []string{"merge-pr"}) {
		t.Errorf("the worker's share for its child is %+v (ok %v), want merge-pr held as derived and nothing passed on", share, ok)
	}

	// The carrier's root copy loses the right: neither holds merge-pr on
	// the next read, and nothing is written to either.
	k, _, err := workspace.ReadAuthorityCopy(w.root, dispatchK)
	if err != nil {
		t.Fatal(err)
	}
	k.PassOn = []authority.PassOnEntry{}
	writeCopy(t, w.root, k)
	if got := grantSources(r, worker); len(got) != 0 {
		t.Errorf("the worker still holds %v after the carrier lost the right", got)
	}
	if got := grantSources(r, grandchild); len(got) != 0 {
		t.Errorf("the grandchild still holds %v after the carrier lost the right", got)
	}
}

func TestTwoDispatchersHoldingAndPassingOnAllowTheAuthority(t *testing.T) {
	// The child C was dispatched with --parent-from K's instance by the
	// session of H: K (its parent link) carries the right to pass merge-pr
	// on, H holds merge-pr outright. Together they allow it, as passed.
	for _, tc := range []struct {
		name          string
		kPassOn       []authority.Authority
		hGrant        []authority.Authority
		want          []string
		wantPassOnCap []string
	}{
		{"one holds and one carries", []authority.Authority{authority.MergePR}, []authority.Authority{authority.MergePR}, []string{"merge-pr(pass-on:dispatcher)"}, []string{"merge-pr"}},
		{"the carrier alone, the holder lacking it", []authority.Authority{authority.MergePR}, nil, nil, nil},
		{"the holder alone, the carrier lacking the right", nil, []authority.Authority{authority.MergePR}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newShowWorkspace(t, policyBefore)
			passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, nil, tc.kPassOn...)
			h := passOnDispatch(t, w, dispatchH, "ws-h", "", authority.SourceDispatch, tc.hGrant)
			checkMapping(t, w.root, sessionH, filepath.Join(w.root, "ws-h"), workspace.MappingOriginDispatch, h.DispatchID)

			rec := showRecord(dispatchC, authority.Autonomous, authority.LayerWorkspace)
			rec.ParentDispatchID, rec.ParentDispatchSource = dispatchK, authority.ParentSourceAnchor
			rec.ParentSessionID = sessionH
			rec.Grant = []authority.GrantEntry{{Authority: authority.MergePR, Sources: []authority.Source{authority.SourcePassOnDispatcher}}}
			writeShowRecord(t, w.instance(t, "ws-c"), rec)
			writeCopy(t, w.root, rec)
			writeEntry(t, w.root, dispatchC, "ws-c", lineage.Link{ID: sessionH, Source: lineage.SourceHanded}, lineage.Link{ID: dispatchK, Source: lineage.SourceObserved})
			r := passOnResolver(t, w)

			if got := grantSources(r, rec); !sameStrings(got, tc.want) {
				t.Errorf("the child holds %v, want %v", got, tc.want)
			}
			cap, ok := r.DispatchersCap(dispatchC, &rec, map[string]bool{})
			if !ok || cap == nil {
				t.Fatalf("dispatchersCap = %+v, %v", cap, ok)
			}
			if got := authorityStrings(cap.PassOn); !sameStrings(got, tc.wantPassOnCap) {
				t.Errorf("the combined cap passes on %v, want %v", got, tc.wantPassOnCap)
			}
			if len(cap.Held) != 0 {
				t.Errorf("the combined cap holds %v, want nothing: only one dispatcher holds merge-pr", cap.Held)
			}
		})
	}
}

func TestChangeBoundsCountWhatTheDispatcherPassesOn(t *testing.T) {
	// K carries the right to pass merge-pr on and holds nothing; W is its
	// child with no grant. A grant addition is bounded by what K holds or
	// passes on to W; a right given is bounded by what K holds itself.
	w := newShowWorkspace(t, policyBefore)
	passOnDispatch(t, w, dispatchK, "ws-k", "", authority.SourceDispatch, nil, authority.MergePR)
	worker := passOnDispatch(t, w, dispatchW, "ws-w", dispatchK, authority.SourceDispatch, nil)
	r := passOnResolver(t, w)

	d := r.DispatcherShare(worker)
	if len(d.Held) != 0 || !sameStrings(authorityStrings(d.PassOn), []string{"merge-pr"}) {
		t.Errorf("dispatcherShare = held %v, passes on %v; want nothing held and merge-pr passed on", d.Held, d.PassOn)
	}
	right := r.RightDispatcherShare(worker)
	if len(right.Held) != 0 || len(right.PassOn) != 0 {
		t.Errorf("rightDispatcherShare = held %v, passes on %v; want nothing: the right never bounds itself", right.Held, right.PassOn)
	}
	c := r.ChangerShare("k-session", dispatchK, worker)
	if len(c.Held) != 0 || !sameStrings(authorityStrings(c.PassOn), []string{"merge-pr"}) {
		t.Errorf("changerShare = held %v, passes on %v; want merge-pr passed on", c.Held, c.PassOn)
	}
	if got := authority.AdditionSources([]authority.Authority{authority.MergePR}, d); got[authority.MergePR] != authority.SourcePassOnDispatcher {
		t.Errorf("an addition of merge-pr is recorded as %v, want pass-on:dispatcher", got)
	}

	// A session whose parent link doesn't name K takes nothing K passes on.
	other := worker
	other.DispatchID = dispatchG
	other.ParentDispatchID = dispatchH
	if c := r.ChangerShare("k-session", dispatchK, other); len(c.PassOn) != 0 {
		t.Errorf("changerShare for a session K didn't dispatch passes on %v, want nothing", c.PassOn)
	}
}

func authorityStrings(list []authority.Authority) []string {
	var out []string
	for _, a := range list {
		out = append(out, string(a))
	}
	return out
}
