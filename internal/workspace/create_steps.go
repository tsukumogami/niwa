package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The named points of a create where a test can stop it, to reproduce a kill
// there. Each is reached only after what its name says is on disk.
const (
	createStepMarker       = "marker"        // the provisioning marker is written
	createStepGitignore    = "gitignore"     // the instance .gitignore is written
	createStepClaimDropped = "claim-dropped" // the claim marker is removed
	createStepClone        = "clone"         // a repository's clone finished
	createStepBeforeReady  = "before-ready"  // everything is written but the ready marker
)

// createStepHook is called at each createStep point of a create. A test sets
// it to return errSimulatedKill at one point, which ends the create there with
// nothing cleaned up, as a kill would. Production leaves it as it is.
var createStepHook = func(step string) error { return nil }

// discardFailedCreate removes the directory a create that failed (without
// being killed) was building, so a failure leaves nothing behind. A simulated
// kill leaves it, as a real one does.
func discardFailedCreate(instanceRoot string, err error) {
	if errors.Is(err, errSimulatedKill) {
		return
	}
	_ = os.RemoveAll(instanceRoot)
}

// removeFailedCreate is what CreateOptions.RemoveOnFailure adds once a create
// has failed with err. delivered says that the instance was finished and only
// a delivery outside it failed: then the Claude Code trust it was given is
// withdrawn with it. The caller still holds the instance's lock. The returned
// error is err, or err with the directory niwa couldn't remove.
func (a *Applier) removeFailedCreate(workspaceRoot, instanceRoot string, delivered bool, err error) error {
	if errors.Is(err, errSimulatedKill) {
		return err
	}
	var removeErr error
	if delivered {
		removeErr = DestroyInstance(workspaceRoot, instanceRoot, WithDestroyReporter(a.Reporter))
	} else {
		removeErr = os.RemoveAll(instanceRoot)
	}
	if removeErr != nil {
		return fmt.Errorf("%w; niwa couldn't remove the folder %s it had made: %w", err, instanceRoot, removeErr)
	}
	if linkErr := removeHookNiwa(workspaceRoot, filepath.Base(instanceRoot)); linkErr != nil {
		return fmt.Errorf("%w; niwa couldn't remove the link it had made for the instance: %w", err, linkErr)
	}
	return err
}
