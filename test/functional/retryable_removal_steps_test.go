package functional

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retryable_removal_steps_test.go holds the steps for the retryable-removal
// feature: a fault the harness plants inside the instance, and the steps
// that lift it again.

// lockedDirectoryName is the directory the plant command makes read-only.
const lockedDirectoryName = "myapp"

// theWorkersInstanceStillHoldsAReadOnlyDirectory checks that the fault the
// plant command made is really there: a directory under the worker's
// instance that the owner can't write, so a delete that reaches it stops. The
// removal moves it into the staging directory first, so it is looked for
// anywhere under the instance.
func theWorkersInstanceStillHoldsAReadOnlyDirectory(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	_ = s
	found := ""
	_ = filepath.WalkDir(rs.instancePath, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || !strings.HasSuffix(d.Name(), lockedDirectoryName) {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.Mode().Perm()&0o200 == 0 {
			found = p
		}
		return nil
	})
	if found == "" {
		return fmt.Errorf("no read-only %q directory under %s", lockedDirectoryName, rs.instancePath)
	}
	return nil
}

// theFaultIsLifted makes every directory under the worker's instance
// writable again, and stops the plant command from running a second time.
func theFaultIsLifted(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	s.envOverrides["NIWA_TEST_REMOVAL_PLANT_CMD"] = ""
	makeWritable(rs.instancePath)
	return nil
}

// makeWritable gives every directory under root the owner's write bit, so a
// removal can delete it and the sandbox can be cleaned up.
func makeWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}

// theOutputNamesTheWorkersSession checks the last command's standard output
// for the worker's short session id, the one niwa sessions prints.
func theOutputNamesTheWorkersSession(ctx context.Context, verb string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	short := fillWorkerPlaceholders(rs, "{short-id}")
	has := strings.Contains(s.stdout, short)
	switch {
	case verb == "names" && !has:
		return fmt.Errorf("the output doesn't name the worker's session %s:\n%s", short, s.stdout)
	case verb == "does not name" && has:
		return fmt.Errorf("the output still names the worker's session %s:\n%s", short, s.stdout)
	}
	return nil
}

// iRunWhileARemovalHoldsTheInstanceLock runs command on the worker while the
// worker's instance lock is held the way a running removal holds it, and lets
// it go after the given number of seconds. The command writes into the
// instance, so it waits for the lock; the step fails if it came back before
// the lock was let go, since then nothing was waited for.
func iRunWhileARemovalHoldsTheInstanceLock(ctx context.Context, command string, seconds int) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	release, err := filelock.TryFileLock(workspace.InstanceLockPath(s.homeDir, rs.instancePath), "niwa destroy (pid 4242)")
	if err != nil {
		return ctx, fmt.Errorf("taking the instance lock: %w", err)
	}
	hold := time.Duration(seconds) * time.Second
	time.AfterFunc(hold, release)
	start := time.Now()
	if err := runNiwa(s, s.workspaceRoot, fillWorkerPlaceholders(rs, command)); err != nil {
		return ctx, err
	}
	if elapsed := time.Since(start); elapsed < hold {
		return ctx, fmt.Errorf("the command returned after %s, before the lock was let go at %s, so it didn't wait", elapsed, hold)
	}
	return ctx, nil
}

// registerRetryableRemovalSteps wires the retryable-removal steps. Called from
// initializeScenario.
func registerRetryableRemovalSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the worker's instance still holds a read-only directory$`, theWorkersInstanceStillHoldsAReadOnlyDirectory)
	ctx.Step(`^the output (names|does not name) the worker's session$`, theOutputNamesTheWorkersSession)
	ctx.Step(`^I run "([^"]*)" on the worker while a removal holds its instance lock for (\d+) seconds?$`, iRunWhileARemovalHoldsTheInstanceLock)
	ctx.Step(`^the harness lifts the read-only fault$`, theFaultIsLifted)
	// A failed scenario must not leave a read-only directory in the sandbox.
	ctx.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if _, rs, err := retaskState(ctx); err == nil && rs.instancePath != "" {
			makeWritable(rs.instancePath)
		}
		return ctx, nil
	})
}
