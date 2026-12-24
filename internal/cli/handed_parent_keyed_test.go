package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A manager with a caller key that dispatched a worker with --parent-from
// naming its own instance, before dispatch recorded such a link as keyed,
// left a lineage entry whose parent session is keyed and whose parent
// dispatch is handed. These tests run each command that reads the dispatch
// subtree against such an entry. Manager B dispatched the workers; manager A
// is another keyed manager, which dispatched none of them.

// handedOtherKey is manager A's caller key in these tests.
var handedOtherKey = strings.Repeat("ab", 32)

// asOlderHandedEntry rewrites the lineage entry of dispatch as an older
// dispatch left it for a worker parentSession dispatched with --parent-from:
// the parent session keyed and the parent dispatch handed. The parent
// dispatch id stays the one the entry names.
func asOlderHandedEntry(t *testing.T, root, dispatch, parentSession string) {
	t.Helper()
	stored, found, err := workspace.ReadLineageEntry(root, dispatch)
	if err != nil || !found {
		t.Fatalf("lineage entry of %s: found %v, %v", dispatch, found, err)
	}
	e := stored.Parsed.Entry
	e.ParentSession = lineage.Link{ID: parentSession, Source: linksource.Keyed}
	e.ParentDispatch.Source = linksource.Handed
	if err := os.Remove(filepath.Join(workspace.LineageDir(root), dispatch+".json")); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CreateLineageEntry(root, e); err != nil {
		t.Fatal(err)
	}
}

// giveCallerKey records a caller key hash in session's mapping, as dispatch
// does for a session it mints a key for.
func giveCallerKey(t *testing.T, root, session, key string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(root, session)
	if err != nil {
		t.Fatal(err)
	}
	m.CallerKeySHA256 = callerplace.KeyHash(key)
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// seedOlderHandedWorker adds both keyed managers and links s, already
// seeded, to manager B by the entry an older dispatch left.
func seedOlderHandedWorker(t *testing.T, root string, s tgtSession) {
	t.Helper()
	seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, callerplace.KeyHash(handedOtherKey))
	seedLineageManager(t, root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	seedLineageWorker(t, root, s, lineageManagerB, lineageManagerBDispatch, linksource.Keyed)
	asOlderHandedEntry(t, root, s.dispatchID, lineageManagerB)
}

// asKeyHolder makes this process carry key as its caller key, with no other
// agent variable.
func asKeyHolder(t *testing.T, key string) {
	t.Helper()
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, key)
}

