package cli

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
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
	prevEval, prevScan := removalpass.EvaluateFunc, removalpass.ExtraScanOptions
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		once.Do(func() { close(started) })
		return prevEval(ctx, u, p)
	}
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			select {
			case <-started:
			case <-ctx.Done():
			}
			return plainScanGit(ctx, dir, env, args...)
		}),
		workspace.WithRemoteFetch(plainScanFetch(t)),
	}
	t.Cleanup(func() { removalpass.EvaluateFunc, removalpass.ExtraScanOptions = prevEval, prevScan })
}

// A verdict-only pass reads a unit's repositories for the scan while the rule
// reads them for its own checks, so a large instance on a busy host gets its
// verdict in the time the longer of the two takes, not in their sum
// (tsukumogami/niwa#1638).
func TestVerdictPassScansBesideTheRule(t *testing.T) {
	f := newPassFixture(t)
	scanWaitsForTheRule(t)
	prev := removalpass.VerdictUnitDeadline
	removalpass.VerdictUnitDeadline = 20 * time.Second
	t.Cleanup(func() { removalpass.VerdictUnitDeadline = prev })

	// No shared deadline, as niwa reap --verdict-only runs it.
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly,
		removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), NoPassDeadline: true})
	if err != nil {
		t.Fatal(err)
	}
	u := verdictByName(t, res.Verdicts, "test-ws-pass")
	if !u.Reached {
		var out bytes.Buffer
		printVerdictsText(&out, []removalpass.UnitVerdict{u})
		t.Fatalf("got no verdict: %s", out.String())
	}
	if u.Verdict.Kind != removal.Reap {
		t.Errorf("an instance holding nothing was kept: %s", describeItems(u.Verdict.Checks))
	}
}

// The scan and the rule share the pass's one removal environment. Here both
// go through it for real, the scan's git calls and its fetch included, with
// the rule held until the scan's first call, so the race detector sees them
// use its caches at once.
func TestVerdictPassSharesOneEnvBesideTheRule(t *testing.T) {
	f := newPassFixture(t)
	f.commitUnpushed(t, "work")
	// The remote moves on, so the scan has a commit to fetch.
	base := filepath.Dir(f.root)
	remote := filepath.Join(base, "remote", "app.git")
	passGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	passGit(t, filepath.Join(base, "seed"), "commit", "-q", "--allow-empty", "-m", "later")
	passGit(t, filepath.Join(base, "seed"), "push", "-q", remote, "main")

	var env *removal.Env
	prevEnv, prevEval, prevScan := removalpass.NewRemovalEnv, removalpass.EvaluateFunc, removalpass.ExtraScanOptions
	t.Cleanup(func() {
		removalpass.NewRemovalEnv, removalpass.EvaluateFunc, removalpass.ExtraScanOptions = prevEnv, prevEval, prevScan
	})
	removalpass.NewRemovalEnv = func(root, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
		env = prevEnv(root, home, pathEnv, opts...)
		return env
	}
	scanning := make(chan struct{})
	var once sync.Once
	var fetches atomic.Int32
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(func(ctx context.Context, dir string, e []string, args ...string) (*exec.Cmd, error) {
			once.Do(func() { close(scanning) })
			return env.ScanCommand(ctx, dir, e, args...)
		}),
		workspace.WithRemoteFetch(func(ctx context.Context, dir, remote string, ids []string) (string, error) {
			fetches.Add(1)
			return env.ScanFetch(ctx, dir, remote, ids)
		}),
	}
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		select {
		case <-scanning:
		case <-ctx.Done():
		}
		return prevEval(ctx, u, p)
	}

	u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if fetches.Load() == 0 {
		t.Error("the scan fetched nothing; the test needs it to use the shared environment's fetch")
	}
	if !u.Reached || u.Verdict.Kind != removal.Keep {
		t.Fatalf("an instance with an unpushed commit: reached %t, %v (%s); want a keep", u.Reached, u.Verdict.Kind, describeItems(u.Verdict.Checks))
	}
	for _, name := range []removal.CheckName{removal.CheckScan, removal.CheckRepository} {
		if items := checksNamed(u.Verdict, name); len(items) == 0 || !items[0].Held() {
			t.Errorf("no held %s item in %s", name, describeItems(u.Verdict.Checks))
		}
	}
}
