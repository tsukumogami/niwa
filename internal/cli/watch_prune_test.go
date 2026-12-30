package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// writeCorruptStagedRecord drops a syntactically-invalid record file into the
// staged-record store so LoadStagedRecord fails to decode it (a partial/corrupt
// write the prune must skip, not act on).
func writeCorruptStagedRecord(t *testing.T, root, handle string) {
	t.Helper()
	dir := filepath.Join(root, ".niwa", "watch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, handle+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeJobsDir makes the test home's Claude Code jobs directory, so that a
// session with no entry in it reads as deleted. Without the directory a pass
// can't tell, and keeps the record.
func makeJobsDir(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(defaultJobsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeFreshnessClient is a prFreshnessClient seam for the prune tests: it maps a
// PR number to its current head and a "base..head" pair to an ancestry, returning
// an inconclusive (Unknown + error) result for an unmapped compare so the
// conservative-keep path is exercised.
type fakeFreshnessClient struct {
	headByNum  map[int]github.PullHead
	ancestry   map[string]github.Ancestry
	headErrNum map[int]error
}

func (f *fakeFreshnessClient) GetPullHead(_ context.Context, _, _ string, number int) (github.PullHead, error) {
	if err := f.headErrNum[number]; err != nil {
		return github.PullHead{}, err
	}
	return f.headByNum[number], nil
}

func (f *fakeFreshnessClient) CompareCommits(_ context.Context, _, _, base, head string) (github.Ancestry, error) {
	if a, ok := f.ancestry[base+".."+head]; ok {
		return a, nil
	}
	return github.AncestryUnknown, errors.New("compare unavailable")
}

// TestPruneStagedRecords covers the full GC matrix in one pass: a dead record is
// pruned and its instance best-effort destroyed; a live+fresh record is kept; a
// live+not-requested and a live+diverged record read stale but are kept, record
// and instance, while their sessions are live, each with a line naming why; and
// a live record with an inconclusive ancestry check is kept (conservative).
func TestPruneStagedRecords(t *testing.T) {
	root := t.TempDir()
	// A pass runs only in a workspace whose configuration exists.
	writeTestFile(t, sessionlist.WorkspaceConfigPath(root), "[workspace]\nname = \"test-ws\"\n")

	recs := []watch.StagedRecord{
		{Handle: "dead0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/dead", DispatchedSHA: "aaaa111"},
		{Handle: "fresh0002", Owner: "acme", Repo: "api", Number: 2, InstancePath: "/inst/fresh", DispatchedSHA: "bbbb222"},
		{Handle: "notreq003", Owner: "acme", Repo: "api", Number: 3, InstancePath: "/inst/notreq", DispatchedSHA: "cccc333"},
		{Handle: "diverg004", Owner: "acme", Repo: "api", Number: 4, InstancePath: "/inst/div", DispatchedSHA: "dddd444"},
		{Handle: "unknwn005", Owner: "acme", Repo: "api", Number: 5, InstancePath: "/inst/unk", DispatchedSHA: "eeee555"},
	}
	for _, r := range recs {
		if err := watch.SaveStagedRecord(root, r); err != nil {
			t.Fatalf("SaveStagedRecord %s: %v", r.Handle, err)
		}
	}

	// Every record but the first is live.
	liveByInstance := map[string]bool{
		"/inst/fresh":  true,
		"/inst/notreq": true,
		"/inst/div":    true,
		"/inst/unk":    true,
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_ /*jobsDir*/, instancePath string) bool { return liveByInstance[instancePath] }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })

	var destroyed []string
	origDestroy := destroyInstanceFunc
	destroyInstanceFunc = func(instancePath string) error { destroyed = append(destroyed, instancePath); return nil }
	t.Cleanup(func() { destroyInstanceFunc = origDestroy })

	// PRs #2, #4, #5 still requesting review; #3 no longer requested.
	requested := map[string]bool{
		"acme/api#2": true,
		"acme/api#4": true,
		"acme/api#5": true,
	}

	client := &fakeFreshnessClient{
		headByNum: map[int]github.PullHead{
			2: {SHA: "bbbb222"}, // == dispatched: ordinary (identical) -> Ancestor, fresh
			4: {SHA: "ffff444"}, // advanced; compare says diverged -> stale
			5: {SHA: "ffff555"}, // advanced; compare unmapped -> Unknown -> kept
		},
		ancestry: map[string]github.Ancestry{
			"dddd444..ffff444": github.AncestryDiverged,
		},
	}

	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, root, client, requested, nil)

	gotHandles, err := watch.ListStagedHandles(root)
	if err != nil {
		t.Fatalf("ListStagedHandles: %v", err)
	}
	wantHandles := []string{"diverg004", "fresh0002", "notreq003", "unknwn005"}
	if !equalStrings(gotHandles, wantHandles) {
		t.Errorf("surviving handles = %v, want %v", gotHandles, wantHandles)
	}

	sort.Strings(destroyed)
	wantDestroyed := []string{"/inst/dead"}
	if !equalStrings(destroyed, wantDestroyed) {
		t.Errorf("destroyed instances = %v, want %v", destroyed, wantDestroyed)
	}

	for _, line := range []string{
		"niwa watch: kept staged review for acme/api#3 (handle notreq003): PR no longer open or no longer requesting review, but its review session is still live; the record is discarded only once that session's job entry is gone, so have a person run niwa watch discard notreq003 from a terminal",
		"niwa watch: kept staged review for acme/api#4 (handle diverg004): PR was force-pushed/rebased off the dispatched head, but its review session is still live; the record is discarded only once that session's job entry is gone, so have a person run niwa watch discard diverg004 from a terminal",
	} {
		assertStdoutLine(t, out.String(), line)
	}
	if strings.Contains(out.String(), "discarding staged review for acme/api#3") || strings.Contains(out.String(), "discarding staged review for acme/api#4") {
		t.Errorf("a live stale review was discarded:\n%s", out.String())
	}
}

// TestPruneStagedRecords_OnReap: discarding a staged review whose session is
// gone runs the on-reap command once, with the reap key the review was
// launched with; a stale review whose session is still live is kept and runs
// nothing; a failing command prints one warning line and the pass goes on.
func TestPruneStagedRecords_OnReap(t *testing.T) {
	for _, failing := range []bool{false, true} {
		t.Run(map[bool]string{false: "succeeds", true: "fails"}[failing], func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			lockTestHome(t) // other tests leave job entries in the shared home
			makeJobsDir(t)
			command, logPath := onReapLogCommand(t)
			if failing {
				command += "; exit 1"
			}
			appendOnReapConfig(t, root, fmt.Sprintf("command = %q", command))
			recs := []watch.StagedRecord{
				{Handle: "gone0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/gone", DispatchedSHA: "aaaa111", SessionID: reapDeadSessionID, ReapKey: onReapDispatchID},
				{Handle: "stale002", Owner: "acme", Repo: "api", Number: 2, InstancePath: "/inst/stale", DispatchedSHA: "bbbb222", SessionID: onReapSID2, ReapKey: "review-key-2"},
				{Handle: "noid0003", Owner: "acme", Repo: "api", Number: 3, InstancePath: "/inst/noid", DispatchedSHA: "cccc333"},
			}
			for _, r := range recs {
				if err := watch.SaveStagedRecord(root, r); err != nil {
					t.Fatal(err)
				}
			}
			origLive := stagedInstanceLiveFunc
			stagedInstanceLiveFunc = func(_, instancePath string) bool { return instancePath == "/inst/stale" }
			t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
			stubDestroyAll(t)

			var out bytes.Buffer
			// PR #2 is no longer requested, so its review reads stale, but its
			// session is live, so it is kept.
			pruneStagedRecords(context.Background(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)

			runs := onReapRuns(t, logPath)
			if len(runs) != 1 || runs[0] != reapDeadSessionID+" "+onReapDispatchID+" /inst/gone" {
				t.Errorf("runs = %q, want one for the gone session with its review key", runs)
			}
			warnings := onReapWarnings(out.String())
			if failing && len(warnings) != 1 {
				t.Errorf("warnings = %q, want one", warnings)
			}
			if !failing && len(warnings) != 0 {
				t.Errorf("warnings = %q, want none", warnings)
			}
			if handles, _ := watch.ListStagedHandles(root); len(handles) != 1 || handles[0] != "stale002" {
				t.Errorf("records left = %v, want only the live stale review stale002", handles)
			}
		})
	}
}

// TestPruneStagedRecords_OnReapUsesMapping: a gone review that does have a
// session mapping is settled like a reap: the key comes from the mapping and
// a failed run keeps it.
func TestPruneStagedRecords_OnReapUsesMapping(t *testing.T) {
	root := setupDispatchWorkspace(t)
	lockTestHome(t) // other tests leave job entries in the shared home
	makeJobsDir(t)
	appendOnReapConfig(t, root, `command = "exit 1"`)
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: "/inst/gone", DispatchID: onReapDispatchID, Ephemeral: true})
	if err := watch.SaveStagedRecord(root, watch.StagedRecord{Handle: "gone0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/gone", SessionID: reapDeadSessionID}); err != nil {
		t.Fatal(err)
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return false }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	stubDestroyAll(t)

	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
	if err != nil || m.OnReapFailures != 1 {
		t.Errorf("mapping = %+v, %v; want it kept with one failed run", m, err)
	}
	if w := onReapWarnings(out.String()); len(w) != 1 {
		t.Errorf("warnings = %q, want one", w)
	}
}

