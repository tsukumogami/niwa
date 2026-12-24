package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removal/removaltest"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A reap decides first and removes after: every check that can keep a unit
// holding a linked worktree runs before the first worktree is removed, and
// the worktrees are removed in place by the no-follow walk alone, after the
// flip to removing, the check after it, the last configuration read and the
// last session check. The reap removes no Claude session itself.

// decideFixture is the pass fixture with a listing that doesn't hold its
// session (deleted, so the session steps let it through), an on-reap
// command that logs each run, and a linked worktree at <instance>/wt on a
// pushed branch. It returns the fixture, the home, the claude fake and the
// on-reap log.
func decideFixture(t *testing.T) (passFixture, string, *fakeClaudeSessions, string) {
	t.Helper()
	f, home, fake, log := laterKeepFixture(t)
	worktreeUnit(t, f)
	return f, home, fake, log
}

// assertWorktreeIntact checks the worktree at <instance>/wt, its .git file
// and its admin directory are all still there.
func assertWorktreeIntact(t *testing.T, f passFixture) {
	t.Helper()
	for _, p := range []string{
		filepath.Join(f.inst, "wt", "README"),
		filepath.Join(f.inst, "wt", ".git"),
		filepath.Join(f.clone, ".git", "worktrees", "wt"),
	} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("the worktree isn't intact for a unit a check kept: %v", err)
		}
	}
}

// onListing calls hook with the call's number, from 1, before each claude
// agents listing the pass makes, then lists as before.
func onListing(t *testing.T, hook func(call int)) {
	t.Helper()
	prev := removalpass.ListClaudeSessionsFunc
	calls := 0
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		calls++
		hook(calls)
		return prev(ctx)
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
}

// onFlip calls hook right before the pass's flip to removing, the step after
// every check that can keep the unit and before the first removal.
func onFlip(t *testing.T, hook func()) {
	t.Helper()
	atFlip(t, hook)
}

// realGit is the git on PATH with its links resolved.
func realGit(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	if real, err = filepath.EvalSymlinks(real); err != nil {
		t.Fatal(err)
	}
	return real
}