// lineageFiles is every file of root's lineage store by name, with its
// content.
func lineageFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	des, err := os.ReadDir(workspace.LineageDir(root))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, de := range des {
		b, err := os.ReadFile(filepath.Join(workspace.LineageDir(root), de.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[de.Name()] = string(b)
	}
	return out
}

// olderHandedStopFixture is a stop fixture whose running worker tgtAlpha
// manager B dispatched, with the caller placed for real.
func olderHandedStopFixture(t *testing.T) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedOlderHandedWorker(t, f.root, tgtAlpha)
	stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// The manager stops the worker, and the worker's lineage entry is left as it
// was.
func TestHandedParentOfAKeyedSession_StopByItsManager(t *testing.T) {
	f := olderHandedStopFixture(t)
	asKeyHolder(t, lineageManagerBKey)
	before := lineageFiles(t, f.root)
	if out, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("manager B couldn't stop the worker it dispatched: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
	if after := lineageFiles(t, f.root); !reflect.DeepEqual(after, before) {
		t.Errorf("stop changed the lineage store:\n%v\nwant\n%v", after, before)
	}
}

// Another keyed manager is refused the worker. The worker now has a
// dispatcher niwa verified, so the refusal names a session above it too.
func TestHandedParentOfAKeyedSession_StopRefusesAnotherManager(t *testing.T) {
	f := olderHandedStopFixture(t)
	asKeyHolder(t, handedOtherKey)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerA) || !strings.Contains(wr.Detail, "a session above it in its dispatch lineage") {
		t.Errorf("refusal %q; want it to name the caller %s and a session above the worker", wr.Detail, lineageManagerA)
	}
}

// A dispatcher that hands another manager's dispatch doesn't give that
// manager the worker: the keyed session isn't the one the dispatch started,
// so neither manager may stop it.
func TestHandedParentOfAKeyedSession_StopRefusesAnAnchorOnAnotherDispatch(t *testing.T) {
	for name, key := range map[string]string{"the keyed session": handedOtherKey, "the anchored dispatch's session": lineageManagerBKey} {
		t.Run(name, func(t *testing.T) {
			f := olderHandedStopFixture(t)
			// Manager A dispatched the worker and anchored manager B.
			asOlderHandedEntry(t, f.root, tgtAlpha.dispatchID, lineageManagerA)
			asKeyHolder(t, key)
			out, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
			if !strings.Contains(wr.Detail, outsideSubtreeNoDispatcher) {
				t.Errorf("refusal %q doesn't say the worker has no verified dispatcher", wr.Detail)
			}
		})
	}
}

// olderHandedCleanupFixture is the cleanup fixture with tgtAlpha a finished
// worker manager B dispatched, and the caller placed for real.
func olderHandedCleanupFixture(t *testing.T) *cleanupFixture {
	t.Helper()
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	seedOlderHandedWorker(t, f.root, tgtAlpha)
	cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

func TestHandedParentOfAKeyedSession_CleanupByItsManager(t *testing.T) {
	f := olderHandedCleanupFixture(t)
	asKeyHolder(t, lineageManagerBKey)
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("manager B couldn't clean up the worker it dispatched: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(f.root, tgtAlpha.instanceName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worker's instance is still there: %v", err)
	}
}

func TestHandedParentOfAKeyedSession_CleanupRefusesAnotherManager(t *testing.T) {
	f := olderHandedCleanupFixture(t)
	asKeyHolder(t, handedOtherKey)
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerA) {
		t.Errorf("refusal %q doesn't name the calling session %s", wr.Detail, lineageManagerA)
	}
}

func TestHandedParentOfAKeyedSession_RetireByItsManager(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asCoordinator(t, linksource.Keyed)
	asOlderHandedEntry(t, f.root, markedDispatchID, retireCoordSession)
	if out, _, err := f.run(t, "--json", "test-ws-pass"); err != nil || !strings.Contains(out, `"removed":true`) {
		t.Fatalf("the coordinator couldn't retire the worker it dispatched: %v\n%s", err, out)
	}
}

// destroy and reset read the link of a reaped worker too, whose lineage
// entry is all that records its instance.
func TestHandedParentOfAKeyedSession_DestroyByItsManager(t *testing.T) {
	for inst, dispatch := range map[string]string{destroyOwnInst: destroyOwnDispatch, destroyReapInst: destroyReapDispatch} {
		t.Run(inst, func(t *testing.T) {
			root, _ := destroyCallerFixture(t)
			asOlderHandedEntry(t, root, dispatch, lineageManagerA)
			assertDestroyed(t, root, runDestroyAs(t, destroyManagerA, false, inst), inst)
		})
	}
	t.Run("a sibling's worker", func(t *testing.T) {
		root, locks := destroyCallerFixture(t)
		asOlderHandedEntry(t, root, destroySibDispatch, lineageManagerB)
		err := runDestroyAs(t, destroyManagerA, true, destroySibInst)
		assertDestroyRefused(t, root, locks, err, destroySibInst, clidoc.ReasonSessionContext)
	})
}

func TestHandedParentOfAKeyedSession_ResetByItsManager(t *testing.T) {
	for inst, dispatch := range map[string]string{destroyOwnInst: destroyOwnDispatch, destroyReapInst: destroyReapDispatch} {
		t.Run(inst, func(t *testing.T) {
			root := resetCallerFixture(t)
			asOlderHandedEntry(t, root, dispatch, lineageManagerA)
			err, _ := runResetAs(t, destroyManagerA, true, inst)
			assertResetCallerPassed(t, err, inst)
		})
	}
	t.Run("a sibling's worker", func(t *testing.T) {
		root := resetCallerFixture(t)
		asOlderHandedEntry(t, root, destroySibDispatch, lineageManagerB)
		err, _ := runResetAs(t, destroyManagerA, true, destroySibInst)
		assertResetCallerRefused(t, root, err, destroySibInst, clidoc.ReasonSessionContext)
	})
}

