package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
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
		// Written after the real provisioner returned, so recorded here as
		// Create's own record does for a real setup script's output.
		if err := workspace.RecordProvisionedFiles(res.Path); err != nil {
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
		passGit(t, filepath.Dir(checkoutDir), "init", "-q", checkoutDir)
		return nil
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

// TestWatchDiscard1209_AChangedSetupScriptFileGoesWithTheInstance: a file
// provisioning delivered under .claude is in the digest taken at staging, so
// once something changes it discard names it and deletes it with the instance.
func TestWatchDiscard1209_AChangedSetupScriptFileGoesWithTheInstance(t *testing.T) {
	d, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, filepath.FromSlash(setupScriptToolRel)), "#!/bin/sh\necho changed by the session\n")

	assertDiscardNamedEdit(t, d, rec, setupScriptToolRel)
}

// TestWatchDiscard1209_AFileAddedAfterProvisioningKeepsTheInstance: a file
// written beside the delivered ones after provisioning returned was never
// recorded, and keeps the instance.
func TestWatchDiscard1209_AFileAddedAfterProvisioningKeepsTheInstance(t *testing.T) {
	d, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, ".claude", "bin", "another-tool"), "#!/bin/sh\n")

	out := assertDiscardKept(t, d, rec, ".claude/bin/another-tool")
	if strings.Contains(out, setupScriptToolRel) {
		t.Errorf("the kept line names the delivered file too:\n%s", out)
	}
}

// TestWatchDiscard1209_TheReviewDraftGoesWithTheInstanceAndIsNamed: the
// review's draft at its fixed path is the review flow's output, and the
// person discarding the review is told it goes: discard removes the
// instance and names the draft, with --yes too.
func TestWatchDiscard1209_TheReviewDraftGoesWithTheInstanceAndIsNamed(t *testing.T) {
	d, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if strings.Contains(out, "the removal rule kept its instance") {
		t.Fatalf("the rule kept the instance on the review's draft:\n%s", out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("instance wasn't destroyed: %v\n%s", *d.destroyed, out)
	}
	want := "niwa watch: removed review draft " + watch.DefaultDraftRelPath + " with the instance of "
	if !strings.Contains(out, want) {
		t.Errorf("discard doesn't name the draft it removed (want %q):\n%s", want, out)
	}
}

// TestWatchDiscard1209_ADraftBesideOtherWorkStillKeeps: the draft counts as
// discarded, nothing else does. Another file the session wrote keeps the
// instance, the kept line names that file alone, and no draft is reported
// removed.
func TestWatchDiscard1209_ADraftBesideOtherWorkStillKeeps(t *testing.T) {
	d, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
	writeTestFile(t, filepath.Join(rec.InstancePath, "agent-notes.txt"), "a note\n")

	out := assertDiscardKept(t, d, rec, "agent-notes.txt")
	if strings.Contains(out, "removed review draft") {
		t.Errorf("a draft in a kept instance was reported removed:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)); err != nil {
		t.Errorf("the kept instance lost its draft: %v", err)
	}
}

// TestWatchDiscard1209_ADraftDirectoryKeepsTheInstance: only a regular file
// at the draft's path is the review's draft. A directory there is judged
// like any other path and keeps the instance.
func TestWatchDiscard1209_ADraftDirectoryKeepsTheInstance(t *testing.T) {
	d, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath, "inner.md"), "a note\n")

	assertDiscardKept(t, d, rec, watch.DefaultDraftRelPath)
}

// TestKeptByRule1209_TheDraftKeepsOutsideDiscard: only discard names the
// draft to the person, so every other caller of the rule (a pass's prune, a
// rollback) still keeps an instance on it.
func TestKeptByRule1209_TheDraftKeepsOutsideDiscard(t *testing.T) {
	_, rec := setupScriptReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)

	root := filepath.Dir(rec.InstancePath)
	var out strings.Builder
	if !keptByRule(&out, root, rollbackUnit{InstancePath: rec.InstancePath, Liveness: removal.LivenessGone}) {
		t.Fatalf("the rule passed an instance holding a draft nobody discarded:\n%s", out.String())
	}
	if !strings.Contains(out.String(), watch.DefaultDraftRelPath) {
		t.Errorf("the kept line doesn't name the draft:\n%s", out.String())
	}

	// The same instance, with the draft named as discarded, passes: the
	// draft is all that kept it.
	out.Reset()
	if keptByRule(&out, root, rollbackUnit{InstancePath: rec.InstancePath, Liveness: removal.LivenessGone, Discarded: []string{watch.DefaultDraftRelPath}}) {
		t.Fatalf("the rule kept the instance with its draft discarded:\n%s", out.String())
	}
}
