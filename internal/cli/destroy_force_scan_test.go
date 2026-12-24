package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// hungGitArgs is what a hung git's process runs as, once the wrapper's shell
// has become it.
const hungGitArgs = "sleep 120"

// hangStatusGitWrapper puts a git on PATH that sleeps far past any deadline on
// a porcelain v2 status and runs the real git otherwise. Each hung git first
// leaves a file named by its process id in pidDir.
func hangStatusGitWrapper(t *testing.T, pidDir string) {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
	case "$a" in
	--porcelain=v2) : > '%s'/$$; exec %s ;;
	esac
done
exec '%s' "$@"
`, pidDir, hungGitArgs, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// stopHungGits stops every hung git pidDir names that is still running, and
// waits until it is gone. A process id is only signalled while it still runs
// as the wrapper's sleep, so one the system has given to another process is
// left alone.
func stopHungGits(t *testing.T, pidDir string) {
	t.Helper()
	entries, err := os.ReadDir(pidDir)
	if err != nil {
		t.Errorf("reading the hung gits' process ids: %v", err)
		return
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			t.Errorf("%s isn't a process id", e.Name())
			continue
		}
		hung := func() bool {
			// ps exits non-zero, with nothing printed, for a process that is gone.
			out, _ := exec.Command("ps", "-o", "args=", "-p", e.Name()).Output()
			return strings.TrimSpace(string(out)) == hungGitArgs
		}
		for end := time.Now().Add(10 * time.Second); hung(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("the hung git, process %d, is still running after SIGKILL", pid)
				break
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// forcedHangDirEnv names the directory the hung gits' process ids go to. It is
// set only in the test binary TestRunDestroy_ForceGivesUpOnAScanWhoseGitHangs
// starts.
const forcedHangDirEnv = "NIWA_TEST_FORCED_HANG_DIR"

// forcedHangPassed is the line that child prints once every check has passed.
// A child that ran no test, or not all of it, doesn't print it.
const forcedHangPassed = "the forced destroy gave up on the hung scan"

// A scan whose git hangs is given up on at the deadline: the forced destroy
// finishes, removes the instance and records the timed-out scan.
//
// The destroy runs in this test binary started again. The scan it gives up on
// goes on in its goroutine and, as its last step, reads
// removalpass.DestroyForceScanDeadline. Nothing tells the test when that read
// is over, so a test that put the variable back would race with it
// (niwa#1660). The child
// sets the variable before the scan starts, never puts it back, and ends
// without running its cleanups. This process owns the directory everything is
// made under, and stops a git that outlived the child before removing it.
func TestRunDestroy_ForceGivesUpOnAScanWhoseGitHangs(t *testing.T) {
	if pidDir := os.Getenv(forcedHangDirEnv); pidDir != "" {
		forcedDestroyOfAHungScan(t, pidDir)
		if !t.Failed() {
			fmt.Println(forcedHangPassed)
			os.Exit(0) // 66 instead when the race detector reported a race
		}
		return
	}

	realGit(t) // skips here, not in the child, when git isn't installed
	scratch := canonicalTempDir(t)
	pidDir, tmp := filepath.Join(scratch, "pids"), filepath.Join(scratch, "tmp")
	for _, d := range []string{pidDir, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Registered after the directory's own removal, so it runs before it.
	t.Cleanup(func() { stopHungGits(t, pidDir) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRunDestroy_ForceGivesUpOnAScanWhoseGitHangs$", "-test.count=1")
	cmd.Env = append(os.Environ(), forcedHangDirEnv+"="+pidDir, "TMPDIR="+tmp)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the test binary, started again: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), forcedHangPassed+"\n") {
		t.Fatalf("the test binary, started again, didn't run this test's checks:\n%s", out)
	}
	if hung, err := os.ReadDir(pidDir); err != nil || len(hung) == 0 {
		t.Errorf("no git hung (%v), so no scan was there to give up on", err)
	}
}

// forcedDestroyOfAHungScan is the child's part of
// TestRunDestroy_ForceGivesUpOnAScanWhoseGitHangs.
func forcedDestroyOfAHungScan(t *testing.T, pidDir string) {
	root, home, _ := forcedScanFixture(t)
	hangStatusGitWrapper(t, pidDir)
	removalpass.DestroyForceScanDeadline, removalpass.PassDeadline = time.Second, time.Second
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
