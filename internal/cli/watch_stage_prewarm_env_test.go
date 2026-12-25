package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// stagePrewarmed stages a review in an instance whose provisioning left doc
// as the settings.local.json at its root, where the plugin pre-warm writes.
func stagePrewarmed(t *testing.T, doc string) (root, inst string, launches int, err error) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	client := newPullHeadServer(t)
	cmd, _, _ := newWatchCharCmd()

	provision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := provision(ctx, root, cwd, namePrefix, sep, n)
		if err != nil {
			return res, err
		}
		writeTestFile(t, filepath.Join(res.Path, ".claude", "settings.local.json"), doc)
		return res, nil
	}
	err = stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{})
	return root, fakes.provisioned.path, len(fakes.launches), err
}

// TestStageReview_PrewarmEnvStopsTheStage: niwa didn't write the env of a
// settings.local.json found at the instance root, so the stage starts no
// session, and its refusal names the entry and not the value.
func TestStageReview_PrewarmEnvStopsTheStage(t *testing.T) {
	_, _, launches, err := stagePrewarmed(t, `{"enabledPlugins":{"shirabe@shirabe":true},"env":{"NIWA_STAGE_PREWARM_SECRET":"value-prewarm"}}`)
	if err == nil || !strings.Contains(err.Error(), "NIWA_STAGE_PREWARM_SECRET") || strings.Contains(err.Error(), "value-prewarm") {
		t.Errorf("stageReview = %v, want a refusal naming the entry alone", err)
	}
	if launches != 0 {
		t.Errorf("launches = %d, want none", launches)
	}
}

// TestStageReview_PrewarmFileIsPinned: the plugin pre-warm runs during
// provisioning, so the settings.local.json it writes is in the instance
// before the stage. The stage digest pins it, and a wake accepts it.
func TestStageReview_PrewarmFileIsPinned(t *testing.T) {
	root, inst, _, err := stagePrewarmed(t, `{"enabledPlugins":{"shirabe@shirabe":true}}`)
	if err != nil {
		t.Fatalf("stageReview: %v", err)
	}

	handles, err := watch.ListStagedHandles(root)
	if err != nil || len(handles) != 1 {
		t.Fatalf("staged handles = %v, %v; want one", handles, err)
	}
	rec, err := watch.LoadStagedRecord(root, handles[0])
	if err != nil {
		t.Fatal(err)
	}
	cur, err := watch.ReviewSettingsDigest(inst)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := watch.ReviewSettingsDigestKeepsFile(rec.SettingsDigest, cur, ".claude/settings.local.json")
	if err != nil || !kept {
		t.Fatalf("staged digest doesn't pin the stripped pre-warm file: kept=%v err=%v", kept, err)
	}
	if err := checkReviewSettingsFiles(inst, rec, snapshotReviewSettings(inst)); err != nil {
		t.Fatalf("the wake check refuses the stripped pre-warm file: %v", err)
	}
}