// plantAtLastFlipRead puts a git on PATH that, once armed (the flip arms it),
// plants filter.x.clean in the linked worktree's repository the first time it
// lists the worktree's stash: the last git call of the check after the flip.
// Only the configuration read after that check can see the key.
func plantAtLastFlipRead(t *testing.T) {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	armed := filepath.Join(dir, "armed")
	script := fmt.Sprintf(`#!/bin/sh
wt=""
gd=""
stash=""
for a in "$@"; do
	case "$a" in
	--work-tree=*) wt="${a#--work-tree=}" ;;
	--git-dir=*) gd="${a#--git-dir=}" ;;
	stash) stash=1 ;;
	esac
done
case "$wt" in
*/wt)
	if [ -n "$stash" ] && [ -e '%s' ]; then
		rm -f '%s'
		'%s' --git-dir="$gd" config filter.x.clean cat
	fi
	;;
esac
exec '%s' "$@"
`, armed, armed, real, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	atFlip(t, func() { writeTestFile(t, armed, "x") })
}

// A keep at each check from the destroy's preparation to the last session
// check leaves the unit's worktree intact, the instance at its own path
// (renamed back once it was renamed), no claude rm run and no on-reap
// command run. At the last session check, a fresh listing that holds the
// unit's session again, running or stopped, keeps the unit.
func TestDecideFirst_AKeepAtEachCheckLeavesEveryWorktreeIntact(t *testing.T) {
	t.Run("destroy preparation", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		// A workspace file planted at the pass's listing, after the re-read:
		// the destroy's preparation refuses an instance that holds one.
		onListing(t, func(int) {
			writeTestFile(t, filepath.Join(f.inst, ".niwa", "workspace.toml"), "[workspace]\nname = \"planted\"\n")
		})
		keptAtActing(t, f, "the destroy was refused")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
	t.Run("flip", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		prev := removalpass.MarkRemovingFunc
		removalpass.MarkRemovingFunc = func(string) (string, error) { return "", fmt.Errorf("the marker can't be written") }
		t.Cleanup(func() { removalpass.MarkRemovingFunc = prev })
		keptAtActing(t, f, "its marker couldn't be written")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
	t.Run("check after the flip", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		onFlip(t, func() {
			writeTestFile(t, filepath.Join(f.clone, "late.txt"), "late\n")
		})
		keptAtActing(t, f, "changed during the pass: tools/app/late.txt")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
	t.Run("final configuration read", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		plantAtLastFlipRead(t)
		keptAtActing(t, f, "repository configuration names a program: filter.x.clean")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
	t.Run("last session check: a session now running", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		// The pass's first listing doesn't hold the unit's session; the
		// listing after the final configuration read holds it, running.
		onListing(t, func(call int) {
			if call >= 2 {
				row := passRow()
				row.PID = 4242
				fake.rows = []removalpass.ClaudeSessionRow{row}
			}
		})
		keptAtActing(t, f, "Claude session "+passSessionID[:8]+" is still running")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
	t.Run("last session check: a session newly listed, stopped", func(t *testing.T) {
		f, _, fake, log := decideFixture(t)
		// The pass's first listing doesn't hold the unit's session; the
		// listing after the final configuration read holds it, stopped.
		onListing(t, func(call int) {
			if call >= 2 {
				fake.rows = []removalpass.ClaudeSessionRow{passRow()}
			}
		})
		keptAtActing(t, f, "Claude session "+passSessionID[:8]+" still exists")
		assertWorktreeIntact(t, f)
		assertNoSessionStep(t, fake, log)
	})
}

// The worktree's removal runs no git: a wrapper on PATH logs no call from the
// walk's start to the instance's removal, no claude rm runs, and a directory
// outside the instance is unchanged. The walk runs in place, after the flip.
func TestDecideFirst_TheInPlaceWalkCallsNoGit(t *testing.T) {
	f, fake := swapPassUnit(t)
	log := gitCallLog(t)
	out := removaltest.NewOutside(t)
	lines := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "\n")
	}
	start, end := -1, -1
	prevRm := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, tree, admin string) error {
		if start < 0 {
			start = lines()
			assertMarkerReads(t, f.inst, workspace.LifecycleRemoving)
		}
		return prevRm.RemoveWorktree(instance, tree, admin)
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prevRm })
	prev := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
		end = lines()
		return p.Remove(at)
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prev })

	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || exists(f.inst) {
		t.Fatalf("reaped %d; want the unit removed\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	if start < 0 {
		t.Fatal("the worktree was never removed through the walk")
	}
	if end != start {
		b, _ := os.ReadFile(log)
		calls := strings.Split(strings.TrimSpace(string(b)), "\n")
		t.Fatalf("git calls from the first worktree removal to the instance's removal: %q", calls[start:end])
	}
	if len(fake.removed) != 0 {
		t.Fatalf("the reap ran claude rm: %q", fake.removed)
	}
	assertNoTombstone(t, f.root)
	out.AssertUnchanged(t)
}

// removerFunc is a worktree remover made of a function.
type removerFunc func(instance, tree, admin string) error

func (f removerFunc) RemoveWorktree(instance, tree, admin string) error {
	return f(instance, tree, admin)
}

// A walk stopped in place, by a directory swapped for a link between the
// walk's read of its type and its open, keeps the unit: nothing had been
// removed, so the marker goes back to ready, the path is named, no claude rm
// runs, and the link's target is unchanged.
func TestDecideFirst_AWalkStoppedInPlaceRestoresTheMarker(t *testing.T) {
	f, fake := swapPassUnit(t)
	out := removaltest.NewOutside(t)
	swapped := ""
	var swapErr error
	deep := filepath.Join(f.inst, "wt", "deep")
	t.Cleanup(removal.SetBeforeOpenHook(func(p string) {
		if swapped != "" || p != deep {
			return
		}
		swapped = p
		if swapErr = os.Rename(p, p+".swapped"); swapErr == nil {
			swapErr = os.Symlink(out.Dir, p)
		}
	}))
	keptAtActing(t, f, "changed during the pass: wt/deep")
	if swapped == "" || swapErr != nil {
		t.Fatalf("the swap inside the instance didn't run (%q, %v)", swapped, swapErr)
	}
	if len(fake.removed) != 0 {
		t.Errorf("the reap ran claude rm: %q", fake.removed)
	}
	out.AssertUnchanged(t)
}
