//go:build niwa_functional

package cli

import (
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// The functional suite's binary answers the test hooks. A program that uses
// niwa as a library never imports this package, so nothing turns them on there.
func init() {
	testhook.Enable()
	callerplace.StopAncestryAt(testhook.AncestryStopPID())
}