// TestPruneStagedRecords_KeepsHaltedRecord: a halted record (its continuation's
// wake may have gone out) is kept while its instance has a live job, however
// stale its PR reads -- no longer requested, or force-pushed off the
// dispatched head -- with one line saying how to dismiss it. Once the job is
// gone it is discarded like any dead record.
func TestPruneStagedRecords_KeepsHaltedRecord(t *testing.T) {
	root := setupDispatchWorkspace(t)
	const halted = "ffff444ffff444ffff444ffff444ffff444ffff4"
	recs := []watch.StagedRecord{
		{Handle: "notreq001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/notreq", DispatchedSHA: "aaaa111", ShortID: "5f0c2d1e", ContinuationHalted: halted},
		{Handle: "diverg002", Owner: "acme", Repo: "api", Number: 2, InstancePath: "/inst/div", DispatchedSHA: "bbbb222", ShortID: "5f0c2d1f", ContinuationHalted: halted},
		{Handle: "gone00003", Owner: "acme", Repo: "api", Number: 3, InstancePath: "/inst/gone", DispatchedSHA: "cccc333", ShortID: "5f0c2d20", ContinuationHalted: halted},
	}
	for _, r := range recs {
		if err := watch.SaveStagedRecord(root, r); err != nil {
			t.Fatal(err)
		}
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, instancePath string) bool { return instancePath != "/inst/gone" }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	destroyed := stubDestroyAll(t)
	client := &fakeFreshnessClient{
		headByNum: map[int]github.PullHead{2: {SHA: "ffff222"}},
		ancestry:  map[string]github.Ancestry{"bbbb222..ffff222": github.AncestryDiverged},
	}

	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, root, client, map[string]bool{"acme/api#2": true}, nil)

	got, err := watch.ListStagedHandles(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"diverg002", "notreq001"}; !equalStrings(got, want) {
		t.Errorf("surviving handles = %v, want the two live halted records %v", got, want)
	}
	if want := []string{"/inst/gone"}; !equalStrings(*destroyed, want) {
		t.Errorf("destroyed = %v, want %v", *destroyed, want)
	}
	for _, line := range []string{
		"niwa watch: kept staged review for acme/api#1 (handle notreq001): its continuation is halted; have a person run niwa watch discard notreq001 from a terminal, and a later pass stages a fresh review once the pull request's head moves",
		"niwa watch: kept staged review for acme/api#2 (handle diverg002): its continuation is halted; have a person run niwa watch discard diverg002 from a terminal, and a later pass stages a fresh review once the pull request's head moves",
	} {
		assertStdoutLine(t, out.String(), line)
	}
}

