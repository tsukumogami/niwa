package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A branch whose commits only a merged pull request still shows, through every
// command by which a person removes an instance.

// mergedRoutes are lateRoutes' commands a person runs, and the destroy of the
// whole workspace: with the branch in a listed instance, in a directory niwa
// doesn't list, and in such a directory of a workspace with no instance.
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
		"destroy --workspace, unlisted": func(t *testing.T) lateRoute {
			lateTestHome(t)
			lockTestHome(t)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			root := destroyTestSetup(t, []string{"alpha"})
			clone := unlistedClone(t, root, "loose")
			setDestroyFlags(t, false, false, "")
			chdirTo(t, root)
			t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
			return lateRoute{root: root, inst: filepath.Join(root, "loose"), clone: clone, run: func(t *testing.T) (string, string, bool) {
				stderr := quietDestroyCmd()
				err := runDestroyWorkspace(destroyCmd, root, "testws")
				return handLateResult(stderr.String(), err)
			}}
		},
		"destroy, no instance": func(t *testing.T) lateRoute {
			lateTestHome(t)
			lockTestHome(t)
			installFakeClaudeSessions(t, &fakeClaudeSessions{})
			root := destroyTestSetup(t, nil)
			clone := unlistedClone(t, root, "loose")
			setDestroyFlags(t, false, false, "")
			chdirTo(t, root)
			t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
			return lateRoute{root: root, inst: filepath.Join(root, "loose"), clone: clone, run: func(t *testing.T) (string, string, bool) {
				stderr := quietDestroyCmd()
				err := runDestroy(destroyCmd, nil)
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
	if len(routes) != 6 {
		t.Fatalf("found %d routes, want 6", len(routes))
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
	// hang, when set, keeps a question waiting until it is closed, and
	// onHang runs when one starts to wait.
	hang   chan struct{}
	onHang func()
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
		hang, onHang := p.hang, p.onHang
		p.mu.Unlock()
		if hang != nil {
			onHang()
			select {
			case <-hang:
			case <-r.Context().Done():
			}
			return
		}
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
		{name: "a refused login keeps", before: func(t *testing.T, _ lateRoute, _ *routePull) { newFakeGitHub(t, refusing(401, "Bad credentials")) },
			says: []string{"wasn't checked on GitHub: GitHub refused the login"}},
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
					if name == "destroy, no instance" || strings.HasPrefix(name, "destroy --workspace") {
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

// forcedDestroy is mergedRoutes' destroy with --force.
func forcedDestroy(t *testing.T) (lateRoute, *routePull) {
	t.Helper()
	r := mergedRoutes(t)["destroy"](t)
	p := startRoutePull(t, r.clone)
	setDestroyFlags(t, true, false, "")
	return r, p
}

// A forced destroy goes on without the proof, and then doesn't say it has it.
func TestDestroyForce_SaysNothingOfABranchNoLongerProven(t *testing.T) {
	r, p := forcedDestroy(t)
	ran := atTheFlip(t, func() { p.set(false, false) })
	out, _, gone := r.run(t)
	if !ran() || !gone {
		t.Fatalf("changed %t, gone %t:\n%s", ran(), gone, out)
	}
	if strings.Contains(out, "lets go branch feat") {
		t.Errorf("it still says the pull request holds the commits:\n%s", out)
	}
	if !strings.Contains(out, "merged PR #7 held these commits when niwa first asked, and that can't be shown any more") {
		t.Errorf("it doesn't say what it deletes:\n%s", out)
	}
}

// cleanup --discard-unpushed refuses once when the proof is lost after the flag
// was given, and the same command run again deletes the branch.
func TestCleanup_DiscardRefusesOnceForALostProof(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	p := startRoutePull(t, cleanupCloneInto(t, f.inst))
	ran := atTheFlip(t, func() { p.set(false, false) })

	_, _, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil || !ran() {
		t.Fatalf("changed %t, and cleanup gave %v", ran(), err)
	}
	for _, want := range []string{"merged PR #7 held these commits when niwa first asked", "nothing was removed", cleanupLateWayOut} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%s", want, err)
		}
	}
	assertCleanupKeptAll(t, f, tgtAlpha)

	if _, errOut, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID); err != nil {
		t.Fatalf("the second cleanup --discard-unpushed: %v\n%s", err, errOut)
	}
	if exists(f.inst) {
		t.Error("the instance is still there")
	}
}

// Only the branch that lost its proof loses its line, not one of the same name
// in another repository.
func TestWithoutUnproven(t *testing.T) {
	merged := func(branches ...string) []workspace.MergedBranch {
		var out []workspace.MergedBranch
		for _, b := range branches {
			out = append(out, workspace.MergedBranch{Branch: b, Repo: "acme/widget", Pull: 7})
		}
		return out
	}
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: "app", Merged: merged("feat", "fix")}, {Name: "lib", Merged: merged("feat")}}}
	unproven := workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: "app", Losses: []workspace.Loss{{Branch: "feat"}}}}}
	got := strings.Join(mergedLines(withoutUnproven(scan, unproven)), "\n")
	const want = "niwa: lets go branch fix in app: merged PR #7 of acme/widget holds its commits\n" +
		"niwa: lets go branch feat in lib: merged PR #7 of acme/widget holds its commits"
	if got != want {
		t.Errorf("lines:\n%s\nwant:\n%s", got, want)
	}
	if n := len(mergedLines(scan)); n != 3 {
		t.Errorf("the scan itself has %d lines left, want 3", n)
	}
}

