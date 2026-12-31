package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	reviewMapSession = "5e5e5e5e-1111-4222-8333-444444444444"
	reviewMapReapKey = "rk-review-0a1b2c3d"
)

// reviewWithSession is a staged review instance, as a stage leaves it, whose
// record carries a session id, a short id and a reap key.
func reviewWithSession(t *testing.T, root string) watch.StagedRecord {
	t.Helper()
	rec := stagedReviewInstance(t, root, "draft\n")
	rec.SessionID = reviewMapSession
	rec.ShortID = "5e5e5e5e"
	rec.ReapKey = reviewMapReapKey
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func readMappingFile(t *testing.T, root, session string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".niwa", "sessions", session+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWriteReviewMapping_WritesAWatchMapping(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)
	var out bytes.Buffer
	writeReviewMapping(&out, root, rec)
	m, err := workspace.ReadSessionMapping(root, reviewMapSession)
	if err != nil {
		t.Fatalf("no mapping written: %v (%s)", err, out.String())
	}
	if m.Origin != workspace.MappingOriginWatch || m.InstancePath != rec.InstancePath || m.ReapKey != reviewMapReapKey ||
		m.DispatchID != "" || m.Ephemeral || m.Handle != "5e5e5e5e" {
		t.Errorf("mapping %+v; want origin watch, the review's instance, its reap key, no dispatch id, not ephemeral", m)
	}
	if got := removalpass.ReapKeyFor(m); got != reviewMapReapKey {
		t.Errorf("reapKeyFor = %q, want the record's reap key", got)
	}
	if out.Len() != 0 {
		t.Errorf("a plain write printed %q", out.String())
	}

	// A second write of the same mapping leaves the file as it is.
	before := readMappingFile(t, root, reviewMapSession)
	time.Sleep(10 * time.Millisecond)
	writeReviewMapping(&out, root, rec)
	if after := readMappingFile(t, root, reviewMapSession); !bytes.Equal(before, after) {
		t.Errorf("an unchanged review's mapping was rewritten:\n%s\n%s", before, after)
	}
}

func TestWriteReviewMapping_WritesNoneWithoutASessionOrAnInstance(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)

	noSession := rec
	noSession.SessionID = ""
	writeReviewMapping(&bytes.Buffer{}, root, noSession)

	gone := rec
	gone.InstancePath = filepath.Join(root, "test-ws+watch-gone-0a1b2c3d")
	writeReviewMapping(&bytes.Buffer{}, root, gone)

	doc := rec
	doc.Kind = watch.RecordKindDocument
	writeReviewMapping(&bytes.Buffer{}, root, doc)

	if ms, err := workspace.ListSessionMappings(root); err != nil || len(ms) != 0 {
		t.Fatalf("mappings %+v (%v); want none for a review with no session id, a removed instance or a document", ms, err)
	}
}

func TestWriteReviewMapping_ReplacesAHookMappingAndNamesItsInstance(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)
	hookInst := makeReapInstance(t, root, "test-ws-5e5e5e5e")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: reviewMapSession, InstanceName: filepath.Base(hookInst), InstancePath: hookInst, Ephemeral: true,
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeReviewMapping(&out, root, rec)
	m, err := workspace.ReadSessionMapping(root, reviewMapSession)
	if err != nil {
		t.Fatal(err)
	}
	if m.Origin != workspace.MappingOriginWatch || m.InstancePath != rec.InstancePath || m.ReapKey != reviewMapReapKey {
		t.Errorf("mapping %+v; want the hook mapping replaced by the watch mapping", m)
	}
	if !strings.Contains(out.String(), "test-ws-5e5e5e5e") || !strings.Contains(out.String(), "no longer mapped") {
		t.Errorf("output %q doesn't name the hook's instance left unmapped", out.String())
	}
}

func TestWriteReviewMapping_LeavesADispatchMappingAndNamesTheConflict(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)
	dispatched := workspace.SessionMapping{
		SessionID: reviewMapSession, InstanceName: "test-ws+other-0a1b2c3d", InstancePath: filepath.Join(root, "test-ws+other-0a1b2c3d"),
		Origin: workspace.MappingOriginDispatch, DispatchID: "d-1", Ephemeral: true,
	}
	if err := workspace.WriteSessionMapping(root, dispatched); err != nil {
		t.Fatal(err)
	}
	before := readMappingFile(t, root, reviewMapSession)
	var out bytes.Buffer
	writeReviewMapping(&out, root, rec)
	if after := readMappingFile(t, root, reviewMapSession); !bytes.Equal(before, after) {
		t.Errorf("the dispatch mapping changed:\n%s\n%s", before, after)
	}
	for _, want := range []string{"acme/widget#7", reviewMapSession, "origin dispatch", "leaves in place"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status line %q doesn't name %q", out.String(), want)
		}
	}
}