// TestPruneStagedRecords_BadRecordSkipped proves a record that fails to load does
// not abort the sweep: a good record alongside it is still evaluated and kept.
func TestPruneStagedRecords_BadRecordSkipped(t *testing.T) {
	root := t.TempDir()
	good := watch.StagedRecord{Handle: "good0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/good", DispatchedSHA: "aaaa111"}
	if err := watch.SaveStagedRecord(root, good); err != nil {
		t.Fatalf("SaveStagedRecord: %v", err)
	}
	// A corrupt record file that LoadStagedRecord will fail to decode.
	writeCorruptStagedRecord(t, root, "bad00002")

	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return true }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	origDestroy := destroyInstanceFunc
	destroyInstanceFunc = func(string) error { return nil }
	t.Cleanup(func() { destroyInstanceFunc = origDestroy })

	client := &fakeFreshnessClient{headByNum: map[int]github.PullHead{1: {SHA: "aaaa111"}}}
	requested := map[string]bool{"acme/api#1": true}

	pruneStagedRecords(context.Background(), io.Discard, root, client, requested, nil)

	got, err := watch.ListStagedHandles(root)
	if err != nil {
		t.Fatalf("ListStagedHandles: %v", err)
	}
	// The good record survives; the corrupt one is left in place (skipped, not
	// deleted -- the sweep does not act on a record it could not read).
	if !containsString(got, "good0001") {
		t.Errorf("good record was not kept: %v", got)
	}
}

