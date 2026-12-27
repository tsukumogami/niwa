package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
)

// resetLockFixture is a reset-able instance: a clean clone, a config the
// reset treats as cloned (a .git directory, so no network reconcile runs),
// and the lock files isolated under a temp home with a short wait.
func resetLockFixture(t *testing.T) (root, inst string) {
	t.Helper()
	root, inst, _ = resetCheckInstance(t, nil)
	if err := os.MkdirAll(filepath.Join(root, ".niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	shortLockWait(t, 100*time.Millisecond)
	return root, inst
}

// A reset holds the instance lock across its destroy and its create: at the
// seam between them the instance directory is already gone, and no other taker
// can get the lock.
func TestReset_HoldsTheLockBetweenDestroyAndCreate(t *testing.T) {
	_, inst := resetLockFixture(t)
	stop := errors.New("stop before the create")
	var probed bool
	prev := resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetBetweenDestroyAndCreate = prev })
	resetBetweenDestroyAndCreate = func(dir string) error {
		probed = true
		// An apply started now waits for the lock the whole wait, then is
		// refused: it does not get in between.
		start := time.Now()
		if release, err := provision.TakeLock(dir, "apply"); err == nil {
			release()
			t.Errorf("an apply got the lock between the reset's destroy and its create")
		} else if took := time.Since(start); took < 90*time.Millisecond {
			t.Errorf("the apply gave up after %v instead of waiting", took)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("the instance still exists at the seam: it is not between destroy and create")
		}
		if release, err := instancelock.Take(dir, "probe"); err == nil {
			release()
			t.Errorf("another taker got the lock between the reset's destroy and its create")
		}
		return stop
	}

	err, stderr := runResetCheck(t)
	if !errors.Is(err, stop) {
		t.Fatalf("reset err = %v, want the seam's stop\nstderr:\n%s", err, stderr)
	}
	if !probed {
		t.Fatal("the seam was never reached")
	}
	// The hold is released when the reset returns.
	release, lockErr := instancelock.Take(inst, "after")
	if lockErr != nil {
		t.Fatalf("the reset kept the lock after returning: %v", lockErr)
	}
	release()
}

// A held lock makes reset wait, then refuse like apply does, before it checks
// or destroys anything.
func TestReset_WaitsForAHeldLockThenRefuses(t *testing.T) {
	root, inst := resetLockFixture(t)
	hold, err := instancelock.Take(inst, "apply")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	prev := resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetBetweenDestroyAndCreate = prev })
	resetBetweenDestroyAndCreate = func(string) error {
		t.Error("the reset went on to destroy an instance whose lock another command held")
		return nil
	}
	before, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))

	start := time.Now()
	err, _ = runResetCheck(t)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("reset err = %v, want a busy refusal", err)
	}
	if time.Since(start) < 90*time.Millisecond {
		t.Errorf("reset refused after %v, before the wait ran out", time.Since(start))
	}
	assertInstancesExist(t, root, "alpha")
	after, _ := os.ReadFile(filepath.Join(inst, ".niwa", "instance.json"))
	if string(before) != string(after) {
		t.Errorf("the refused reset changed the marker")
	}
}

// A reset that runs through its create, under the one hold, succeeds: it
// doesn't take the lock a second time (which its own hold would refuse), the
// new instance is ready, and the lock is free afterwards.
func TestReset_RunsThroughItsCreateUnderOneHold(t *testing.T) {
	isolateProvisioning(t)
	root := fallbackWorkspace(t, false)
	if err := os.MkdirAll(filepath.Join(root, ".niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	name := "fb-cli+reset"
	inst := filepath.Join(root, name)
	if _, err := provisionInstance(context.Background(), root, root, 0, true, func(string) (string, bool, error) { return name, false, nil }); err != nil {
		t.Fatal(err)
	}
	chdirTo(t, root)
	prevForce := resetForce
	resetForce = true
	t.Cleanup(func() { resetForce = prevForce })

	var ran bool
	prev := resetBetweenDestroyAndCreate
	t.Cleanup(func() { resetBetweenDestroyAndCreate = prev })
	resetBetweenDestroyAndCreate = func(dir string) error {
		ran = true
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("the instance still exists between destroy and create")
		}
		return nil
	}

	err, stderr := runResetCheckNamed(t, name)
	if err != nil {
		t.Fatalf("reset: %v\nstderr:\n%s", err, stderr)
	}
	if !ran {
		t.Fatal("the reset never reached its create")
	}
	assertMadeReady(t, inst)
	assertLockFree(t, inst)
}

// runResetCheckNamed runs niwa reset of the named instance and returns its
// error and stderr.
func runResetCheckNamed(t *testing.T, name string) (error, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	err := runReset(cmd, []string{name})
	return err, stderr.String()
}
