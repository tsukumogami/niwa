package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The workers the destroy caller tests seed. own and reaped were dispatched
// by manager A, sibling by manager B; reaped has ended and been reaped, so
// only its lineage entry records its instance; bare has neither a mapping
// nor an entry, as an instance made by hand with niwa create.
const (
	destroyOwnInst      = "w-own"
	destroyOwnSession   = "d1d1d1d1-0000-4000-8000-000000000001"
	destroyOwnDispatch  = "d1d1d1d1-0000-4000-8000-0000000000d1"
	destroySibInst      = "w-sib"
	destroySibSession   = "d2d2d2d2-0000-4000-8000-000000000002"
	destroySibDispatch  = "d2d2d2d2-0000-4000-8000-0000000000d2"
	destroyReapInst     = "w-reaped"
	destroyReapSession  = "d3d3d3d3-0000-4000-8000-000000000003"
	destroyReapDispatch = "d3d3d3d3-0000-4000-8000-0000000000d3"
	destroyBareInst     = "w-bare"
)

// managerA is manager A placed by its caller key.
var destroyManagerA = attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceCallerKey}

// destroyCallerFixture is a workspace with managers A and B, and the four
// worker instances above. It returns the root, with the cwd at it, and the
// instances the instance lock was taken for.
func destroyCallerFixture(t *testing.T) (string, *[]string) {
	t.Helper()
	root := destroyTestSetup(t, []string{destroyOwnInst, destroySibInst, destroyReapInst, destroyBareInst})
	chdirTo(t, root)
	seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, callerplace.KeyHash(strings.Repeat("ab", 32)))
	seedLineageManager(t, root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	worker := func(inst, session, dispatch, parent, parentDispatch string, mapped bool) {
		if mapped {
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID:    session,
				InstanceName: inst,
				InstancePath: filepath.Join(root, inst),
				Agent:        string(agent.AgentClaude),
				Ephemeral:    true,
				Origin:       workspace.MappingOriginDispatch,
				DispatchID:   dispatch,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := workspace.CreateLineageEntry(root, lineage.Entry{
			DispatchID:     dispatch,
			Instance:       inst,
			Agent:          "claude",
			Origin:         lineage.OriginDispatch,
			WrittenAt:      "2026-12-18T12:00:00Z",
			SessionID:      session,
			ParentSession:  lineage.Link{ID: parent, Source: linksource.Keyed},
			ParentDispatch: lineage.Link{ID: parentDispatch, Source: linksource.Keyed},
			Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
		}); err != nil {
			t.Fatal(err)
		}
	}
	worker(destroyOwnInst, destroyOwnSession, destroyOwnDispatch, lineageManagerA, lineageManagerADispatch, true)
	worker(destroySibInst, destroySibSession, destroySibDispatch, lineageManagerB, lineageManagerBDispatch, true)
	worker(destroyReapInst, destroyReapSession, destroyReapDispatch, lineageManagerA, lineageManagerADispatch, false)

	prevList, prevLock, prevPlace := removalpass.ListClaudeSessionsFunc, instancelock.TryFunc, destroyPlace
	prevForce, prevKeep, prevJSON := destroyForce, destroyKeepSession, destroyJSON
	t.Cleanup(func() {
		removalpass.ListClaudeSessionsFunc, instancelock.TryFunc, destroyPlace = prevList, prevLock, prevPlace
		destroyForce, destroyKeepSession, destroyJSON = prevForce, prevKeep, prevJSON
	})
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, nil }
	locks := &[]string{}
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
		*locks = append(*locks, filepath.Base(instancePath))
		return func() {}, nil
	}
	destroyKeepSession = true
	destroyJSON = false
	destroyForce = false
	return root, locks
}

// runDestroyAs runs niwa destroy with args, from the cwd, as place.
func runDestroyAs(t *testing.T, place attribution.Attribution, force bool, args ...string) error {
	t.Helper()
	destroyPlace = func(string) attribution.Attribution { return place }
	destroyForce = force
	cmd := destroyCmd
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return runDestroy(cmd, args)
}

// assertDestroyRefused checks destroy refused inst for reason, kept it, took
// no lock for it, and sent a person to a terminal outside any agent session.
func assertDestroyRefused(t *testing.T, root string, locks *[]string, err error, inst, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("destroy removed %s; want it refused", inst)
	}
	if got, _ := refusalReasonAndDetail(err); got != clidoc.ReasonWord(reason) {
		t.Errorf("refusal reason %q, want %q: %v", got, reason, err)
	}
	for _, want := range []string{"niwa destroy " + inst, personOutsideSessions, "nothing was destroyed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q doesn't say %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "claude ") {
		t.Errorf("refusal %q names a claude command", err.Error())
	}
	if _, serr := os.Stat(filepath.Join(root, inst)); serr != nil {
		t.Errorf("instance %s is gone after the refusal: %v", inst, serr)
	}
	for _, l := range *locks {
		if l == inst {
			t.Errorf("the instance lock was taken for %s before the caller was refused", inst)
		}
	}
}

