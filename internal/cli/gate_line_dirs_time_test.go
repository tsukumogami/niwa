package cli

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestGateLineDirLimit pins the time the second reading of a line's relative
// writes gets: at most half of what the watchdog has left, and none once
// nothing is left.
func TestGateLineDirLimit(t *testing.T) {
	watchdog := gateWatchdog
	gateWatchdog = 10 * time.Minute
	t.Cleanup(func() { gateWatchdog = watchdog })
	for _, tc := range []struct{ spent, most, least time.Duration }{
		{0, 2 * time.Minute, 2 * time.Minute},
		{5 * time.Minute, 2 * time.Minute, 2 * time.Minute},
		{8 * time.Minute, time.Minute, 30 * time.Second},
		{9 * time.Minute, 30 * time.Second, time.Second},
		{10 * time.Minute, 0, -time.Minute},
		{20 * time.Minute, 0, -10 * time.Minute},
	} {
		g := &gateContext{started: time.Now().Add(-tc.spent)}
		if got := g.lineDirLimit(); got > tc.most || got < tc.least {
			t.Errorf("%v spent of %v: limit %v, want %v to %v", tc.spent, gateWatchdog, got, tc.least, tc.most)
		}
	}
}

// TestGateLineDirNoTimeLeft pins that a line is routed as it is without the
// second reading once no time is left for it, and that the watchdog running
// out is still a refusal.
func TestGateLineDirNoTimeLeft(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	writeFileForCLITest(t, filepath.Join(inst, ".claude/settings.json"), "{}")
	const missed, refused = `f() { rm -f .claude/set*; }; f`, `rm -f .claude/set*; f() { rm -f .claude/set*; }; f`
	watchdog := gateWatchdog
	gateWatchdog = time.Hour
	t.Cleanup(func() { gateWatchdog = watchdog })
	// writes counts the gate-writes a line is routed with after spent.
	writes := func(cmd string, spent time.Duration) (all, second int) {
		g := newGateContext(inst, showSessionA)
		g.started = time.Now().Add(-spent)
		for _, op := range g.route("Bash", map[string]any{"command": cmd}, inst).in.Operations {
			if op.Kind == "gate-write" {
				all++
				if op.Reason == gate.ReasonLineDir {
					second++
				}
			}
		}
		return all, second
	}
	if _, second := writes(missed, 0); second == 0 {
		t.Errorf("%s: no write found with time to spare", missed)
	}
	if _, second := writes(missed, 2*time.Hour); second != 0 {
		t.Errorf("%s: %d writes found with no time left", missed, second)
	}
	// The line names a protected folder; one that doesn't isn't refused.
	const reads, elsewhere = `make test && cat .niwa/a`, `make test && cat out/a`
	for _, spent := range []time.Duration{0, 2 * time.Hour} {
		want := 0
		if spent > 0 {
			want = 1
		}
		if all, _ := writes(reads, spent); all != want {
			t.Errorf("%s: %d writes after %v, want %d", reads, all, spent, want)
		}
		if all, _ := writes(elsewhere, spent); all != 0 {
			t.Errorf("%s: %d writes after %v, want none", elsewhere, all, spent)
		}
	}
	if all, second := writes(refused, 2*time.Hour); all == 0 || second != 0 {
		t.Errorf("%s: %d writes, %d from the second reading, with no time left; want the first answer's alone", refused, all, second)
	}

	gateWatchdog = 100 * time.Millisecond
	// A merge needs the session, whose read stalls here.
	const stalled = `f() { rm -f *.o; }; f; gh pr merge 12`
	work := trackWatchdogWork(t)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	prev := removalpass.AuthorityReadSessionMapping
	removalpass.AuthorityReadSessionMapping = func(string, string) (workspace.SessionMapping, error) {
		signalEntered(entered)
		<-release
		return workspace.SessionMapping{}, errors.New("released")
	}
	t.Cleanup(func() {
		<-entered
		close(release)
		work.wait()
		removalpass.AuthorityReadSessionMapping = prev
	})
	if doc := bash(t, inst, showSessionA, stalled, "default"); doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailureTimeout {
		t.Errorf("%s: %+v past the watchdog, want deny with failure timeout", stalled, doc)
	}
}
