package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// niwa destroy --force is the route that always removes an instance its owner
// chose to drop. A scan that can't finish, or runs past its deadline, doesn't
// stop it: the instance goes, the rule's keeps are waived as before, and the
// scan itself is waived under the check scan, with the error as evidence.
//
// Every repository and wrapper here is under a temporary directory.

// forcedScanFixture is workspace alpha with a clone and a linked worktree,
// enginebase.HomeDir pointing at a temporary directory for the removal records.
func forcedScanFixture(t *testing.T) (root, home, clone string) {
	t.Helper()
	home = canonicalTempDir(t)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })

	root = destroyTestSetup(t, []string{"alpha"})
	clone, _ = workspaceWorktreeInstance(t, root, "alpha", "wt")
	fileRemoteRemovalEnv(t)
	chdirTo(t, root)
	return root, home, clone
}

func scanWaivedEntry(t *testing.T, home, root string) release.Waived {
	t.Helper()
	recs, err := release.Removals(home, root, time.Now(), "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("removal records %+v, %v; want one", recs, err)
	}
	for _, w := range recs[0].Waived {
		if w.Check == forcedScanCheck {
			return w
		}
	}
	t.Fatalf("the record's waived list has no scan entry: %+v", recs[0].Waived)
	return release.Waived{}
}

// A scan that can't read a worktree's repository (a configuration key that
// would run a program) refuses an unforced destroy; forced, the instance is
// removed, a waived scan line is printed and the record holds the entry.
func TestRunDestroy_ForceWaivesAScanThatFailed(t *testing.T) {
	root, home, clone := forcedScanFixture(t)
	passGit(t, clone, "config", "core.fsmonitor", markerScript(t, filepath.Join(t.TempDir(), "ran")))
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	w := scanWaivedEntry(t, home, root)
	if !strings.Contains(w.Evidence, "core.fsmonitor") {
		t.Errorf("scan entry evidence = %q, want the error naming core.fsmonitor", w.Evidence)
	}
	if line := "waived scan check: " + w.Evidence + "\n"; !strings.Contains(stderr.String(), line) {
		t.Errorf("stderr lacks %q:\n%s", line, stderr.String())
	}
}

// The same instance, unforced, refuses and removes nothing.
func TestRunDestroy_UnforcedStillRefusesAScanThatFailed(t *testing.T) {
	root, home, clone := forcedScanFixture(t)
	passGit(t, clone, "config", "core.fsmonitor", markerScript(t, filepath.Join(t.TempDir(), "ran")))
	quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil {
		t.Fatal("an unforced destroy went ahead after its scan failed")
	}
	var he *handRefusalError
	if errors.As(err, &he) {
		t.Logf("refused as a hand refusal: %v", err)
	}
	assertInstancesExist(t, root, "alpha")
	if _, err := os.Lstat(filepath.Join(root, "alpha", "app")); err != nil {
		t.Errorf("the clone was touched: %v", err)
	}
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

// hangStatusGitWrapper puts a git on PATH that sleeps far past any deadline on
// a porcelain v2 status and runs the real git otherwise.
func hangStatusGitWrapper(t *testing.T) {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
	case "$a" in
	--porcelain=v2) exec sleep 120 ;;
	esac
done
exec '%s' "$@"
`, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A scan whose git hangs is given up on at the deadline: the forced destroy
// finishes, removes the instance and records the timed-out scan.
func TestRunDestroy_ForceGivesUpOnAScanWhoseGitHangs(t *testing.T) {
	root, home, _ := forcedScanFixture(t)
	hangStatusGitWrapper(t)
	prevScan, prevPass := removalpass.DestroyForceScanDeadline, removalpass.PassDeadline
	removalpass.DestroyForceScanDeadline, removalpass.PassDeadline = time.Second, time.Second
	t.Cleanup(func() { removalpass.DestroyForceScanDeadline, removalpass.PassDeadline = prevScan, prevPass })
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	start := time.Now()
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr.String())
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("destroy --force took %s with git hanging; want it bounded by the deadlines", took)
	}
	if _, err := os.Lstat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	w := scanWaivedEntry(t, home, root)
	if !strings.Contains(w.Evidence, "deadline") {
		t.Errorf("scan entry evidence = %q, want it to name the deadline", w.Evidence)
	}
	if !strings.Contains(stderr.String(), "waived scan check: ") {
		t.Errorf("stderr lacks the waived scan line:\n%s", stderr.String())
	}
}
