package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Issue 1054: the session-start hook provisions an ephemeral instance that a
// reap later judges with the same removal rule. It records the pre-warmed
// .claude/settings.local.json right after provisioning, as dispatch and
// watch do, so the reap doesn't keep the instance on niwa's own file.
func TestSessionStart1054_RecordsThePrewarmedSettingsFile(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	rec := stubProvision(t, "")
	inner := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, n int) (provisionResult, error) {
		res, err := inner(ctx, r, cwd, namePrefix, sep, n)
		if err != nil {
			return res, err
		}
		if err := writeMinimalInstanceState(res.Path); err != nil {
			return res, err
		}
		writePrewarmLocalSettings(t, res.Path)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = inner })

	out, stderr, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v\n%s", err, stderr)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("stdout is not the one JSON document: %v\n%q", err, out)
	}

	state, err := workspace.LoadState(rec.result.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(rec.result.Path, filepath.FromSlash(prewarmedLocalSettingsRel))
	for _, mf := range state.ManagedFiles {
		if filepath.Clean(mf.Path) == want {
			if mf.ContentHash != workspace.HashBytes([]byte(prewarmLocalSettings)) {
				t.Errorf("recorded hash %s isn't the pre-warmed bytes'", mf.ContentHash)
			}
			return
		}
	}
	t.Fatalf("the hook didn't record %s in the instance's managed files: %+v", prewarmedLocalSettingsRel, state.ManagedFiles)
}
