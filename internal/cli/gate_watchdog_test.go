package cli

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// productionGateWatchdog is the watchdog the binary runs with, read as the
// package's variables are set up and so before any test replaces it.
var productionGateWatchdog = gateWatchdog

// Both tests here run the hook on synctest's clock, which moves only while
// everything in the bubble waits. A busy machine adds nothing to it, so the
// times they check are exact.

// TestGateVerdictOutlastsProductionWatchdog pins that a verdict test, which
// is any test in gateTestEnv, gets the gate's answer from a call that takes
// longer than the production watchdog allows (#1659).
func TestGateVerdictOutlastsProductionWatchdog(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	read := removalpass.AuthorityReadSessionMapping
	t.Cleanup(func() { removalpass.AuthorityReadSessionMapping = read })
	synctest.Test(t, func(t *testing.T) {
		work := trackWatchdogWork(t)
		defer work.wait()
		removalpass.AuthorityReadSessionMapping = func(root, session string) (workspace.SessionMapping, error) {
			time.Sleep(2 * productionGateWatchdog)
			return read(root, session)
		}
		start := time.Now()
		doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
		if took := time.Since(start); doc.Failure == gate.FailureTimeout {
			t.Fatalf("a slow call hit the gate's %d ms watchdog after %v, want its verdict: %+v", gateWatchdog.Milliseconds(), took, doc)
		} else if took < 2*productionGateWatchdog {
			t.Fatalf("the call took %v, so its read wasn't slowed", took)
		}
		wantVerdict(t, "slow merge", doc, gate.VerdictNone)
	})
}

// TestGateHookProductionWatchdog pins the production watchdog: 1500 ms, and
// a hook whose read stalls refuses at exactly that time.
func TestGateHookProductionWatchdog(t *testing.T) {
	const want = 1500 * time.Millisecond
	if productionGateWatchdog != want {
		t.Errorf("the production watchdog is %v, want %v", productionGateWatchdog, want)
	}
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	prev, read := gateWatchdog, removalpass.AuthorityReadSessionMapping
	t.Cleanup(func() { gateWatchdog, removalpass.AuthorityReadSessionMapping = prev, read })
	gateWatchdog = productionGateWatchdog
	synctest.Test(t, func(t *testing.T) {
		work := trackWatchdogWork(t)
		defer work.wait()
		// The read comes back long after the watchdog, so a hook without one
		// fails here with a verdict rather than hanging.
		removalpass.AuthorityReadSessionMapping = func(string, string) (workspace.SessionMapping, error) {
			time.Sleep(time.Hour)
			return workspace.SessionMapping{}, errors.New("stalled")
		}
		start := time.Now()
		doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
		if took := time.Since(start); took != want {
			t.Errorf("the hook answered a stalled read after %v, want %v", took, want)
		}
		if doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailureTimeout || !strings.Contains(doc.Cause, "the watchdog allows 1500 ms") {
			t.Errorf("doc = %+v, want deny with failure timeout naming 1500 ms", doc)
		}
	})
}