// olderHandedModeFixture is the mode fixture with its coordinator keyed and
// the worker's lineage entry as an older dispatch left it.
func olderHandedModeFixture(t *testing.T) *modeFixture {
	t.Helper()
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	giveCallerKey(t, f.root, modeTestOther, lineageManagerBKey)
	asOlderHandedEntry(t, f.root, modeTestDispatch, modeTestOther)
	return f
}

func TestHandedParentOfAKeyedSession_ModeSet(t *testing.T) {
	f := olderHandedModeFixture(t)
	placeAgent(t, modeTestOther)
	if out, err := f.set(t, "interactive", "--session", modeTestSession, "--json"); err != nil {
		t.Fatalf("the coordinator couldn't set its worker's mode: %v\n%s", err, out)
	}

	f = olderHandedModeFixture(t)
	placeAgent(t, modeTestStranger)
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	assertModeRefused(t, err, out, clidoc.ReasonSessionContext)
}

func TestHandedParentOfAKeyedSession_WaitClear(t *testing.T) {
	f := olderHandedModeFixture(t)
	f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
	placeAgent(t, modeTestStranger)
	out, err := f.wait(t, "clear", "--session", modeTestSession)
	assertWaitRefused(t, err, out, waitClearCommand, clidoc.ReasonSessionContext)
	if !f.held(t, modeTestSession) {
		t.Fatal("a refused clear lifted the hold")
	}

	placeAgent(t, modeTestOther)
	if out, err := f.wait(t, "clear", "--session", modeTestSession); err != nil {
		t.Fatalf("the coordinator couldn't lift its worker's hold: %v\n%s", err, out)
	}
	if f.held(t, modeTestSession) {
		t.Error("the hold is still there")
	}
}

// niwa wait set is refused while a worker the session dispatched is still
// listed. The worker's mapping names no parent session here, so only the
// lineage link counts it.
func TestHandedParentOfAKeyedSession_WaitSetCountsTheWorker(t *testing.T) {
	f := newWaitFixture(t)
	giveCallerKey(t, f.root, waitTestSession, lineageManagerBKey)
	f.linkedMapping(t, waitTestChild, "", workspace.MappingOriginDispatch, waitTestSession, linksource.None)
	asOlderHandedEntry(t, f.root, waitTestDispatchID(waitTestChild), waitTestSession)
	f.rows = []removalpass.ClaudeSessionRow{{ID: waitTestChild[:8], SessionID: waitTestChild}}
	out, err := f.run(t, "set", "--reason", "need the API key", "--json")
	assertWaitRefused(t, err, out, waitSetCommand, clidoc.ReasonHasDependants)
	if _, serr := os.Stat(f.holdFile(waitTestSession)); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("a hold was written: %v", serr)
	}
}

func TestHandedParentOfAKeyedSession_LastMessage(t *testing.T) {
	setup := func(t *testing.T) *modeFixture {
		f := newModeFixture(t, "auto")
		f.writeTranscript(t, lastMessageTranscript)
		seedOlderHandedWorker(t, f.root, lastMessageTarget)
		prev := sessionsPlace
		t.Cleanup(func() { sessionsPlace = prev })
		sessionsPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
		return f
	}
	t.Run("the manager", func(t *testing.T) {
		f := setup(t)
		asKeyHolder(t, lineageManagerBKey)
		out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message")
		if err != nil || !strings.Contains(out, "final part two") {
			t.Fatalf("manager B couldn't read its own worker: %v\n%s", err, out)
		}
	})
	t.Run("another manager", func(t *testing.T) {
		f := setup(t)
		asKeyHolder(t, handedOtherKey)
		assertLastMessageLineageRefused(t, lastMessageRefusal(t, f), clidoc.ReasonSessionContext)
	})
}
