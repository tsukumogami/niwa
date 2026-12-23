package cli

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// scanWaitsForTheRule makes every git call of a unit's scan wait until the
// removal rule has started on a unit, or the unit's time ends. It stands for
// an instance whose scan and rule each take most of the unit's time, which
// only fit in it side by side.
func scanWaitsForTheRule(t *testing.T) {
	t.Helper()
	started := make(chan struct{})
	var once sync.Once
	prevEval, prevScan := evaluateFunc, extraScanOptions
	evaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		once.Do(func() { close(started) })
		return prevEval(ctx, u, p)
	}
	extraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			select {
			case <-started:
			case <-ctx.Done():
			}
			return plainScanGit(ctx, dir, env, args...)
		}),
		workspace.WithRemoteFetch(plainScanFetch(t)),
	}
	t.Cleanup(func() { evaluateFunc, extraScanOptions = prevEval, prevScan })
}

// A verdict-only pass reads a unit's repositories for the scan while the rule
// reads them for its own checks, so a large instance on a busy host gets its
// verdict in the time the longer of the two takes, not in their sum
// (tsukumogami/niwa#1638).
func TestVerdictPassScansBesideTheRule(t *testing.T) {
	f := newPassFixture(t)
	scanWaitsForTheRule(t)
	prev := verdictUnitDeadline
	verdictUnitDeadline = 20 * time.Second
	t.Cleanup(func() { verdictUnitDeadline = prev })

	// No shared deadline, as niwa reap --verdict-only runs it.
	res, err := runPass(context.Background(), f.root, passVerdictOnly,
		passScope{JobsDir: f.jobsDir, Now: time.Now(), NoPassDeadline: true})
	if err != nil {
		t.Fatal(err)
	}
	u := verdictByName(t, res.Verdicts, "test-ws-pass")
	if !u.Reached {
		var out bytes.Buffer
		printVerdictsText(&out, []unitVerdict{u})
		t.Fatalf("got no verdict: %s", out.String())
	}
	if u.Verdict.Kind != removal.Reap {
		t.Errorf("an instance holding nothing was kept: %s", describeItems(u.Verdict.Checks))
	}
}