// TestSessionStart_LeavesAWatchMappingAlone: a SessionStart for a review's
// session, from a background worker the guard would provision for, leaves
// its watch mapping byte for byte and provisions nothing.
func TestSessionStart_LeavesAWatchMappingAlone(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	rec := stubProvision(t, "guidance")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: testSessionID, InstanceName: "test-ws+watch-acme-widget-7-0a1b2c3d",
		InstancePath: filepath.Join(root, "test-ws+watch-acme-widget-7-0a1b2c3d"),
		Origin:       workspace.MappingOriginWatch, ReapKey: reviewMapReapKey,
	}); err != nil {
		t.Fatal(err)
	}
	before := readMappingFile(t, root, testSessionID)
	if _, _, err := runStart(t, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: testSessionID, Cwd: root}, jobsDir); err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if rec.called {
		t.Error("the hook provisioned an instance for a review's session")
	}
	if after := readMappingFile(t, root, testSessionID); !bytes.Equal(before, after) {
		t.Errorf("the watch mapping changed:\n%s\n%s", before, after)
	}
}

func TestSyncReviewMappings_BackfillsAndDropsAnOrphan(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)
	const orphan = "6f6f6f6f-1111-4222-8333-444444444444"
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: orphan, InstancePath: filepath.Join(root, "test-ws+watch-gone-0a1b2c3d"), Origin: workspace.MappingOriginWatch,
	}); err != nil {
		t.Fatal(err)
	}
	jobsDir := scratchJobsDir(t)
	makeSessionsDir(t, jobsDir)
	syncReviewMappings(&bytes.Buffer{}, root, jobsDir)
	if m, err := workspace.ReadSessionMapping(root, rec.SessionID); err != nil || m.Origin != workspace.MappingOriginWatch {
		t.Errorf("staged review's mapping %+v (%v); want a watch mapping backfilled", m, err)
	}
	if _, err := workspace.ReadSessionMapping(root, orphan); err == nil {
		t.Error("a watch mapping with no record and no instance is still there")
	}
}

func TestDeleteReviewMapping_RemovesOnlyAWatchMapping(t *testing.T) {
	root := t.TempDir()
	rec := reviewWithSession(t, root)
	writeReviewMapping(&bytes.Buffer{}, root, rec)
	deleteReviewMapping(&bytes.Buffer{}, root, rec)
	if _, err := workspace.ReadSessionMapping(root, rec.SessionID); err == nil {
		t.Error("the watch mapping is still there after the delete")
	}

	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: rec.SessionID, InstancePath: rec.InstancePath, Ephemeral: true}); err != nil {
		t.Fatal(err)
	}
	deleteReviewMapping(&bytes.Buffer{}, root, rec)
	if _, err := workspace.ReadSessionMapping(root, rec.SessionID); err != nil {
		t.Errorf("a hook mapping was deleted: %v", err)
	}
}

func TestWatchDiscard_RemovesTheReviewsWatchMapping(t *testing.T) {
	root, _ := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	claudeListingOnPath(t)
	rec := reviewWithSession(t, root)
	writeReviewMapping(&bytes.Buffer{}, root, rec)

	var out bytes.Buffer
	discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out))
	if _, err := workspace.ReadSessionMapping(root, rec.SessionID); err == nil {
		t.Errorf("the review's watch mapping outlived its discard:\n%s", out.String())
	}
	if _, err := watch.LoadStagedRecord(root, rec.Handle); err == nil {
		t.Error("the staged record outlived its discard")
	}
}

// TestRetire_RefusesAStagedReview: an instance a staged review record names
// is never retired, even a stopped unit with a dispatch mapping, and no mark
// is written.
func TestRetire_RefusesAStagedReview(t *testing.T) {
	f := newRetireFixture(t, true)
	if err := watch.SaveStagedRecord(f.root, watch.StagedRecord{
		Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7, InstancePath: f.inst,
	}); err != nil {
		t.Fatal(err)
	}
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotDispatched || !strings.Contains(doc.Detail, "it is the staged review for acme/widget#7") {
		t.Errorf("refusal %+v; want not-dispatched naming the staged review", doc)
	}
	f.unmarked(t)
}

