package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// shortLockWait makes provision.TakeLock give up quickly and isolates the
// lock files under a temp home.
func shortLockWait(t *testing.T, wait time.Duration) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	w, p := provision.LockWait, provision.LockPoll
	provision.LockWait, provision.LockPoll = wait, 5*time.Millisecond
	t.Cleanup(func() { provision.LockWait, provision.LockPoll = w, p })
}

func setLifecycle(t *testing.T, dir, lifecycle string) {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lifecycle = lifecycle
	if err := workspace.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
}

func TestTakeInstanceLockWait_IsBounded(t *testing.T) {
	shortLockWait(t, 150*time.Millisecond)
	dir := t.TempDir()
	hold, err := instancelock.Take(dir, "holder")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	start := time.Now()
	_, err = provision.TakeLock(dir, "waiter")
	elapsed := time.Since(start)
	if !errors.Is(err, workspace.ErrLockHeld) {
		t.Fatalf("err = %v, want a held lock", err)
	}
	if elapsed < 100*time.Millisecond || elapsed > 5*time.Second {
		t.Errorf("waited %v, want about 150ms", elapsed)
	}
}

func TestTakeInstanceLockWait_TakesALockReleasedMidWait(t *testing.T) {
	shortLockWait(t, 5*time.Second)
	dir := t.TempDir()
	hold, err := instancelock.Take(dir, "holder")
	if err != nil {
		t.Fatal(err)
	}
	var released atomic.Bool
	go func() {
		time.Sleep(100 * time.Millisecond)
		released.Store(true)
		hold()
	}()
	release, err := provision.TakeLock(dir, "waiter")
	if err != nil {
		t.Fatalf("takeInstanceLockWait: %v", err)
	}
	defer release()
	if !released.Load() {
		t.Error("took the lock before it was released")
	}
}

func TestRunApply_WaitsForALockHeldBriefly(t *testing.T) {
	shortLockWait(t, 5*time.Second)
	root, inst := setupRootScopeFixture(t)
	hold, err := instancelock.Take(inst, "removal")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		hold()
	}()
	if err := runApplyAtRoot(t, root, withCascade); err != nil {
		t.Fatalf("apply failed instead of waiting: %v", err)
	}
}

func TestRunApply_RefusesAfterTheWaitAndWritesNothing(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	root, inst := setupRootScopeFixture(t)
	hold, err := instancelock.Take(inst, "removal")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	before, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))
	listing := dirListing(t, inst)

	start := time.Now()
	err = runApplyAtRoot(t, root, withCascade)
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("err = %v, want a busy refusal", err)
	}
	// Waited out the wait, and gave up within it rather than hanging.
	if took < 90*time.Millisecond || took > 10*time.Second {
		t.Errorf("apply refused after %v, want about the 100ms wait", took)
	}
	after, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))
	if string(before) != string(after) {
		t.Errorf("the refused apply changed the marker")
	}
	if got := dirListing(t, inst); got != listing {
		t.Errorf("the refused apply changed the directory:\nbefore: %s\nafter: %s", listing, got)
	}
}

// dirListing is every path under dir, sorted, as one string.
func dirListing(t *testing.T, dir string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(paths, "\n")
}

// With the marker saying removing and the lock held, an apply waits and then
// refuses with a message that names the removal.
func TestRunApply_RefusalNamesTheRemovalWhenTheMarkerSaysSo(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	_, inst := setupRootScopeFixture(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	setLifecycle(t, inst, workspace.LifecycleRemoving)
	hold, err := instancelock.Take(inst, "removal")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	_, err = runApplyIn(t, inst, nil, withNoScopeFlag)
	if err == nil || !strings.Contains(err.Error(), "being removed") {
		t.Fatalf("err = %v, want a refusal naming the removal", err)
	}
}

func TestRunApply_RefusesAnInstanceThatIsNotReady(t *testing.T) {
	for _, tc := range []struct{ lifecycle, word string }{
		{workspace.LifecycleProvisioning, "half-made"},
		{workspace.LifecycleRemoving, "half-removed"},
	} {
		t.Run(tc.lifecycle, func(t *testing.T) {
			shortLockWait(t, 100*time.Millisecond)
			root, inst := setupRootScopeFixture(t)
			setLifecycle(t, inst, tc.lifecycle)
			before, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))

			_ = root
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			_, err := runApplyIn(t, inst, nil, withNoCascade)
			if err == nil || !strings.Contains(err.Error(), tc.word) || !strings.Contains(err.Error(), "niwa destroy") {
				t.Fatalf("err = %v, want a %s refusal naming niwa destroy", err, tc.word)
			}
			if strings.Contains(err.Error(), "--force") || strings.Contains(err.Error(), "--discard") {
				t.Errorf("the refusal offers a flag that skips the keep rules: %v", err)
			}
			after, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))
			if string(before) != string(after) {
				t.Errorf("the refused apply changed the marker")
			}
		})
	}
}

