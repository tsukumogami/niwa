package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const cleanupReviewHandle = "gh-acme-api-7"

// stageCleanupReview makes beta's session a staged review: a watch mapping
// and a staged record that names its instance.
func stageCleanupReview(t *testing.T, f *cleanupFixture) tgtSession {
	t.Helper()
	s := tgtBeta
	s.withLaunch = false
	s.dispatchID = ""
	f.seed(t, s)
	inst := filepath.Join(f.root, s.instanceName)
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID: s.sessionID, InstanceName: s.instanceName, InstancePath: inst,
		Handle: s.handle, Origin: workspace.MappingOriginWatch,
	}); err != nil {
		t.Fatal(err)
	}
	if err := watch.SaveStagedRecord(f.root, watch.StagedRecord{
		Handle: cleanupReviewHandle, SessionID: s.sessionID, ShortID: s.handle,
		InstancePath: inst, Owner: "acme", Repo: "api", Number: 7,
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestCleanupRefusesAStagedReview: whatever names the review, cleanup refuses,
// names the discard command and changes nothing.
func TestCleanupRefusesAStagedReview(t *testing.T) {
	f := newCleanupFixture(t)
	s := stageCleanupReview(t, f)
	for _, target := range []string{cleanupReviewHandle, s.sessionID, s.handle, s.instanceName, filepath.Join(f.root, s.instanceName)} {
		out, _, err := f.run(t, "--json", target)
		wr, _ := assertCleanupRefused(t, out, err, target, "not-dispatched")
		if want := "niwa watch discard " + cleanupReviewHandle; !strings.Contains(wr.Detail, want) {
			t.Errorf("%s: detail %q doesn't name %q", target, wr.Detail, want)
		}
		assertCleanupKeptAll(t, f, s)
	}
	if _, err := watch.LoadStagedRecord(f.root, cleanupReviewHandle); err != nil {
		t.Errorf("the staged record is gone: %v", err)
	}
}

// TestCleanupRefusesAReviewWithAnUnreadableRecord: the record can't say which
// instance it names, so the watch mapping's instance isn't cleaned up.
func TestCleanupRefusesAReviewWithAnUnreadableRecord(t *testing.T) {
	f := newCleanupFixture(t)
	s := stageCleanupReview(t, f)
	matches, err := filepath.Glob(filepath.Join(f.root, ".niwa", "*", "*", cleanupReviewHandle+"*"))
	if err != nil || len(matches) == 0 {
		matches, err = filepath.Glob(filepath.Join(f.root, ".niwa", "*", cleanupReviewHandle+"*"))
	}
	if err != nil || len(matches) != 1 {
		t.Fatalf("staged record files = %v, %v; want one", matches, err)
	}
	if err := os.WriteFile(matches[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{s.sessionID, s.instanceName} {
		out, _, err := f.run(t, "--json", target)
		assertCleanupRefused(t, out, err, target, "not-dispatched")
		assertCleanupKeptAll(t, f, s)
	}
}

// TestCleanupGoesOnForOtherTargetsWithAReviewStaged: a dispatched session is
// cleaned up as before, by its session id and by its instance, while a review
// is staged beside it.
func TestCleanupGoesOnForOtherTargetsWithAReviewStaged(t *testing.T) {
	for _, target := range []string{tgtAlpha.sessionID, tgtAlpha.instanceName} {
		t.Run(target, func(t *testing.T) {
			f := newCleanupFixture(t)
			stageCleanupReview(t, f)
			f.seed(t, tgtAlpha)
			if _, _, err := f.run(t, target); err != nil {
				t.Fatalf("cleanup of a dispatched session: %v", err)
			}
			if _, err := os.Stat(f.inst); !os.IsNotExist(err) {
				t.Errorf("the dispatched instance is still there: %v", err)
			}
			if _, err := watch.LoadStagedRecord(f.root, cleanupReviewHandle); err != nil {
				t.Errorf("the staged record is gone: %v", err)
			}
		})
	}
}

// TestCleanupJudgesTheJobDirectoryWithAReviewStaged: the staged-review check
// comes first and lets other targets through to cleanup's own checks, so a
// dispatched session whose job directory holds unpushed work is kept, named
// by its session id or by its instance.
func TestCleanupJudgesTheJobDirectoryWithAReviewStaged(t *testing.T) {
	for _, target := range []string{tgtAlpha.sessionID, tgtAlpha.instanceName} {
		t.Run(target, func(t *testing.T) {
			f := newCleanupFixture(t)
			stageCleanupReview(t, f)
			f.seed(t, tgtAlpha)
			jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
			clone := jobDirUnpushed(t, f.root, jobDir)
			deletingClaudeRm(t, f.jobs)

			out, _, err := f.run(t, "--json", target)
			assertJobDirWorkKept(t, clone, err)
			_, doc := assertCleanupRefused(t, out, err, target, cleanupUnpushedWork)
			if !hasHeldLoss(doc.Losses, "job:tmp/app", jobDir, "never-pushed") {
				t.Errorf("losses = %+v, want the job directory's branch", doc.Losses)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
			if _, err := watch.LoadStagedRecord(f.root, cleanupReviewHandle); err != nil {
				t.Errorf("the staged record is gone: %v", err)
			}
		})
	}
}
