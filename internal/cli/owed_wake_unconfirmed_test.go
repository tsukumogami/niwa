package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
)

// unconfirmedText is what every command says of a stop nothing confirmed. It
// doesn't claim that niwa stopped the session.
const unconfirmedText = "niwa tried to stop it in the middle of its work, and whether the stop took effect can't be told"

// failStop makes session sid of the instance at dir one whose stop command
// failed, with no pass that saw it stopped since.
func failStop(t *testing.T, dir, sid string) {
	t.Helper()
	stopped := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	writeStopped(t, dir, sid, stopped, observe.UnstickState{DroppedWake: &observe.DroppedWake{
		StoppedAt: stopped, TurnID: "call-1", DroppedAt: stopped, Why: observe.DropTurnUnproven, UnconfirmedStop: true}})
}

// Every command keeps the instance of a session whose stop nothing confirmed.
func TestOwedWake_AnUnconfirmedStopKeepsTheInstance(t *testing.T) {
	const way = "niwa destroy --force held"
	for name, run := range map[string]func(t *testing.T, root string) (error, string){
		"destroy": func(t *testing.T, _ string) (error, string) { return destroyHeld(t, false) },
		"destroy --workspace": func(t *testing.T, root string) (error, string) {
			t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
			setDestroyFlags(t, false, true, "testws")
			stderr := quietDestroyCmd()
			err := runDestroy(destroyCmd, nil)
			return err, stderr.String()
		},
		"reset": func(t *testing.T, _ string) (error, string) { return runResetCheckNamed(t, "held") },
		"reset --force": func(t *testing.T, _ string) (error, string) {
			resetForce = true
			return runResetCheckNamed(t, "held")
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			failStop(t, held, ownerSID)
			err, stderr := run(t, root)
			assertOwedRefusal(t, root, err, stderr, unconfirmedText, ownerSID, way)
		})
	}
	t.Run("cleanup", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		failStop(t, f.inst, tgtAlpha.sessionID)
		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
		if !strings.Contains(doc.Detail, unconfirmedText) {
			t.Errorf("the refusal doesn't say %q: %s", unconfirmedText, doc.Detail)
		}
		assertCleanupKeptAll(t, f, tgtAlpha)
	})
	t.Run("retire", func(t *testing.T) {
		f := newRetireFixture(t, true)
		failStop(t, f.inst, passSessionID)
		out, _, err := f.run(t, "test-ws-pass")
		if err != nil {
			t.Fatalf("retire: %v", err)
		}
		if !strings.Contains(out, unconfirmedText) || !strings.Contains(out, "niwa destroy --force test-ws-pass") {
			t.Errorf("output %q; want %q and the way past it", out, unconfirmedText)
		}
		if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
			t.Errorf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
		}
	})
}

func TestDestroy_ForceGoesPastAnUnconfirmedStop(t *testing.T) {
	_, held := owedPair(t)
	failStop(t, held, ownerSID)
	err, stderr := destroyHeld(t, true)
	if err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr)
	}
	if n := strings.Count(stderr, unconfirmedText); n != 1 {
		t.Errorf("destroy --force named the stop %d times, want once:\n%s", n, stderr)
	}
	assertDirGone(t, held)
}
