package removal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// The key is the exact URL the scan's ls-remote contacts, the one in the
// repository's own remote.<name>.url, and the arguments it passes: two
// clones of one URL share it, a clone of another URL doesn't, an insteadOf
// that would point the URL elsewhere changes nothing (the call never applies
// it), and a call ScanCommand would refuse gets none.
func TestScanRemoteKeyIsTheExactURL(t *testing.T) {
	f := newFixture(t)
	e := f.policy(t).Env
	ctx := context.Background()
	args := []string{"ls-remote", "--symref", "origin", "HEAD", "refs/heads/*"}

	second := filepath.Join(f.instance, "tools", "app-2")
	gitRun(t, f.instance, "clone", "-q", f.remoteURL, second)
	gitRun(t, second, "config", "url.file:///elsewhere/.insteadOf", f.remoteURL)
	other := filepath.Join(f.instance, "tools", "other")
	gitRun(t, f.instance, "clone", "-q", f.remoteURL, other)
	gitRun(t, other, "remote", "set-url", "origin", f.remoteURL+"/")

	k1, ok1 := e.ScanRemoteKey(ctx, f.clone, args)
	k2, ok2 := e.ScanRemoteKey(ctx, second, args)
	k3, ok3 := e.ScanRemoteKey(ctx, other, args)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("keys not named: %v %v %v", ok1, ok2, ok3)
	}
	if k1 != k2 {
		t.Errorf("two clones of one URL got different keys: %q, %q", k1, k2)
	}
	if k1 == k3 {
		t.Errorf("clones of two different URLs share the key %q", k1)
	}
	if k, _ := e.ScanRemoteKey(ctx, f.clone, []string{"ls-remote", "origin", "refs/heads/main"}); k == k1 {
		t.Errorf("two different questions to one URL share the key %q", k)
	}
	for _, bad := range [][]string{
		{"ls-remote", "--upload-pack=x", "origin"},
		{"ls-remote", "no-such-remote"},
		{"ls-remote"},
		{"rev-parse", "HEAD"},
	} {
		if k, ok := e.ScanRemoteKey(ctx, f.clone, bad); ok {
			t.Errorf("ScanRemoteKey(%q) = %q; want no key", bad, k)
		}
	}
}

// lsRemoteCounter builds the scan's calls through the Env, as a pass does,
// and counts the ls-remote calls it starts.
type lsRemoteCounter struct {
	mu    sync.Mutex
	calls int
}

func (c *lsRemoteCounter) git(e *Env) workspace.GitCommandFunc {
	return func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
		if len(args) > 0 && args[0] == "ls-remote" {
			c.mu.Lock()
			c.calls++
			c.mu.Unlock()
		}
		return e.ScanCommand(ctx, dir, env, args...)
	}
}

func (c *lsRemoteCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func scanWithCache(t *testing.T, e *Env, c *lsRemoteCounter, instance string) workspace.InstanceScan {
	t.Helper()
	s, err := workspace.ScanInstance(instance,
		workspace.WithGitCommand(c.git(e)),
		workspace.WithNetworkTimeout(10*time.Second),
		workspace.WithRemoteReadCache(e.ScanRemoteReads(), func(ctx context.Context, dir string, args []string) (string, bool) {
			return e.ScanRemoteKey(ctx, dir, args)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func losses(s workspace.InstanceScan) []workspace.Loss {
	var out []workspace.Loss
	for _, r := range s.Repos {
		out = append(out, r.Losses...)
	}
	return out
}

// Two instances of one pass whose clones name the same remote ask it once,
// and the second scan's answer is the one it got asking for itself. A new
// pass makes a new Env and asks again. A call that fails isn't kept: the
// next scan asks again.
func TestScanRemoteReadsAskARemoteOncePerPass(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "checkout", "-q", "-b", "local-only")
	gitRun(t, f.clone, "commit", "-q", "--allow-empty", "-m", "local")
	second := filepath.Join(f.root, "ws-2")
	if err := os.MkdirAll(filepath.Join(second, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, f.root, "clone", "-q", f.clone, filepath.Join(second, "tools", "app"))
	gitRun(t, filepath.Join(second, "tools", "app"), "remote", "set-url", "origin", f.remoteURL)
	gitRun(t, filepath.Join(second, "tools", "app"), "fetch", "-q", "origin")
	for i, dir := range []string{f.instance, second} {
		st := &workspace.InstanceState{
			SchemaVersion:  workspace.SchemaVersion,
			InstanceName:   filepath.Base(dir),
			InstanceNumber: i + 1,
			Root:           dir,
			Created:        time.Now(),
			LastApplied:    time.Now(),
			Repos:          map[string]workspace.RepoState{},
		}
		if err := workspace.SaveState(dir, st); err != nil {
			t.Fatal(err)
		}
	}

	uncached := func(instance string) []workspace.Loss {
		e := f.policy(t).Env
		s, err := workspace.ScanInstance(instance,
			workspace.WithGitCommand(e.ScanCommand),
			workspace.WithNetworkTimeout(10*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		return losses(s)
	}

	pass := f.policy(t).Env
	var c lsRemoteCounter
	first := losses(scanWithCache(t, pass, &c, f.instance))
	asked := c.count()
	if asked == 0 {
		t.Fatal("the first scan asked the remote nothing; the test doesn't exercise the cache")
	}
	again := losses(scanWithCache(t, pass, &c, second))
	if c.count() != asked {
		t.Errorf("the second instance's scan asked the remote %d more times; want 0", c.count()-asked)
	}
	if !reflect.DeepEqual(first, uncached(f.instance)) || !reflect.DeepEqual(again, uncached(second)) {
		t.Errorf("a cached answer changed a scan's findings:\nfirst: %+v\nagain: %+v", first, again)
	}

	var next lsRemoteCounter
	scanWithCache(t, f.policy(t).Env, &next, second)
	if next.count() == 0 {
		t.Error("a new pass read the last pass's answers")
	}

	failing := f.policy(t).Env
	gitRun(t, filepath.Join(second, "tools", "app"), "remote", "set-url", "origin", "file:///no/such/remote.git")
	var fc lsRemoteCounter
	scanWithCache(t, failing, &fc, second)
	firstFail := fc.count()
	scanWithCache(t, failing, &fc, second)
	if fc.count() != 2*firstFail || firstFail == 0 {
		t.Errorf("a failed ls-remote was kept: %d calls, then %d", firstFail, fc.count()-firstFail)
	}
}
