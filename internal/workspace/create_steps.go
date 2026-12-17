package workspace

import (
	"errors"
	"os"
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