func assertDestroyed(t *testing.T, root string, err error, inst string) {
	t.Helper()
	if err != nil {
		t.Fatalf("destroy of %s refused: %v", inst, err)
	}
	if _, serr := os.Stat(filepath.Join(root, inst)); !os.IsNotExist(serr) {
		t.Errorf("instance %s is still there: %v", inst, serr)
	}
}

// A manager may not destroy a sibling manager's worker's instance, and
// --force is no way past that.
func TestDestroyRefusesASiblingsInstance(t *testing.T) {
	for _, force := range []bool{false, true} {
		root, locks := destroyCallerFixture(t)
		err := runDestroyAs(t, destroyManagerA, force, destroySibInst)
		assertDestroyRefused(t, root, locks, err, destroySibInst, clidoc.ReasonSessionContext)
		if err != nil && !strings.Contains(err.Error(), lineageManagerA) {
			t.Errorf("force=%v: refusal %q doesn't name the calling session", force, err.Error())
		}
	}
}

// A manager destroys its own worker's instance.
func TestDestroyAManagerDestroysItsOwnWorkersInstance(t *testing.T) {
	root, _ := destroyCallerFixture(t)
	assertDestroyed(t, root, runDestroyAs(t, destroyManagerA, false, destroyOwnInst), destroyOwnInst)
}

// A worker that has ended and been reaped keeps its lineage entry, which
// records its instance, so its manager still destroys what is left.
func TestDestroyAManagerDestroysItsReapedWorkersInstance(t *testing.T) {
	root, _ := destroyCallerFixture(t)
	assertDestroyed(t, root, runDestroyAs(t, destroyManagerA, false, destroyReapInst), destroyReapInst)
}

// A reaped worker another manager dispatched is still that manager's: its
// lineage entry places it outside the caller's subtree, so it is refused.
func TestDestroyRefusesASiblingsReapedWorkersInstance(t *testing.T) {
	root, locks := destroyCallerFixture(t)
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     "d4d4d4d4-0000-4000-8000-0000000000d4",
		Instance:       destroyBareInst,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-18T12:00:00Z",
		SessionID:      "d4d4d4d4-0000-4000-8000-000000000004",
		ParentSession:  lineage.Link{ID: lineageManagerB, Source: linksource.Keyed},
		ParentDispatch: lineage.Link{ID: lineageManagerBDispatch, Source: linksource.Keyed},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
	err := runDestroyAs(t, destroyManagerA, true, destroyBareInst)
	assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonSessionContext)
}

// An instance no mapping and no lineage entry records, one made by hand or
// before lineage, has no session to place in anyone's subtree: an agent is
// refused, and a person destroys it.
func TestDestroyRefusesAnAgentAnInstanceWithNoSession(t *testing.T) {
	root, locks := destroyCallerFixture(t)
	err := runDestroyAs(t, destroyManagerA, true, destroyBareInst)
	assertDestroyRefused(t, root, locks, err, destroyBareInst, clidoc.ReasonNotDispatched)
	assertDestroyed(t, root, runDestroyAs(t, suitePerson, false, destroyBareInst), destroyBareInst)
}

// Callers niwa can't place as a person or as a session with a subtree are
// refused before the lock.
func TestDestroyRefusesCallersNiwaCantPlace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		want  string
	}{
		{"unknown", attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}, clidoc.ReasonCallerUnplaced},
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}, clidoc.ReasonUnboundSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, locks := destroyCallerFixture(t)
			err := runDestroyAs(t, tc.place, true, destroyOwnInst)
			assertDestroyRefused(t, root, locks, err, destroyOwnInst, tc.want)
		})
	}
}

// A person destroys any instance, a sibling's included.
func TestDestroyAPersonDestroysAnyInstance(t *testing.T) {
	root, _ := destroyCallerFixture(t)
	assertDestroyed(t, root, runDestroyAs(t, suitePerson, false, destroySibInst), destroySibInst)
}

// Destroying the whole workspace is a person's: an agent is refused
// --workspace, and the no-instance destroy that removes the root, and
// nothing goes.
func TestDestroyWorkspaceIsAPersonsOnly(t *testing.T) {
	root, _ := destroyCallerFixture(t)
	prevWS, prevConfirm := destroyWorkspace, destroyConfirm
	t.Cleanup(func() { destroyWorkspace, destroyConfirm = prevWS, prevConfirm })
	destroyWorkspace, destroyConfirm = true, "testws"
	err := runDestroyAs(t, destroyManagerA, false)
	destroyWorkspace, destroyConfirm = false, ""
	if err == nil || !strings.Contains(err.Error(), personTerminal) {
		t.Fatalf("an agent's --workspace wasn't refused for a person: %v", err)
	}
	if _, serr := os.Stat(root); serr != nil {
		t.Fatalf("the workspace root is gone: %v", serr)
	}

	empty := destroyTestSetup(t, nil)
	chdirTo(t, empty)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(empty)) })
	err = runDestroyAs(t, destroyManagerA, false)
	if err == nil || !strings.Contains(err.Error(), personTerminal) {
		t.Fatalf("an agent's destroy of an empty workspace wasn't refused for a person: %v", err)
	}
	if _, serr := os.Stat(empty); serr != nil {
		t.Fatalf("the empty workspace root is gone: %v", serr)
	}
}