// The prune tests for staged document drafts run on decide's fixture: a
// launched document record, its instance and its koto store, with koto
// stood in for by the fake that keeps decisions as marker files.

const pruneDocLabel = "staged document session for acme/app:docs/briefs/BRIEF-alpha.md"

// prunePass runs one prune over the fixture's workspace with the document
// session live or not, and returns what it printed.
func (f *watchDecideFixture) prunePass(t *testing.T, live bool) string {
	t.Helper()
	orig := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, p string) bool { return live && p == f.inst }
	defer func() { stagedInstanceLiveFunc = orig }()
	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, f.root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	return out.String()
}

func (f *watchDecideFixture) hasRecord(t *testing.T) bool {
	t.Helper()
	handles, err := watch.ListStagedHandles(f.root)
	if err != nil {
		t.Fatal(err)
	}
	return containsString(handles, decideTestHandle)
}

func pathGone(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, os.ErrNotExist)
}

// assertDecisionKept checks decided/ still holds the decision decide left.
func (f *watchDecideFixture) assertDecisionKept(t *testing.T, outcome string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.store.Decided(), "stub-decision"))
	if err != nil || !strings.HasSuffix(string(data), " "+outcome) {
		t.Errorf("decided/ lost its %s decision: %q, %v", outcome, data, err)
	}
}

// A decided draft's live/ is removed whether decide sealed it or not, and its
// decided/ copy is kept as it was; the store as a whole is never removed.
func TestPruneDocument_DecidedRemovesLiveKeepsDecided(t *testing.T) {
	for _, sealed := range []bool{true, false} {
		t.Run(map[bool]string{true: "sealed", false: "unsealed"}[sealed], func(t *testing.T) {
			f := setupDecide(t)
			destroyed := stubDestroyAll(t)
			if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
				t.Fatalf("decide: %v", err)
			}
			fi, err := os.Stat(f.store.Live)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm()&0o200 != 0 {
				t.Fatalf("decide didn't seal live/ (%v)", fi.Mode())
			}
			if !sealed {
				unsealDecide(f.store.Live)
			}
			out := f.prunePass(t, false)
			if !pathGone(f.store.Live) {
				t.Errorf("live/ is still there:\n%s", out)
			}
			f.assertDecisionKept(t, "accepted")
			if pathGone(f.store.Dir()) {
				t.Errorf("the whole store was removed")
			}
			assertStdoutLine(t, out, "niwa watch: removed the live koto store of "+pruneDocLabel+" (handle "+decideTestHandle+"); its decision stays in "+f.store.Decided())
			if len(*destroyed) != 0 {
				t.Errorf("an accepted draft's instance was destroyed: %v", *destroyed)
			}
		})
	}
}