func TestReviewKeeps(t *testing.T) {
	t.Run("a staged record keeps its instance", func(t *testing.T) {
		root := t.TempDir()
		rec := stagedReviewInstance(t, root, "draft\n")
		keep, ok := removalpass.ReadReviewKeeps(root, nil).Keeps(rec.InstancePath)
		if !ok || keep.Answer != clidoc.AnswerHeld || !strings.Contains(keep.Reason, "staged review for acme/widget#7") ||
			!strings.Contains(keep.Reason, "niwa watch discard "+rec.Handle) {
			t.Errorf("keep %+v %v; want held, naming the staged review and its discard", keep, ok)
		}
	})
	t.Run("a watch mapping with no record keeps its instance", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
			t.Fatal(err)
		}
		inst := makeReapInstance(t, root, "test-ws+watch-acme-widget-7-0a1b2c3d")
		mappings := []workspace.SessionMapping{{SessionID: reviewMapSession, InstancePath: inst, Origin: workspace.MappingOriginWatch}}
		keep, ok := removalpass.ReadReviewKeeps(root, mappings).Keeps(inst)
		if !ok || keep.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(keep.Reason, "no staged review record names") {
			t.Errorf("keep %+v %v; want could-not-check naming the missing record", keep, ok)
		}
	})
	t.Run("an unreadable record keeps every review instance", func(t *testing.T) {
		root := t.TempDir()
		inst := makeReapInstance(t, root, "test-ws+watch-acme-widget-7-0a1b2c3d")
		writeTestFile(t, filepath.Join(root, ".niwa", "watch", "watch-broken.json"), "{not json")
		mappings := []workspace.SessionMapping{{SessionID: reviewMapSession, InstancePath: inst, Origin: workspace.MappingOriginWatch}}
		keep, ok := removalpass.ReadReviewKeeps(root, mappings).Keeps(inst)
		if !ok || keep.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(keep.Reason, "watch-broken") {
			t.Errorf("keep %+v %v; want could-not-check naming the unreadable record", keep, ok)
		}
	})
	t.Run("a record naming no absolute instance keeps every review instance", func(t *testing.T) {
		root := t.TempDir()
		inst := makeReapInstance(t, root, "test-ws+watch-acme-widget-7-0a1b2c3d")
		if err := watch.SaveStagedRecord(root, watch.StagedRecord{
			Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7,
			SessionID: reviewMapSession, InstancePath: "test-ws+watch-acme-widget-7-0a1b2c3d",
		}); err != nil {
			t.Fatal(err)
		}
		mappings := []workspace.SessionMapping{{SessionID: reviewMapSession, InstancePath: inst, Origin: workspace.MappingOriginWatch}}
		keep, ok := removalpass.ReadReviewKeeps(root, mappings).Keeps(inst)
		if !ok || keep.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(keep.Reason, "names no absolute instance path") {
			t.Errorf("keep %+v %v; want could-not-check naming the record's missing path", keep, ok)
		}
	})
	t.Run("a record whose path can't be resolved keeps every review instance", func(t *testing.T) {
		root := t.TempDir()
		name := "test-ws+watch-acme-widget-7-0a1b2c3d"
		inst := makeReapInstance(t, root, name)
		if err := watch.SaveStagedRecord(root, watch.StagedRecord{
			Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7,
			SessionID: reviewMapSession, InstancePath: loopedPath(t, name),
		}); err != nil {
			t.Fatal(err)
		}
		mappings := []workspace.SessionMapping{{SessionID: reviewMapSession, InstancePath: inst, Origin: workspace.MappingOriginWatch}}
		keep, ok := removalpass.ReadReviewKeeps(root, mappings).Keeps(inst)
		if !ok || keep.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(keep.Reason, "can't be resolved") {
			t.Errorf("keep %+v %v; want could-not-check naming the record's unresolved path", keep, ok)
		}
	})
	t.Run("an instance no review names isn't kept", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
			t.Fatal(err)
		}
		inst := makeReapInstance(t, root, "test-ws+other-0a1b2c3d")
		if _, ok := removalpass.ReadReviewKeeps(root, nil).Keeps(inst); ok {
			t.Error("an ordinary instance was kept as a review")
		}
	})
	t.Run("a store that can't be read as a whole keeps every instance", func(t *testing.T) {
		stores := map[string]func(t *testing.T, root string) (path string){
			"no .niwa": func(t *testing.T, root string) string { return filepath.Join(root, workspace.StateDir) },
			"a linked store": func(t *testing.T, root string) string {
				path := filepath.Join(root, workspace.StateDir, "watch")
				linkAt(t, t.TempDir(), path)
				return path
			},
			"a linked record": func(t *testing.T, root string) string {
				to := filepath.Join(t.TempDir(), "record.json")
				writeTestFile(t, to, "{}")
				path := filepath.Join(root, workspace.StateDir, "watch", "watch-acme-widget-7.json")
				linkAt(t, to, path)
				return path
			},
		}
		for name, store := range stores {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				inst := makeReapInstance(t, root, "test-ws+other-0a1b2c3d")
				path := store(t, root)
				keep, ok := removalpass.ReadReviewKeeps(root, nil).Keeps(inst)
				if !ok || keep.Answer != clidoc.AnswerCouldNotCheck || !strings.Contains(keep.Reason, path) {
					t.Errorf("keep %+v %v; want could-not-check naming %s", keep, ok, path)
				}
				if _, err := sessionlist.ReadStagedReviewRecords(root); err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("ReadStagedReviewRecords: %v; want an error naming %s", err, path)
				}
			})
		}
	})
}

