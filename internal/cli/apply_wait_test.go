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

	"github.com/tsukumogami/niwa/internal/workspace"
)

// shortLockWait makes takeInstanceLockWait give up quickly and isolates the
// lock files under a temp home.
func shortLockWait(t *testing.T, wait time.Duration) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	w, p := instanceLockWait, instanceLockPoll
	instanceLockWait, instanceLockPoll = wait, 5*time.Millisecond
	t.Cleanup(func() { instanceLockWait, instanceLockPoll = w, p })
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
	hold, err := takeInstanceLock(dir, "holder")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	start := time.Now()
	_, err = takeInstanceLockWait(dir, "waiter")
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
	hold, err := takeInstanceLock(dir, "holder")
	if err != nil {
		t.Fatal(err)
	}
	var released atomic.Bool
	go func() {
		time.Sleep(100 * time.Millisecond)
		released.Store(true)
		hold()
	}()
	release, err := takeInstanceLockWait(dir, "waiter")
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
	hold, err := takeInstanceLock(inst, "removal")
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
	hold, err := takeInstanceLock(inst, "removal")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	before, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))

	err = runApplyAtRoot(t, root, withCascade)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("err = %v, want a busy refusal", err)
	}
	after, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))
	if string(before) != string(after) {
		t.Errorf("the refused apply changed the marker")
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
	if !strings.Contains(stderr, "warning: skipped ") && strings.Contains(stderr, "inst-1: instance inst-1 is half-removed") {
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