// A discarded draft's record and instance go with the next pass, through the
// removal gate; its decided/ copy stays. A pass that left the instance in
// place fails here.
func TestPruneDocument_DiscardedDraftRemoved(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	if _, _, err := runDecide(t, false, decideTestHandle, "discard"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	out := f.prunePass(t, false)
	if f.hasRecord(t) {
		t.Errorf("the discarded draft's record is still there:\n%s", out)
	}
	if !containsString(*destroyed, f.inst) {
		t.Errorf("the discarded draft's instance %s was left in place (destroyed %v):\n%s", f.inst, *destroyed, out)
	}
	if !pathGone(f.store.Live) {
		t.Errorf("live/ is still there")
	}
	f.assertDecisionKept(t, "rejected")
	assertStdoutLine(t, out, "niwa watch: discarding "+pruneDocLabel+" (handle "+decideTestHandle+"): its draft was discarded; its decision stays in "+f.store.Decided())
}

// An accepted draft keeps its instance and its record while the instance is
// there; once the developer removed it, the next pass removes the record and
// leaves decided/ and the export for the developer.
func TestPruneDocument_AcceptedDraftKeptUntilInstanceRemoved(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	out := f.prunePass(t, false)
	if !f.hasRecord(t) || pathGone(f.inst) || len(*destroyed) != 0 {
		t.Fatalf("an accepted draft lost its record or instance (destroyed %v):\n%s", *destroyed, out)
	}
	assertStdoutLine(t, out, "niwa watch: kept "+pruneDocLabel+" (handle "+decideTestHandle+"): its draft was accepted; the instance "+f.inst+" stays until you remove it with niwa destroy")

	// A second pass keeps it the same way.
	if out := f.prunePass(t, false); !f.hasRecord(t) {
		t.Fatalf("a second pass removed the accepted record:\n%s", out)
	}

	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	out = f.prunePass(t, false)
	if f.hasRecord(t) {
		t.Errorf("the record outlived its removed instance:\n%s", out)
	}
	f.assertDecisionKept(t, "accepted")
	if pathGone(f.exportDir(t)) {
		t.Errorf("the export was removed")
	}
	assertStdoutLine(t, out, "niwa watch: removing the record of "+pruneDocLabel+" (handle "+decideTestHandle+"): its accepted draft's instance was removed; "+f.store.Decided()+" and the export stay for you to remove")
}

// A draft whose session is still live is waiting on its question: its
// record, instance and store are left as they are.
func TestPruneDocument_WaitingDraftLeftAlone(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	out := f.prunePass(t, true)
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) || len(*destroyed) != 0 {
		t.Errorf("a waiting draft was touched (destroyed %v):\n%s", *destroyed, out)
	}
	if n := len(f.koto.calls); n != 0 {
		t.Errorf("prune ran koto %d times on a waiting draft", n)
	}
	assertStdoutLine(t, out, "niwa watch: kept "+pruneDocLabel+" (handle "+decideTestHandle+"): its session is waiting on its acceptance question")
}

// A draft whose session ended without an answer goes as a dead review does:
// through the removal gate and the on-reap step, its store with it, with no
// decision recorded and the document still staged in documents.json.
func TestPruneDocument_EndedDraftRemoved(t *testing.T) {
	f := setupDecide(t)
	makeJobsDir(t)
	destroyed := stubDestroyAll(t)
	command, logPath := onReapLogCommand(t)
	appendOnReapConfig(t, f.root, fmt.Sprintf("command = %q", command))
	f.rec.SessionID, f.rec.ReapKey = reapDeadSessionID, onReapDispatchID
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	st := watch.NewDocState()
	key := watch.DocKey("acme/app", f.rec.Path)
	st.Documents[key] = &watch.DocEntry{Repo: "acme/app", Path: f.rec.Path, Status: "Accepted", Blob: "b1", State: watch.DocStaged, Commit: f.rec.Commit, Handle: decideTestHandle}
	if err := watch.SaveDocState(f.root, st); err != nil {
		t.Fatal(err)
	}
	// The fixture's instance is no real instance, so the removal rule would
	// keep it on its outside check; a dead session's instance is often gone
	// already, which is the case the rule passes. The rule's own judgment
	// of a real instance is its tests' to cover.
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}

	out := f.prunePass(t, false)
	if f.hasRecord(t) {
		t.Errorf("the ended draft's record is still there:\n%s", out)
	}
	if !containsString(*destroyed, f.inst) {
		t.Errorf("the ended draft's instance wasn't destroyed: %v", *destroyed)
	}
	if !pathGone(f.store.Dir()) {
		t.Errorf("the ended draft's koto store is still there")
	}
	if n := len(f.koto.callsOf("decisions record")) + len(f.koto.callsOf("decisions answer")); n != 0 {
		t.Errorf("prune recorded %d decisions or answers", n)
	}
	if runs := onReapRuns(t, logPath); len(runs) != 1 || runs[0] != reapDeadSessionID+" "+onReapDispatchID+" "+f.inst {
		t.Errorf("on-reap runs = %q, want one for the ended session", runs)
	}
	got, err := watch.LoadDocState(f.root)
	if err != nil || got == nil || got.Documents[key] == nil || got.Documents[key].State != watch.DocStaged {
		t.Errorf("the document isn't staged in documents.json any more: %+v, %v", got, err)
	}
	assertStdoutLine(t, out, "niwa watch: discarding "+pruneDocLabel+" (handle "+decideTestHandle+"): its session ended without an answer")
}