// linkAt makes path a link to target, and the folders above it.
func linkAt(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// TestReap_KeepsAStagedReviewPastTheBackstopAge: a staged review whose
// instance no mapping names and whose age is past the backstop's TTL is
// kept, and niwa reap names the staged review.
func TestReap_KeepsAStagedReviewPastTheBackstopAge(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	rec := stagedReviewInstance(t, f.root, "draft\n")
	old := time.Now().Add(-2 * removalpass.DispatchBackstopTTL)
	if err := os.Chtimes(rec.InstancePath, old, old); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runReapCommand(t, f.root)
	if err != nil {
		t.Fatalf("reap: %v\n%s", err, errOut)
	}
	for _, d := range *f.destroyed {
		if filepath.Clean(d) == filepath.Clean(rec.InstancePath) {
			t.Fatalf("the reap destroyed the staged review's instance:\n%s", errOut)
		}
	}
	want := "niwa: kept " + filepath.Base(rec.InstancePath) + ": it is the staged review for acme/widget#7 (handle watch-acme-widget-7)"
	if !strings.Contains(errOut, want) {
		t.Errorf("reap output doesn't name the staged review:\n%s\nwant a line containing %q", errOut, want)
	}
}

func TestSessionsList_AReviewWithAWatchMappingListsOnce(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", canonicalTempDir(t))
	rec := reviewWithSession(t, root)
	writeReviewMapping(&bytes.Buffer{}, root, rec)
	if m, err := workspace.ReadSessionMapping(root, rec.SessionID); err != nil || m.Origin != workspace.MappingOriginWatch {
		t.Fatalf("mapping %+v (%v); want a watch mapping", m, err)
	}
	reviews, others := listReviewRows(t, root)
	if len(reviews) != 1 || len(others) != 0 {
		t.Fatalf("reviews = %d, others = %d; want the review once and nothing else", len(reviews), len(others))
	}
}

// The session record of a review whose instance is missing stays while the
// instance is on the list.
func TestSyncReviewMappings_KeepsAProtectedOrphan(t *testing.T) {
	lockTestHome(t)
	root := t.TempDir()
	const orphan = "6f6f6f6f-1111-4222-8333-444444444444"
	gone := filepath.Join(root, "test-ws+watch-gone-0a1b2c3d")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: orphan, InstancePath: gone, Origin: workspace.MappingOriginWatch}); err != nil {
		t.Fatal(err)
	}
	jobsDir := scratchJobsDir(t)
	makeSessionsDir(t, jobsDir)
	putOnList(t, root, gone)
	var out bytes.Buffer
	syncReviewMappings(&out, root, jobsDir)
	if _, err := workspace.ReadSessionMapping(root, orphan); err != nil || !strings.Contains(out.String(), protectReasonText) {
		t.Errorf("the record: %v\n%s", err, &out)
	}
}
