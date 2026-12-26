package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A branch whose commits only a merged pull request still shows, through every
// command by which a person removes an instance.

// mergedRoutes are lateRoutes' commands a person runs, and the destroy of the
// whole workspace.
func mergedRoutes(t *testing.T) map[string]func(t *testing.T) lateRoute {
	t.Helper()
	routes := map[string]func(t *testing.T) lateRoute{
		"destroy --workspace": func(t *testing.T) lateRoute {
			lateTestHome(t)
			lockTestHome(t)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			root, clone := destroyScanInstance(t, nil)
			return lateRoute{root: root, inst: filepath.Join(root, "alpha"), clone: clone, run: func(t *testing.T) (string, string, bool) {
				stderr := quietDestroyCmd()
				err := runDestroyWorkspace(destroyCmd, root, "testws")
				return handLateResult(stderr.String(), err)
			}}
		},
	}
	for _, r := range lateRoutes {
		switch r.name {
		case "cleanup", "destroy", "reset":
			routes[r.name] = r.make
		}
	}
	if len(routes) != 4 {
		t.Fatalf("found %d routes, want 4", len(routes))
	}
	return routes
}

// routePull is the pull request a route's clone started and somebody else
// finished: squash-merged, its branch deleted, and its lines rewritten on main.
type routePull struct {
	gh *fakeGitHub

	mu     sync.Mutex
	merged bool
	fail   bool
}

func (p *routePull) set(merged, fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.merged, p.fail = merged, fail
}

func startRoutePull(t *testing.T, clone string) *routePull {
	t.Helper()
	remote := strings.TrimSpace(passGitOut(t, clone, "config", "--get", "remote.origin.url"))
	commit := func(dir, content, msg string) {
		writeTestFile(t, filepath.Join(dir, "f.txt"), content)
		passGit(t, dir, "add", "f.txt")
		passGit(t, dir, "commit", "-q", "-m", msg)
	}
	passGit(t, clone, "checkout", "-q", "-b", "feat")
	commit(clone, "started\n", "start")
	tip := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD"))
	passGit(t, clone, "push", "-q", "-u", "origin", "feat")

	other := filepath.Join(canonicalTempDir(t), "other")
	passGit(t, filepath.Dir(other), "clone", "-q", remote, other)
	passGit(t, other, "checkout", "-q", "feat")
	commit(other, "finished\n", "finish")
	passGit(t, other, "push", "-q", "origin", "feat:refs/pull/7/head")
	passGit(t, other, "checkout", "-q", "main")
	passGit(t, other, "merge", "-q", "--squash", "feat")
	passGit(t, other, "commit", "-q", "-m", "squash feat")
	commit(other, "rewritten\n", "rewrite")
	passGit(t, other, "push", "-q", "origin", "main", ":feat")

	p := &routePull{merged: true}
	p.gh = newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if !p.merged || r.URL.Path != "/repos/acme/widget/commits/"+tip+"/pulls" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `[{"number": 7, "merged_at": "2026-01-02T03:04:05Z", "base": {"ref": "main", "repo": {"full_name": "acme/widget", "default_branch": "main"}}}]`)
	})

	// The scan reads the clone's origin as a github.com repository, while git
	// and the removal rule reach the local one.
	prev := removalpass.ExtraScanOptions
	t.Cleanup(func() { removalpass.ExtraScanOptions = prev })
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithNetworkTimeout(20 * time.Second),
		workspace.WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			if args[0] == "config" && args[len(args)-1] == "remote.origin.url" {
				return exec.CommandContext(ctx, "/bin/echo", "https://github.com/acme/widget.git"), nil
			}
			return plainScanGit(ctx, dir, env, args...)
		}),
		workspace.WithRemoteFetch(func(ctx context.Context, _, _ string, _ []string) (string, error) {
			store := filepath.Join(t.TempDir(), "store.git")
			if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--mirror", remote, store).CombinedOutput(); err != nil {
				return "", fmt.Errorf("git clone: %v: %s", err, out)
			}
			return filepath.Join(store, "objects"), nil
		}),
	}
	return p
}