// A decide that recorded its decision and stopped before marking the record
// leaves a decided draft: prune removes live/, keeps decided/, the record and
// the instance, and the next decide finishes it as already-decided.
func TestPruneDocument_CrashAfterRecordingKeptAsDecided(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 rejected")

	out := f.prunePass(t, false)
	if !f.hasRecord(t) || len(*destroyed) != 0 {
		t.Fatalf("a recorded decision's draft was cleaned up (destroyed %v):\n%s", *destroyed, out)
	}
	if !pathGone(f.store.Live) {
		t.Errorf("live/ is still there")
	}
	f.assertDecisionKept(t, "rejected")
	if calls := f.koto.callsOf("decisions list"); len(calls) != 1 || calls[0].Env.KotoHome != f.store.Decided() {
		t.Errorf("prune's decision read = %+v, want one list in decided/", calls)
	}
	f.assertKotoEnv(t)
	assertStdoutLine(t, out, "niwa watch: kept "+pruneDocLabel+" (handle "+decideTestHandle+"): "+f.store.Decided()+" holds decision 0000000004, but the record isn't marked decided; "+finishHint(watch.DecisionDiscarded, "discard"))

	_, _, err := runDecide(t, false, decideTestHandle, "discard")
	if decideWord(err) != decideAlreadyDecided {
		t.Fatalf("decide after prune = %v, want %s", err, decideAlreadyDecided)
	}
	if rec := f.loadRec(t); rec.Decided == nil || rec.Decided.DecisionID != "0000000004" {
		t.Errorf("decide didn't mark the record with the recorded decision: %+v", rec.Decided)
	}
	// Now marked, the next pass cleans the discarded draft up.
	out = f.prunePass(t, false)
	if f.hasRecord(t) || !containsString(*destroyed, f.inst) {
		t.Errorf("the finished discarded draft wasn't cleaned up:\n%s", out)
	}
}

// finishHint is what a pass, niwa watch discard and a decide with the other verb
// say about a recorded decision whose record isn't marked: its outcome, and the
// command that finishes it if that outcome is the person's.
func finishHint(outcome, verb string) string {
	return "it holds the outcome " + outcome + "; if that is your decision, run niwa watch decide " + decideTestHandle + " " + verb + " to finish it"
}

func TestPruneDocument_NamesTheRecordedOutcome(t *testing.T) {
	for _, tc := range []struct{ koto, outcome, verb string }{
		{"accepted", watch.DecisionAccepted, "accept"},
		{"rejected", watch.DecisionDiscarded, "discard"},
	} {
		hint := finishHint(tc.outcome, tc.verb)
		t.Run("a pass, "+tc.outcome, func(t *testing.T) {
			f := setupDecide(t)
			destroyed := stubDestroyAll(t)
			writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 "+tc.koto)
			out := f.prunePass(t, false)
			if !strings.Contains(out, hint) {
				t.Errorf("the pass doesn't say %q:\n%s", hint, out)
			}
			if !f.hasRecord(t) || len(*destroyed) != 0 {
				t.Errorf("the draft was cleaned up (destroyed %v)", *destroyed)
			}
			f.assertDecisionKept(t, tc.koto)
		})
		t.Run("niwa watch discard, "+tc.outcome, func(t *testing.T) {
			f := setupDecide(t)
			d, _, destroyed, _ := documentDiscarder(t, f)
			writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 "+tc.koto)
			// With the instance gone the removal rule has nothing to keep.
			if err := os.RemoveAll(f.inst); err != nil {
				t.Fatal(err)
			}
			if reason := d.discard(f.discardRow()); !strings.Contains(reason, "in "+f.store.Decided()+": "+hint) {
				t.Errorf("reason = %q, want it to name decided/ and say %q", reason, hint)
			}
			if !f.hasRecord(t) || len(*destroyed) != 0 {
				t.Errorf("the draft was cleaned up (destroyed %v)", *destroyed)
			}
			f.assertDecisionKept(t, tc.koto)
		})
	}
}

