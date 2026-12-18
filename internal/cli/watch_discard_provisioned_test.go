package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Issue 1209: niwa watch discard kept review instances that held nothing of
// the person's. The outside check counted files niwa delivered into the
// instance while provisioning it (a tool a workspace setup script builds
// under .claude/bin) and the review's own draft as work outside every
// repository. These tests use the same staged-pass harness as the 1034
// tests, with a provisioning step that also writes what a workspace setup
// script writes at the instance root. They mutate package globals, so none
// of them runs in parallel.

// setupScriptToolRel is where the workspace setup script stand-in writes
// its tool, relative to the instance.
const setupScriptToolRel = ".claude/bin/workflow-tool"

// setupScriptToolBytes is what the stand-in writes there.
const setupScriptToolBytes = "#!/bin/sh\necho workflow-tool\n"

// provisionWithSetupScript makes every provisioning after it also write
// setupScriptToolRel at the instance root, as a workspace setup script run
// during provisioning does, before the stage writes anything of its own.
func provisionWithSetupScript(t *testing.T) {
	t.Helper()
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		p := filepath.Join(res.Path, filepath.FromSlash(setupScriptToolRel))
		writeTestFile(t, p, setupScriptToolBytes)
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
}

// setupScriptReview stages one review whose provisioning ran the pre-warm
// and the setup script stand-in, and returns the harness and its record.
func setupScriptReview(t *testing.T) (*discardEnv, watch.StagedRecord) {
	t.Helper()
	// The setup script stand-in wraps provisioning before the pre-warm
	// stand-in that newPrewarmDiscardEnv installs, so both run.
	d := newSetupScriptDiscardEnv(t)
	rec := d.recordFor(t, 1)
	if _, err := os.Stat(filepath.Join(rec.InstancePath, filepath.FromSlash(setupScriptToolRel))); err != nil {
		t.Fatalf("the staged instance doesn't hold %s: %v", setupScriptToolRel, err)
	}
	return d, rec
}

// newSetupScriptDiscardEnv is newPrewarmDiscardEnv with the setup script
// stand-in in place too.
func newSetupScriptDiscardEnv(t *testing.T) *discardEnv {
	t.Helper()
	e, g := newStagedPassEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	provisionWithSetupScript(t)
	provisionWithPrewarm(t)
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
		return os.MkdirAll(checkoutDir, 0o755)
	}
	d := &discardEnv{capPassEnv: e, g: g, claude: &discardClaude{jobsDir: e.jobsDir}}
	d.destroyed = stubDestroyAll(t)
	d.claude.install(t)
	e.pass(t)
	d.captureSessions(t)
	prevTTY := IsStdinTTY
	IsStdinTTY = func() bool { return false }
	t.Cleanup(func() { IsStdinTTY = prevTTY })
	return d
}

// TestWatchDiscard1209_SetupScriptOutputDoesNotKeepTheInstance: a file a
// workspace setup script wrote while niwa provisioned the instance is
// niwa's delivery, not the person's work, so discard removes an instance
// holding only that and the pre-warmed settings file.
func TestWatchDiscard1209_SetupScriptOutputDoesNotKeepTheInstance(t *testing.T) {
	d, rec := setupScriptReview(t)

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if strings.Contains(out, "the removal rule kept its instance") {
		t.Fatalf("the rule kept the instance on niwa's own files:\n%s", out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("instance wasn't destroyed: %v\n%s", *d.destroyed, out)
	}
}
