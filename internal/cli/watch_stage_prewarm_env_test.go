package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// TestStageReview_PrewarmEnvStrippedBeforeDigest: the plugin pre-warm runs
// during provisioning, so a settings.local.json it writes is in the instance
// before the stage withholds off-list env entries. The stage digest must pin
// the file after that strip: the recorded entry matches the stripped bytes,
// and the off-list entry is gone, so a wake can never accept a pre-warm file
// still holding it.
func TestStageReview_PrewarmEnvStrippedBeforeDigest(t *testing.T) {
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
		writeTestFile(t, filepath.Join(res.Path, ".claude", "settings.local.json"),
			`{"enabledPlugins":{"shirabe@shirabe":true},"env":{"NIWA_STAGE_PREWARM_SECRET":"x"}}`)
		return res, nil
	}

	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	inst := fakes.provisioned.path

	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	if env, ok := s["env"].(map[string]any); ok {
		if _, ok := env["NIWA_STAGE_PREWARM_SECRET"]; ok {
			t.Fatal("the off-list env entry in the pre-warm file survived the stage")
		}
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
	if err := checkReviewSettingsFiles(inst, rec.SettingsDigest, snapshotReviewSettings(inst)); err != nil {
		t.Fatalf("the wake check refuses the stripped pre-warm file: %v", err)
	}
}
