package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// productionGateWatchdog is the watchdog the binary runs with, read as the
// package's variables are set up and so before any test replaces it.
var productionGateWatchdog = gateWatchdog

// productionGateDeepLimit is what a look through a folder may stretch it to.
var productionGateDeepLimit = gateDeepLimit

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

// TestGateHookDeepLookLimit pins what a look through a folder adds to the
// watchdog: its own time, up to 2.7 s in all, which stays under the 3 s a hook
// script gives niwa, so the refusal at the end of it is niwa's own.
func TestGateHookDeepLookLimit(t *testing.T) {
	const most = 2700 * time.Millisecond
	if productionGateDeepLimit != most {
		t.Errorf("the longest wait is %v, want %v", productionGateDeepLimit, most)
	}
	prev := gateWatchdog
	t.Cleanup(func() { gateWatchdog = prev })
	gateWatchdog = productionGateWatchdog
	for _, tc := range []struct {
		name                string
		before, look, after time.Duration
		took                time.Duration
		refused             bool
	}{
		{"no look", 1400 * time.Millisecond, 0, 0, 1400 * time.Millisecond, false},
		{"no look, too slow", time.Hour, 0, 0, 1500 * time.Millisecond, true},
		{"a long look", 300 * time.Millisecond, 2 * time.Second, 100 * time.Millisecond, 2400 * time.Millisecond, false},
		{"a look without end", 300 * time.Millisecond, time.Hour, 0, most, true},
		{"slow after a look", 0, time.Second, time.Hour, 2500 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				work := trackWatchdogWork(t)
				defer work.wait()
				var out bytes.Buffer
				cmd := &cobra.Command{}
				cmd.SetOut(&out)
				start := time.Now()
				_, err := runGateUnderWatchdog(cmd, "", func(deep *deepLook) ([]byte, gate.LogEntry, *gaterecord.Entry, error) {
					time.Sleep(tc.before)
					if tc.look > 0 {
						end := deep.begin()
						time.Sleep(tc.look)
						end()
					}
					time.Sleep(tc.after)
					return []byte("done"), gate.LogEntry{}, nil, nil
				})
				if took := time.Since(start); err != nil || took != tc.took {
					t.Errorf("answered after %v (%v), want %v", took, err, tc.took)
				}
				if refused := strings.Contains(out.String(), gate.FailureTimeout); refused != tc.refused {
					t.Errorf("refused %v, want %v: %s", refused, tc.refused, out.String())
				}
			})
		})
	}
	g := &gateContext{started: time.Now()}
	if got := g.takeLimit(); got > gate.TreeLimit || got < gate.TreeLimit-time.Second {
		t.Errorf("a look gets %v, want %v", got, gate.TreeLimit)
	}
	g.started = time.Now().Add(-time.Second)
	if got, want := g.takeLimit(), most-1100*time.Millisecond; got > want || got < want-time.Second {
		t.Errorf("a look after a second gets %v, want %v", got, want)
	}
}

// TestGateHookLooksIntoFolders runs the look through the hook: what a removed
// folder holds decides, and the look has time of its own beside the watchdog.
func TestGateHookLooksIntoFolders(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, f := range []string{"work/clones/far/one/.git/HEAD", "work/plain/far/deep/x"} {
		p := filepath.Join(inst, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wantVerdict(t, "a repository in it", bash(t, inst, showSessionA, "rm -rf work/clones", "default"), gate.VerdictDeny, "work/clones/far/one", "is a repository in a folder")
	if es := recordOf(t, home, showSessionA).Entries; len(es) != 1 || len(es[0].Steps) != 1 || !strings.Contains(es[0].Steps[0].Reason, "this path is a repository in a folder") {
		t.Errorf("the record holds %+v, want the refused folder", es)
	}
	wantVerdict(t, "nothing in it", bash(t, inst, showSessionA, "rm -rf work/plain", "default"), gate.VerdictNone)
	// Refused already, it keeps the reason it has.
	wantVerdict(t, "refused already", bash(t, inst, showSessionA, "rm -rf work/clones .claude", "default"), gate.VerdictDeny, ".claude")

	prev := gateWatchdog
	t.Cleanup(func() { gateWatchdog = prev })
	gateWatchdog = productionGateWatchdog
	const slow = 1800 * time.Millisecond
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) {
		time.Sleep(slow)
		return []string{"/"}, nil
	}))
	synctest.Test(t, func(t *testing.T) {
		work := trackWatchdogWork(t)
		defer work.wait()
		before := len(recordOf(t, home, showSessionA).Entries)
		start := time.Now()
		doc := bash(t, inst, showSessionA, "rm -rf work/plain; gh pr merge 12", "default")
		if took := time.Since(start); doc.Verdict != gate.VerdictNone || doc.Failure != "" || took != slow {
			t.Errorf("a look of %v: %+v after %v, want no refusal", slow, doc, took)
		}
		// A verdict given after the watchdog's own time is recorded too.
		if es := recordOf(t, home, showSessionA).Entries; len(es) != before+1 {
			t.Errorf("the record holds %d entries after the long look, want %d", len(es), before+1)
		}
	})
}