// With more than one decision in decided/ there is no outcome to name: a pass
// and niwa watch discard keep everything and name the guide's section.
func TestPruneDocument_MoreThanOneDecision(t *testing.T) {
	check := func(t *testing.T, f *watchDecideFixture, said string, destroyed []string) {
		t.Helper()
		for _, want := range []string{f.store.Decided(), "it holds more than one decision", finishSection} {
			if !strings.Contains(said, want) {
				t.Errorf("%q isn't in: %s", want, said)
			}
		}
		if strings.Contains(said, "run niwa watch decide") {
			t.Errorf("it gives a decide command: %s", said)
		}
		if !f.hasRecord(t) || len(destroyed) != 0 {
			t.Errorf("the draft was cleaned up (destroyed %v)", destroyed)
		}
		f.assertDecisionKept(t, "accepted")
	}
	t.Run("a pass", func(t *testing.T) {
		f := setupDecide(t)
		destroyed := stubDestroyAll(t)
		writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 accepted")
		f.koto.outOn["decisions list"] = twoDecisions
		out := f.prunePass(t, false)
		check(t, f, out, *destroyed)
	})
	t.Run("niwa watch discard", func(t *testing.T) {
		f := setupDecide(t)
		d, _, destroyed, _ := documentDiscarder(t, f)
		writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 accepted")
		f.koto.outOn["decisions list"] = twoDecisions
		if err := os.RemoveAll(f.inst); err != nil {
			t.Fatal(err)
		}
		reason := d.discard(f.discardRow())
		check(t, f, reason, *destroyed)
	})
}

// A deciding/ holds no decision: koto isn't asked about it, and it goes with
// the store of a draft that ended without an answer.
func TestPruneDocument_RemovesAnUnfinishedCopyWithTheStore(t *testing.T) {
	f := setupDecide(t)
	makeJobsDir(t)
	stubDestroyAll(t)
	f.rec.SessionID = reapDeadSessionID
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	f.plantDeciding(t)
	writeDecideFile(t, filepath.Join(f.decidingDir(), "stub-decision"), "0000000004 accepted")
	// As above, an instance that is gone is the case the removal rule passes.
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}

	out := f.prunePass(t, false)
	if f.hasRecord(t) || !pathGone(f.store.Dir()) {
		t.Errorf("the ended draft's record or store is still there:\n%s", out)
	}
	if n := len(f.koto.calls); n != 0 {
		t.Errorf("koto ran %d times, want none: %v", n, f.koto.calls)
	}
	assertStdoutLine(t, out, "niwa watch: discarding "+pruneDocLabel+" (handle "+decideTestHandle+"): its session ended without an answer")
}

// When decided/ is there but koto can't say what it holds, nothing is
// removed.
func TestPruneDocument_UnreadableDecidedKeepsEverything(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 rejected")
	f.koto.fail["decisions list"] = 3

	out := f.prunePass(t, false)
	if !f.hasRecord(t) || pathGone(f.store.Live) || len(*destroyed) != 0 {
		t.Errorf("an unreadable decided/ let prune remove something (destroyed %v):\n%s", *destroyed, out)
	}
	if !strings.Contains(out, "niwa watch: kept "+pruneDocLabel+" (handle "+decideTestHandle+"): its session ended, but whether "+f.store.Decided()+" holds a decision can't be read") {
		t.Errorf("no kept line for the unreadable decided/:\n%s", out)
	}
}

// unreadableDecisionList is what koto prints, with exit 0, when it can't read
// the file of the one decision a store holds.
const unreadableDecisionList = `{"decisions":[{"detail":"can't be opened as a regular file: Permission denied (os error 13)","id":"0000000004","reason":"integrity","session":"s","status":"unreadable"}],"session":"s","v":1}`

// A decision koto lists but can't read isn't one the pass acts on: everything
// stays, live/ too, and the line says which decision it is and why.
func TestPruneDocument_ADecisionKotoCantReadKeepsEverything(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 accepted")
	f.koto.outOn["decisions list"] = unreadableDecisionList

	out := f.prunePass(t, false)
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) || pathGone(f.store.Decided()) || len(*destroyed) != 0 {
		t.Errorf("the pass removed something (destroyed %v):\n%s", *destroyed, out)
	}
	want := "holds a decision can't be read (koto can't read decision 0000000004: can't be opened as a regular file: Permission denied (os error 13)); nothing is removed until it can"
	if !strings.Contains(out, want) {
		t.Errorf("the pass doesn't say %q:\n%s", want, out)
	}
	if strings.Contains(out, "to finish it") {
		t.Errorf("the pass says that decide can finish it:\n%s", out)
	}
}

func equalStrings(a, b []string) bool {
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

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
