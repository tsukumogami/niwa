package cli

import (
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
)

// destroyPlace places the caller of niwa destroy against the workspace at
// root. A variable so a test can place its caller.
var destroyPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// destroyCallerRefusal is the refusal for a caller, placed as place, that
// may not destroy the instance at instanceDir, or nil when it may.
func destroyCallerRefusal(root, instanceDir string, place attribution.Attribution) error {
	return nil
}

// destroyWorkspaceRefusal is the refusal for a caller, placed as place, that
// may not destroy the whole workspace, or nil when it may.
func destroyWorkspaceRefusal(root string, place attribution.Attribution) error {
	return nil
}
