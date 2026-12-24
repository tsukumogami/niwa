package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The apply lock: a root niwa apply rewrites what the workspace's instances
// hold, build trees included, so it holds the workspace's apply lock
// (workspace.ApplyLockPath) exclusively for its run, and the removal pass's
// trim tries the same lock, shared and without waiting, before it removes a
// build tree. While an apply holds it, the trim removes nothing in the
// workspace; while a trim holds it, an apply waits.

// applyLockWait bounds how long a root apply waits for the apply lock. Only
// another root apply or a trim holds it, and a trim holds it for the removal
// of one build tree. A variable so a test can shorten it.
var applyLockWait = 10 * time.Minute

// takeApplyLock takes the apply lock of the workspace at root for a root
// niwa apply, waiting while another holder has it. It returns the release.
// A lock that can't be taken for any reason but a holder (a platform without
// flock, a home directory that can't be resolved, a lock directory niwa
// won't use) lets the apply run with a warning: the trim's own try fails on
// the same cause and trims nothing. Only a wait that runs out, or a
// cancelled one, stops the apply.
func takeApplyLock(ctx context.Context, root string, errOut io.Writer) (func(), error) {
	noop := func() {}
	if ctx == nil {
		ctx = context.Background()
	}
	home := enginebase.HomeDir()
	if home == "" {
		fmt.Fprintln(errOut, "warning: the home directory can't be resolved, so the apply lock wasn't taken")
		return noop, nil
	}
	path := workspace.ApplyLockPath(home, root)
	holder := instancelock.Holder("apply")
	release, err := workspace.TryFileLock(path, holder)
	if err == nil {
		return release, nil
	}
	if errors.Is(err, workspace.ErrLockHeld) {
		fmt.Fprintf(errOut, "niwa: waiting for the workspace's apply lock (%v)\n", err)
		release, err = filelock.WaitFileLock(ctx, path, holder, applyLockWait)
		if err == nil {
			return release, nil
		}
		if errors.Is(err, workspace.ErrLockHeld) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("could not take the workspace's apply lock: %w", err)
		}
	}
	if !errors.Is(err, workspace.ErrLockUnsupported) {
		fmt.Fprintf(errOut, "warning: the apply lock wasn't taken: %v\n", err)
	}
	return noop, nil
}