// A GitHub that doesn't answer takes none of the time the local reads of the
// last look have, and they come after it, so they find what arrived while it
// was asked.
func TestRemovalByHand_ASlowGitHubLeavesTheLastLookItsTime(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force %t", force), func(t *testing.T) {
			r, p := forcedDestroy(t)
			setDestroyFlags(t, force, false, "")
			hang := make(chan struct{})
			t.Cleanup(func() { close(hang) })
			prev := removalpass.PassDeadline
			t.Cleanup(func() { removalpass.PassDeadline = prev })
			ran := atTheFlip(t, func() {
				removalpass.PassDeadline = 4 * time.Second
				p.mu.Lock()
				p.hang = hang
				p.onHang = sync.OnceFunc(func() {
					if err := os.WriteFile(filepath.Join(r.inst, "late.txt"), []byte("late\n"), 0o644); err != nil {
						t.Error(err)
					}
				})
				p.mu.Unlock()
			})
			out, _, gone := r.run(t)
			if !ran() || gone != force {
				t.Fatalf("changed %t, gone %t:\n%s", ran(), gone, out)
			}
			for _, s := range []string{
				"changed during the pass: late.txt",
				"that can't be shown any more: asking GitHub whether a merged pull request holds these commits timed out after 4s",
			} {
				if !strings.Contains(out, s) {
					t.Errorf("the output lacks %q:\n%s", s, out)
				}
			}
			if strings.Contains(out, "lets go branch feat") {
				t.Errorf("it still says the pull request holds the commits:\n%s", out)
			}
		})
	}
}

// The routes above answer git's side themselves. This is what a removal's own
// git builder gives for the two calls the proof adds.
func TestRemovalEnv_AnswersTheTwoCallsOfTheMergedProof(t *testing.T) {
	r := mergedRoutes(t)["destroy"](t)
	startRoutePull(t, r.clone)
	head := strings.TrimSpace(passGitOut(t, r.clone, "ls-remote", "origin", "refs/pull/7/head"))
	env := removalpass.NewRemovalEnv(r.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "--get-all", "remote.origin.url"}, strings.TrimSpace(passGitOut(t, r.clone, "remote", "get-url", "origin"))},
		{[]string{"ls-remote", "origin", "refs/pull/7/head"}, head},
	} {
		cmd, err := env.ScanCommand(context.Background(), r.clone, nil, c.args...)
		if err != nil {
			t.Fatalf("git %v: %v", c.args, err)
		}
		if out, err := cmd.Output(); err != nil || c.want == "" || strings.TrimSpace(string(out)) != c.want {
			t.Errorf("git %v gave %q and %v, want %q", c.args, out, err, c.want)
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
