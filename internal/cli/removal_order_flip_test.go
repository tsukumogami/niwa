package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// lifecycleAt reads the marker's lifecycle in dir for a hook that runs inside
// a removal step; a read that fails is reported and reads as empty.
func lifecycleAt(t *testing.T, dir string) string {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Errorf("reading the marker: %v", err)
		return ""
	}
	return st.EffectiveLifecycle()
}

// The flip comes before the removal record on destroy: the marker reads
// removing when the record is written, and the record is written before the
// directory goes.
func TestRemovalOrder_DestroyFlipsBeforeTheRemovalRecord(t *testing.T) {
	root, _, _ := destroyReleaseFixture(t)
	inst := filepath.Join(root, "alpha")
	var atRecord string
	prev := removalpass.WriteRemovalRecordFunc
	removalpass.WriteRemovalRecordFunc = func(r string, rec release.Removal) (string, error) {
		atRecord = lifecycleAt(t, inst)
		return prev(r, rec)
	}
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })

	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy = %v", err)
	}
	if atRecord != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q when the removal record was written; want removing", atRecord)
	}
	assertPath(t, inst, false)
}

// The flip comes before the claude rm and the worktree walk on niwa cleanup.
func TestRemovalOrder_CleanupFlipsBeforeClaudeRmAndTheWalk(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	t.Cleanup(func() { unlockTree(f.inst) })

	var atRm, atWalk string
	f.rmHook = func() { atRm = lifecycleAt(t, f.inst) }
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		atWalk = lifecycleAt(t, instance)
		return prev.RemoveWorktree(instance, workTree, adminDir)
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup = %v", err)
	}
	if atRm != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q at claude rm; want removing", atRm)
	}
	if atWalk != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q at the worktree walk; want removing", atWalk)
	}
	assertPath(t, f.inst, false)
}

// The flip comes before the marked session's claude rm on the reap: the
// marker reads removing when claude rm runs.
func TestRemovalOrder_ReapFlipsBeforeTheMarkedClaudeRm(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	var atRm string
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		atRm = lifecycleAt(t, f.inst)
		return prev(ctx, id)
	}
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want 1\n%s", res.Reaped, f.stderr.String())
	}
	if atRm != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q at claude rm; want removing", atRm)
	}
}

// Once claude rm has removed the entry on cleanup, a worktree walk that
// stops before deleting anything doesn't put the marker back to ready: the
// removal has begun, so the instance stays half-removed for the retry.
func TestRemovalRetry_CleanupKeepsTheMarkerRemovingAfterClaudeRmRemovedTheEntry(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	t.Cleanup(func() { unlockTree(f.inst) })
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		return &removal.WalkStop{Path: workTree, Reason: "stopped before deleting anything: " + workTree}
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatalf("cleanup went on past a worktree that couldn't be removed\n%s", out)
	}
	if len(f.rms) != 1 {
		t.Fatalf("claude rm ran %d times; want 1", len(f.rms))
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleRemoving)
	assertPath(t, wt, true)
	if got := listedAs(t, f.root, tgtAlpha.instanceName); got != workspace.ListStateHalfRemoved {
		t.Errorf("listed as %q, want half-removed", got)
	}
}

// The same on the reap: a marked session removed by claude rm and an
// instance removal that then fails before it begins leaves the marker
// removing and the unit half-removed, not ready.
func TestRemovalRetry_ReapKeepsTheMarkerRemovingAfterAMarkedSessionWasRemoved(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	prev := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(plan *workspace.DestroyPlan, path string) error {
		return errors.New("removing it failed before it began")
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prev })

	res := f.run(t)
	if res.Reaped != 0 {
		t.Fatalf("reaped %d; want the unit kept\n%s", res.Reaped, f.stderr.String())
	}
	if len(f.fake.removed) != 1 {
		t.Fatalf("claude rm ran %d times; want 1", len(f.fake.removed))
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleRemoving)
	if !strings.Contains(f.stderr.String(), "removing it failed") {
		t.Errorf("the kept line doesn't say why:\n%s", f.stderr.String())
	}
	if _, err := os.Lstat(f.inst); err != nil {
		t.Errorf("the instance is gone: %v", err)
	}
}

// The flip comes before the removal record on niwa cleanup: a released
// detached HEAD makes cleanup write a record, and the marker reads removing
// when it is written.
func TestRemovalOrder_CleanupFlipsBeforeTheRemovalRecord(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	passGit(t, clone, "checkout", "-q", "--detach")
	writeTestFile(t, filepath.Join(clone, "work.txt"), "detached work\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "detached work")
	head := gitIn(t, clone, "rev-parse", "HEAD")
	st, err := workspace.LoadState(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	created := st.Created
	if created.IsZero() {
		created = time.Now().Add(-2 * time.Hour).UTC()
		st.Created = created
		if err := workspace.SaveState(f.inst, st); err != nil {
			t.Fatal(err)
		}
	}
	if err := release.Put(enginebase.HomeDir(), f.root, tgtAlpha.instanceName, created, release.Release{
		Item: release.Item{Repo: "app", Kind: release.KindDetached, Name: "app"}, Commit: head,
		Proof: stubPriorProof, Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}

	var atRecord string
	prev := removalpass.WriteRemovalRecordFunc
	removalpass.WriteRemovalRecordFunc = func(r string, rec release.Removal) (string, error) {
		atRecord = lifecycleAt(t, f.inst)
		return prev(r, rec)
	}
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup = %v", err)
	}
	if atRecord != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q when the removal record was written; want removing", atRecord)
	}
	assertPath(t, f.inst, false)
}
