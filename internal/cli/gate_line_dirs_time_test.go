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

// TestGateLineDirNoTimeLeft pins that a line with a write only the second
// reading judges is refused for time once none is left for it, that any other
// is routed as it is without that reading, and that the watchdog running out is
// still a refusal.
func TestGateLineDirNoTimeLeft(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	writeFileForCLITest(t, filepath.Join(inst, ".claude/settings.json"), "{}")
	const missed, refused = `f() { rm -f .claude/set*; }; f`, `rm -f .claude/set*; f() { rm -f .claude/set*; }; f`
	watchdog := gateWatchdog
	gateWatchdog = time.Hour
	t.Cleanup(func() { gateWatchdog = watchdog })
	// writes counts the gate-writes a line is routed with after spent: all, the
	// second reading's, and those for want of time.
	writes := func(cmd string, spent time.Duration) (all, second, timed int) {
		g := newGateContext(inst, showSessionA)
		g.started = time.Now().Add(-spent)
		for _, op := range g.route("Bash", map[string]any{"command": cmd}, inst).in.Operations {
			if op.Kind == "gate-write" {
				all++
				switch op.Reason {
				case gate.ReasonLineDir:
					second++
				case gate.ReasonLineTime:
					timed++
				}
			}
		}
		return all, second, timed
	}
	if _, second, timed := writes(missed, 0); second == 0 || timed != 0 {
		t.Errorf("%s: %d writes found, %d for time, with time to spare; want some, none for time", missed, second, timed)
	}
	if _, second, timed := writes(missed, 2*time.Hour); second != 0 || timed != 1 {
		t.Errorf("%s: %d writes found, %d for time, with no time left; want none, 1 for time", missed, second, timed)
	}
	// The line names a protected folder; one that doesn't isn't refused.
	const reads, elsewhere = `make test && cat .niwa/a`, `make test && cat out/a`
	for _, spent := range []time.Duration{0, 2 * time.Hour} {
		want := 0
		if spent > 0 {
			want = 1
		}
		if all, _, _ := writes(reads, spent); all != want {
			t.Errorf("%s: %d writes after %v, want %d", reads, all, spent, want)
		}
		if all, _, _ := writes(elsewhere, spent); all != 0 {
			t.Errorf("%s: %d writes after %v, want none", elsewhere, all, spent)
		}
	}
	if all, second, timed := writes(refused, 2*time.Hour); all-timed == 0 || second != 0 {
		t.Errorf("%s: %d writes, %d from the second reading, %d for time, with no time left; want the first answer's", refused, all, second, timed)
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
