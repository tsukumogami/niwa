//go:build niwa_functional

package cli

import (
	"fmt"
	"os"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// The functional suite's binary answers the test hooks. A program that uses
// niwa as a library never imports this package, so nothing turns them on there.
func init() {
	testhook.Enable()
	callerplace.StopAncestryAt(testhook.AncestryStopPID())
	// A home the scenario got wrong ends the command here: going on would read
	// the real session records.
	home, set, err := testhook.CallerRecordsHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, "niwa: error:", err)
		os.Exit(1)
	}
	if set {
		removalpass.CallerRecordsHome = func() string { return home }
	}
}
