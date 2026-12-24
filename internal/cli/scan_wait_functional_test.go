//go:build niwa_functional

package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// Run with go test -tags niwa_functional -run TestFunctional ./internal/cli/.

// TestFunctional_TheRuleWaitsForTheScanWhenAPlantIsSetAtTheRule checks the
// verdict pass calls the test build's wait: with a command planted at the
// rule's status, the scan's own status, held here for a second, is over when
// the rule starts.
func TestFunctional_TheRuleWaitsForTheScanWhenAPlantIsSetAtTheRule(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_AT", testhook.StageRule)
	t.Setenv("NIWA_TEST_REMOVAL_PLANT_CMD", "true")
	over := filepath.Join(canonicalTempDir(t), "over")
	aroundScanCall(t, "status --porcelain=v1", "sleep 1", ": > '"+over+"'")
	started, waited := false, false
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
		_, err := os.Stat(over)
		started, waited = true, err == nil
		return removal.Verdict{Kind: removal.Reap}
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })

	runVerdictPass(t, f, "")

	if !started || !waited {
		t.Errorf("rule started %t, after the scan's status %t; want both", started, waited)
	}
}