func TestRemovalByHand_AMergedPullRequestsBranch(t *testing.T) {
	const line = "niwa: lets go branch feat in app: merged PR #7 of acme/widget holds its commits"
	for _, c := range []struct {
		name string
		// before runs before the command, and late between its judgment and
		// its last look.
		before, late func(t *testing.T, r lateRoute, p *routePull)
		says         []string
	}{
		{name: "goes, naming the pull request"},
		{name: "one more local commit keeps", before: func(t *testing.T, r lateRoute, _ *routePull) {
			passGit(t, r.clone, "commit", "-q", "--allow-empty", "-m", "only here")
		}, says: []string{"feat"}},
		{name: "no answer from GitHub keeps", before: func(_ *testing.T, _ lateRoute, p *routePull) { p.set(true, true) },
			says: []string{"asking GitHub whether a merged pull request holds these commits failed"}},
		{name: "no sign-in keeps", before: func(t *testing.T, _ lateRoute, _ *routePull) {
			t.Setenv("GITHUB_TOKEN", "")
			t.Setenv("GH_TOKEN", "")
		}, says: []string{"niwa has no GitHub sign-in"}},
		{name: "an answer that changes before the removal keeps", late: func(_ *testing.T, _ lateRoute, p *routePull) { p.set(false, false) },
			says: []string{"merged PR #7 held these commits when niwa first asked"}},
		{name: "GitHub failing before the removal keeps", late: func(_ *testing.T, _ lateRoute, p *routePull) { p.set(true, true) },
			says: []string{"merged PR #7 held these commits when niwa first asked", "status 502"}},
	} {
		for name, start := range mergedRoutes(t) {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				r := start(t)
				p := startRoutePull(t, r.clone)
				if c.before != nil {
					c.before(t, r, p)
				}
				ran := func() bool { return true }
				if c.late != nil {
					if name == "destroy --workspace" {
						did, prev := false, afterDestroyJudgment
						t.Cleanup(func() { afterDestroyJudgment = prev })
						afterDestroyJudgment = func(string) { did = true; c.late(t, r, p) }
						ran = func() bool { return did }
					} else {
						ran = atTheFlip(t, func() { c.late(t, r, p) })
					}
				}

				out, _, gone := r.run(t)
				if !ran() {
					t.Fatalf("the change was never made:\n%s", out)
				}
				if c.says == nil {
					if !gone || exists(r.inst) {
						t.Errorf("the instance was kept:\n%s", out)
					}
					if n := strings.Count(out, line); n != 1 {
						t.Errorf("the pull request is named %d times, want once:\n%s", n, out)
					}
					// Once by each judgment, of which reset makes two, and once
					// by the last look.
					want := 2
					if name == "reset" {
						want = 3
					}
					if n := len(p.gh.asked()); n != want {
						t.Errorf("GitHub was asked %d times, want %d: %q", n, want, p.gh.asked())
					}
					return
				}
				if gone || !exists(r.clone) {
					t.Fatalf("the instance went:\n%s", out)
				}
				for _, s := range c.says {
					if !strings.Contains(out, s) {
						t.Errorf("the refusal lacks %q:\n%s", s, out)
					}
				}
			})
		}
	}
}

// One verdict-only run asks about a commit once, however many instances have a
// branch at it.
func TestForgeLimit_OneRequestPerCommit(t *testing.T) {
	f := newForgeFixture(t)
	for _, n := range []string{"test-ws-a", "test-ws-b", "test-ws-c"} {
		f.addInstance(t, n, "widget", "feat-x")
	}
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/commits/"):
			_, _ = io.WriteString(w, `[]`)
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = io.WriteString(w, `[{"number": 9, "state": "closed", "merged_at": null, "head": {"ref": "feat-x"}}]`)
		default:
			_, _ = io.WriteString(w, `{"fork": false}`)
		}
	})
	f.judge(t)
	n := 0
	for _, r := range gh.asked() {
		if strings.Contains(r, "/commits/") {
			n++
		}
	}
	if n != 1 || len(gh.asked()) != 3 {
		t.Errorf("the commit was asked about %d times of %d requests, want 1 of 3: %q", n, len(gh.asked()), gh.asked())
	}
}