func TestRunApply_CascadeSkipsAnInstanceThatIsNotReady(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	root, first := setupRootScopeFixture(t)
	second := addFixtureInstance(t, root, "inst-2")
	setLifecycle(t, first, workspace.LifecycleRemoving)

	err, stderr := runApplyAtRootCapturing(t, root)
	if err != nil {
		t.Fatalf("the cascade failed on a half-removed instance: %v", err)
	}
	if !strings.Contains(stderr, "warning: skipped ") || !strings.Contains(stderr, "inst-1: instance inst-1 is half-removed") {
		t.Errorf("no skip warning for the half-removed instance:\n%s", stderr)
	}
	if st, err := workspace.LoadState(second); err != nil || st.LastApplied.IsZero() {
		t.Errorf("the ready instance wasn't applied: %+v, %v", st, err)
	}
	if st, _ := workspace.LoadState(first); st.LastApplied.IsZero() == false {
		t.Errorf("the half-removed instance was applied")
	}
}

func TestApplyInstanceGuarded_MissingDirectoryFailsWithoutRecreatingIt(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	gone := filepath.Join(t.TempDir(), "gone")
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	skipped, err := applyInstanceGuarded(cmd, nil, nil, "", gone, false)
	if skipped || err == nil {
		t.Fatalf("skipped=%v err=%v, want a failure", skipped, err)
	}
	if _, statErr := os.Stat(gone); statErr == nil {
		t.Errorf("the directory was recreated")
	}
}

// restoreStateAfter puts the instance's marker back when the test ends, for a
// test whose cases share one instance.
func restoreStateAfter(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, ".niwa", "instance.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(path, data, 0o644) })
}

// A create of a name whose instance lock is held waits, then refuses with the
// busy message, and the directory it would have built doesn't appear.
func TestRunCreate_RefusesAHeldLockAndWritesNothing(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root, _ := setupRootScopeFixture(t)
	target := filepath.Join(root, "cascade-ws+held")
	hold, err := instancelock.Take(target, "removal")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	savedName := createName
	createName = "held"
	t.Cleanup(func() { createName = savedName })
	t.Chdir(root)
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	start := time.Now()
	err = runCreate(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("runCreate err = %v, want a busy refusal", err)
	}
	if took := time.Since(start); took < 90*time.Millisecond {
		t.Errorf("create refused after %v, before the lock wait ran out", took)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Errorf("the refused create left %s behind", target)
	}
}

// A refusal names the removal only when the marker says removing; a lock held
// by anything else reads as plain busy.
func TestBusyInstanceError_NamesARemovalOnlyWhenTheMarkerSaysSo(t *testing.T) {
	root := t.TempDir()
	removing := seedInstance(t, root, "removing", 1)
	setLifecycle(t, removing, workspace.LifecycleRemoving)
	plain := seedInstance(t, root, "plain", 2)
	lockErr := errors.New("held")

	if got := provision.BusyError(removing, lockErr).Error(); !strings.Contains(got, "being removed") {
		t.Errorf("a removing marker's refusal = %q, want it to name the removal", got)
	}
	got := provision.BusyError(plain, lockErr).Error()
	if strings.Contains(got, "being removed") || !strings.Contains(got, "busy") {
		t.Errorf("a ready instance's refusal = %q, want plain busy", got)
	}
}

// A root apply takes the workspace apply lock before it takes any instance's
// lock: while the apply waits on a held instance lock, the apply lock is
// already held, so the pass's trim (which holds an instance lock and only
// tries the apply lock) can't take it. Releasing the instance lock lets the
// apply finish and release both.
func TestRunApply_TakesTheApplyLockBeforeTheInstanceLock(t *testing.T) {
	shortLockWait(t, 5*time.Second)
	root, inst := setupRootScopeFixture(t)
	hold, err := instancelock.Take(inst, "removal")
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			hold()
		}
	}()

	done := make(chan error, 1)
	go func() { done <- runApplyAtRoot(t, root, withCascade) }()

	sawHeld := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		release, tryErr := removalpass.TryApplyLockFunc(root)
		if tryErr == nil {
			release()
			continue
		}
		sawHeld = errors.Is(tryErr, workspace.ErrLockHeld)
		break
	}
	if !sawHeld {
		t.Error("the apply lock was never held while the apply waited on the instance lock")
	}
	select {
	case err := <-done:
		t.Fatalf("the apply finished while the instance lock was held: %v", err)
	default:
	}

	hold()
	released = true
	if err := <-done; err != nil {
		t.Fatalf("apply after the instance lock freed: %v", err)
	}
	release, err := removalpass.TryApplyLockFunc(root)
	if err != nil {
		t.Fatalf("the apply kept the apply lock after finishing: %v", err)
	}
	release()
}

// A workspace retry on a half-made or half-removed instance names `niwa
// destroy` as the way out and offers no force flag.
func TestWorkspaceRetryRefusalNamesDestroyAndNoForce(t *testing.T) {
	for _, lifecycle := range []string{workspace.LifecycleProvisioning, workspace.LifecycleRemoving} {
		t.Run(lifecycle, func(t *testing.T) {
			folder, _, _ := madeForRetry(t, "missing")
			instancePath := filepath.Join(folder, "acme")
			setLifecycle(t, instancePath, lifecycle)
			out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
			}
			if !strings.Contains(out, "niwa destroy") {
				t.Errorf("the refusal doesn't name niwa destroy:\n%s", out)
			}
			for _, bad := range []string{"--force", "--discard"} {
				if strings.Contains(out, bad) {
					t.Errorf("the refusal offers %s:\n%s", bad, out)
				}
			}
		})
	}
}
