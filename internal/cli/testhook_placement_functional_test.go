//go:build niwa_functional

package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
)

// hasTerminal is dispatch's own check of its caller, before TestMain stands
// another in for it.
var hasTerminal = callerHasTerminal

// The test build gives a dispatch's caller a terminal when the variable says
// so, and leaves the terminal every other command reads as it is.
func TestFunctional_ACallerIsGivenATerminal(t *testing.T) {
	real := callerplace.Terminal()
	for value, want := range map[string]bool{"": real, "0": real, "1": true} {
		t.Setenv("NIWA_TEST_CALLER_TERMINAL", value)
		if got := hasTerminal(); got != want {
			t.Errorf("with the variable %q, the caller has a terminal is %t, want %t", value, got, want)
		}
		if got := callerplace.Terminal(); got != real {
			t.Errorf("with the variable %q, the process has a terminal is %t, want %t", value, got, real)
		}
	}
}
