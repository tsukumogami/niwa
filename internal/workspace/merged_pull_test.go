package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// mergedFixture is a clone whose branch feat somebody else finished: the clone
// has the first commit, the other clone added a second, pull request 7 was
// squash-merged and later commits on main rewrote the same lines, so nothing
// but the pull request shows where the first commit is.
type mergedFixture struct {
	*durableFixture
	tip   string
	forge *fakeForge
}

// widgetPull is pull request 7 of the fixture's repository, merged into its
// default branch.
func widgetPull() CommitPull {
	return CommitPull{Number: 7, Merged: true, BaseRepo: "acme/widget", BaseRef: "main", BaseDefault: "main"}
}

func newMergedFixture(t *testing.T) *mergedFixture {
	t.Helper()
	f := &mergedFixture{durableFixture: newDurableFixture(t)}
	gitRun(t, f.repo, "checkout", "-q", "-b", "feat")
	f.commit(f.repo, "f.txt", "started\n", "start")
	f.tip = f.rev(f.repo, "HEAD")
	gitRun(t, f.repo, "push", "-q", "-u", "origin", "feat")

	gitRun(t, f.other, "fetch", "-q", "origin")
	gitRun(t, f.other, "checkout", "-q", "-b", "feat", "origin/feat")
	f.commit(f.other, "f.txt", "finished\n", "finish")
	gitRun(t, f.other, "push", "-q", "origin", "feat", "feat:refs/pull/7/head")
	f.squashMerge("feat")
	f.pushToMainFromOther("f.txt", "rewritten\n", "rewrite")
	f.asGitHub()
	f.forge = &fakeForge{}
	f.answer(widgetPull())
	return f
}

// answer makes the forge name pulls for the branch's commit and none for any
// other, as GitHub does for a commit it doesn't know.
func (f *mergedFixture) answer(pulls ...CommitPull) {
	f.forge.pulls = func(sha string) ([]CommitPull, error) {
		if sha != f.tip {
			return nil, nil
		}
		return pulls, nil
	}
}

func (f *mergedFixture) rev(dir, name string) string {
	f.t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", name).Output()
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// forcePushPull gives the pull request a head without the branch's commit.
func (f *mergedFixture) forcePushPull() {
	f.t.Helper()
	gitRun(f.t, f.other, "push", "-q", "-f", "origin", "main:refs/pull/7/head")
}

// options are a scan's, reading the remote as a removal does: what the clone
// lacks goes into a store of its own.
func (f *mergedFixture) options(opts ...ScanOption) []ScanOption {
	return append([]ScanOption{withPlainGit(), WithNetworkTimeout(10 * time.Second), WithForge(f.forge), WithRemoteFetch(f.fetchAll)}, opts...)
}

func (f *mergedFixture) fetchAll(ctx context.Context, _, _ string, _ []string) (string, error) {
	store := filepath.Join(f.t.TempDir(), "store.git")
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--mirror", f.bare, store).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git clone: %v: %s", err, out)
	}
	return filepath.Join(store, "objects"), nil
}

func (f *mergedFixture) judge(opts ...ScanOption) InstanceScan {
	f.t.Helper()
	return f.scan(f.options(opts...)...)
}

func mergedOf(s InstanceScan) []MergedBranch {
	var out []MergedBranch
	for _, r := range s.Repos {
		out = append(out, r.Merged...)
	}
	return out
}

// requireKept fails unless feat is a finding whose detail has every fragment,
// and no branch was let go.
func (f *mergedFixture) requireKept(s InstanceScan, fragments ...string) {
	f.t.Helper()
	ls := branchLosses(s, "feat")
	if len(ls) != 1 {
		f.t.Fatalf("want one finding for feat, got %+v", allLosses(s))
	}
	for _, frag := range fragments {
		if !strings.Contains(ls[0].Detail, frag) {
			f.t.Errorf("detail %q lacks %q", ls[0].Detail, frag)
		}
	}
	if m := mergedOf(s); len(m) != 0 {
		f.t.Errorf("let go as merged: %+v", m)
	}
}

func TestMerged_ABranchItsMergedPullRequestHoldsPasses(t *testing.T) {
	for _, gone := range []bool{true, false} {
		t.Run(map[bool]string{true: "remote branch deleted", false: "remote branch still there"}[gone], func(t *testing.T) {
			f := newMergedFixture(t)
			if gone {
				f.deleteRemoteBranch("feat")
			}
			s := f.judge()
			requireClean(t, s)
			m := mergedOf(s)
			if len(m) != 1 || m[0].Branch != "feat" || m[0].Commit != f.tip || m[0].Repo != "acme/widget" || m[0].Pull != 7 {
				t.Errorf("merged branches %+v; want feat at %s in PR 7 of acme/widget", m, f.tip)
			}
		})
	}
}

// A commit made after the pull request's exists only here.
func TestMerged_OneMoreLocalCommitKeeps(t *testing.T) {
	for _, gone := range []bool{true, false} {
		for _, wrong := range []bool{false, true} {
			t.Run(fmt.Sprintf("remote branch deleted %t, GitHub names the PR for it %t", gone, wrong), func(t *testing.T) {
				f := newMergedFixture(t)
				if gone {
					f.deleteRemoteBranch("feat")
				}
				f.commit(f.repo, "late.txt", "late\n", "after")
				if wrong {
					f.tip = f.rev(f.repo, "HEAD")
					f.requireKept(f.judge(), "PR #7 merged, but its head on origin doesn't hold these commits")
					return
				}
				f.requireKept(f.judge())
			})
		}
	}
}

func TestMerged_WhatProvesNothingKeeps(t *testing.T) {
	pull := func(change func(*CommitPull)) func(*mergedFixture) {
		return func(f *mergedFixture) {
			p := widgetPull()
			change(&p)
			f.answer(p)
		}
	}
	for _, c := range []struct {
		name string
		set  func(f *mergedFixture)
		says string
	}{
		{"no pull request", func(f *mergedFixture) { f.answer() }, "not matched by content"},
		// GitHub's answer for an open pull request and for one closed without
		// merging differ only in a state the scan has no use for.
		{"not merged", pull(func(p *CommitPull) { p.Merged = false }), "not matched by content"},
		// Pull request 7 of the clone's own repository holds the commits too,
		// so only the repository GitHub names keeps this one.
		{"merged in the fork's parent", pull(func(p *CommitPull) { p.BaseRepo = "upstream/widget" }),
			"PR #7 with these commits merged in upstream/widget, not in acme/widget"},
		{"merged into another branch", pull(func(p *CommitPull) { p.BaseRef = "next" }),
			"PR #7 with these commits merged into next, not the default branch"},
		{"GitHub fails", func(f *mergedFixture) { f.forge.err = errors.New("no route to host") },
			"asking GitHub whether a merged pull request holds these commits failed: no route to host"},
		{"the run stopped asking", func(f *mergedFixture) { f.forge.err = ErrForgeStopped },
			"whether a merged pull request holds these commits wasn't checked on GitHub"},
		{"the run stopped asking and says why", func(f *mergedFixture) {
			f.forge.err = fmt.Errorf("%w: GitHub refused the login", ErrForgeStopped)
		}, "whether a merged pull request holds these commits wasn't checked on GitHub: GitHub refused the login"},
		{"force-pushed since", func(f *mergedFixture) { f.forcePushPull() }, "its head on origin doesn't hold these commits"},
		{"no pull ref", func(f *mergedFixture) { gitRun(f.t, f.bare, "update-ref", "-d", "refs/pull/7/head") },
			"its head on origin doesn't hold these commits"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergedFixture(t)
			f.deleteRemoteBranch("feat")
			c.set(f)
			s := f.judge()
			f.requireKept(s, c.says)
			if c.says != "not matched by content" && strings.Contains(allLosses(s)[0].Detail, "not matched by content") {
				t.Errorf("the reason also blames the content: %q", allLosses(s)[0].Detail)
			}
		})
	}
}

// The pull request's head is read after GitHub answered, so one that changes
// while GitHub is asked keeps.
func TestMerged_TheHeadIsReadAfterGitHubsAnswer(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	f.forge.pulls = func(string) ([]CommitPull, error) {
		f.forcePushPull()
		return []CommitPull{widgetPull()}, nil
	}
	f.requireKept(f.judge(), "its head on origin doesn't hold these commits")
}

func TestMerged_AnAnswerOutOfTimeKeeps(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	f.requireKept(f.judge(WithForge(slowForge{}), WithNetworkTimeout(2*time.Second)),
		"asking GitHub whether a merged pull request holds these commits timed out after 2s")
}

// The head has commits this clone lacks, and they can't be fetched.
func TestMerged_AHeadThatCantBeFetchedKeeps(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	head := f.rev(f.bare, "refs/pull/7/head")
	f.requireKept(f.judge(WithRemoteFetch(func(ctx context.Context, dir, remote string, ids []string) (string, error) {
		if len(ids) == 1 && ids[0] == head {
			return "", errors.New("remote hung up")
		}
		return f.fetchAll(ctx, dir, remote, ids)
	})), "PR #7 merged, but whether it still holds these commits couldn't be checked: remote hung up")
}

// failingGit is a scan's git builder that fails each call match picks with
// code and runs the others.
func failingGit(match func(args []string) bool, code int) ScanOption {
	return WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
		if match(args) {
			return exec.CommandContext(ctx, "/bin/sh", "-c", fmt.Sprintf("exit %d", code)), nil
		}
		return plainGitCommand(ctx, dir, env, args...)
	})
}

// A git call that fails is no answer about the commits, and says so. Git's exit
// code 1 is one: no such setting, or not an ancestor.
func TestMerged_AGitCallThatFailsKeepsAndSaysSo(t *testing.T) {
	config := func(args []string) bool { return args[0] == "config" && args[1] == "--get-all" }
	for _, c := range []struct {
		name  string
		match func(f *mergedFixture) func([]string) bool
		code  int
		says  string
		not   string
	}{
		{"origin's URL can't be read", func(*mergedFixture) func([]string) bool { return config }, 3,
			"whether a merged pull request holds these commits wasn't checked: origin's URL couldn't be read", ""},
		{"origin has no URL", func(*mergedFixture) func([]string) bool { return config }, 1, "not matched by content", "origin's URL"},
		{"the head can't be read", func(*mergedFixture) func([]string) bool {
			return func(args []string) bool { return args[0] == "ls-remote" && args[len(args)-1] == "refs/pull/7/head" }
		}, 128, "PR #7 merged, but whether it still holds these commits couldn't be checked: git ls-remote", ""},
		{"the head's history can't be read", func(f *mergedFixture) func([]string) bool {
			head := f.rev(f.bare, "refs/pull/7/head")
			return func(args []string) bool { return args[0] == "merge-base" && args[len(args)-1] == head }
		}, 128, "PR #7 merged, but whether it still holds these commits couldn't be checked: git merge-base", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergedFixture(t)
			f.deleteRemoteBranch("feat")
			s := f.judge(failingGit(c.match(f), c.code))
			f.requireKept(s, c.says)
			if d := allLosses(s)[0].Detail; c.not != "" && strings.Contains(d, c.not) {
				t.Errorf("detail %q has %q", d, c.not)
			}
		})
	}
}

// Of several pull requests one that holds the commits is enough, and without
// one a check that couldn't run is told before a pull request that came close.
func TestMerged_SeveralPullRequests(t *testing.T) {
	next, holds := widgetPull(), widgetPull()
	next.Number, next.BaseRef = 5, "next"
	broken := failingGit(func(args []string) bool { return args[0] == "ls-remote" && args[len(args)-1] == "refs/pull/7/head" }, 128)
	for _, pulls := range [][]CommitPull{{next, holds}, {holds, next}} {
		f := newMergedFixture(t)
		f.deleteRemoteBranch("feat")
		f.answer(pulls...)
		requireClean(t, f.judge())
		f.requireKept(f.judge(broken), "PR #7 merged, but whether it still holds these commits couldn't be checked")
	}
}

// What the pass remembers of the remote isn't what the remote has now.
func TestMerged_TheHeadIsNeverAStoredAnswer(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	stored := WithRemoteReadCache(NewRemoteReadCache(), func(_ context.Context, _ string, args []string) (string, bool) {
		return strings.Join(args, " "), true
	})
	requireClean(t, f.judge(stored))
	f.forcePushPull()
	f.requireKept(f.judge(stored), "its head on origin doesn't hold these commits")
}

// ls-remote also lists a ref whose name only ends in the one asked for.
func TestMerged_OnlyThePullRequestsOwnHeadCounts(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	gitRun(t, f.bare, "update-ref", "refs/z/refs/pull/7/head", f.tip)
	f.forcePushPull()
	f.requireKept(f.judge(), "its head on origin doesn't hold these commits")
}

func TestMerged_AHeadTheScanHasNowhereToFetchKeeps(t *testing.T) {
	f := newMergedFixture(t)
	f.deleteRemoteBranch("feat")
	f.requireKept(f.judge(WithRemoteFetch(nil)), "PR #7 merged, but whether it still holds these commits couldn't be checked: the scan has no scratch store")
}

// A branch the remote still has says both why that branch doesn't count and why
// the pull request doesn't.
func TestMerged_TheReasonStandsBesideALiveRemoteBranchs(t *testing.T) {
	f := newMergedFixture(t)
	gitRun(t, f.bare, "update-ref", "refs/heads/feat", f.tip)
	f.forge.prs = map[string]HeadPR{"feat": {State: HeadPRMerged, Number: 7}}
	p := widgetPull()
	p.BaseRef = "next"
	f.answer(p)
	f.requireKept(f.judge(), "origin/feat", "PR #7 with these commits merged into next, not the default branch")
}

// With origin down, a finding about another remote's copy says that the merged
// pull request wasn't looked for, and why; one that already says origin is
// down doesn't say it twice.
func TestMerged_AnOriginThatIsDownIsNamed(t *testing.T) {
	const why = "whether a merged pull request holds these commits wasn't checked: couldn't reach origin: "
	for _, c := range []struct {
		name string
		// fork is what the second remote has for the branch: "live",
		// "deleted" or "" for never pushed there.
		fork string
		says string
	}{
		{"live on another remote", "live", "pushed to fork/feat"},
		{"gone from another remote", "deleted", "fork/feat no longer exists on the remote"},
		{"on no other remote", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergedFixture(t)
			f.deleteRemoteBranch("feat")
			fork := filepath.Join(t.TempDir(), "fork.git")
			gitRun(t, filepath.Dir(fork), "clone", "-q", "--bare", f.bare, fork)
			gitRun(t, f.repo, "remote", "add", "fork", fork)
			if c.fork != "" {
				gitRun(t, f.repo, "push", "-q", "-u", "fork", "feat")
			}
			if c.fork == "deleted" {
				gitRun(t, fork, "update-ref", "-d", "refs/heads/feat")
			}
			if err := os.Rename(f.bare, f.bare+".away"); err != nil {
				t.Fatal(err)
			}
			s := f.judge()
			f.requireKept(s, "couldn't reach origin: ", c.says)
			detail := allLosses(s)[0].Detail
			if n := strings.Count(detail, "couldn't reach origin"); n != 1 {
				t.Errorf("origin is named %d times, want once: %s", n, detail)
			}
			if got := strings.Contains(detail, why); got != (c.fork != "") {
				t.Errorf("says the pull request wasn't looked for: %t: %s", got, detail)
			}
			if strings.Contains(detail, "niwa release add") {
				t.Errorf("sends the person to a release: %s", detail)
			}
			if len(f.forge.askedCommit) != 0 {
				t.Errorf("GitHub was asked about %v", f.forge.askedCommit)
			}
		})
	}
}

// Nobody is asked when there is nobody to ask, or nothing to ask about.
func TestMerged_WhenGitHubIsntAsked(t *testing.T) {
	const ghURL = "https://github.com/acme/widget.git"
	for _, c := range []struct {
		name string
		set  func(f *mergedFixture)
		kept bool
	}{
		{"origin isn't on GitHub", func(f *mergedFixture) { gitRun(f.t, f.repo, "remote", "set-url", "origin", f.bare) }, true},
		{"origin has two URLs", func(f *mergedFixture) { gitRun(f.t, f.repo, "remote", "set-url", "--add", "origin", ghURL) }, true},
		{"origin doesn't answer", func(f *mergedFixture) {
			if err := os.Rename(f.bare, f.bare+".away"); err != nil {
				f.t.Fatal(err)
			}
		}, true},
		{"the content is on main", func(f *mergedFixture) {
			gitRun(f.t, f.other, "push", "-q", "-f", "origin", f.tip+":refs/heads/main")
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergedFixture(t)
			f.deleteRemoteBranch("feat")
			c.set(f)
			s := f.judge()
			if c.kept {
				f.requireKept(s)
			} else {
				requireClean(t, s)
			}
			if len(f.forge.askedCommit) != 0 {
				t.Errorf("GitHub was asked about %v", f.forge.askedCommit)
			}
		})
	}
}

// The proof is for branches: a detached HEAD at the same commit, and a stash
// beside the branch, are judged as before.
func TestMerged_OnlyABranchIsLetGo(t *testing.T) {
	t.Run("detached HEAD", func(t *testing.T) {
		f := newMergedFixture(t)
		f.deleteRemoteBranch("feat")
		gitRun(t, f.repo, "checkout", "-q", "--detach")
		gitRun(t, f.repo, "branch", "-q", "-D", "feat")
		if s := f.judge(); !s.HasLoss() || len(mergedOf(s)) != 0 {
			t.Errorf("a detached HEAD was let go: losses %+v, merged %+v", allLosses(s), mergedOf(s))
		}
		if len(f.forge.askedCommit) != 0 {
			t.Errorf("GitHub was asked about %v", f.forge.askedCommit)
		}
	})
	t.Run("stash", func(t *testing.T) {
		f := newMergedFixture(t)
		f.deleteRemoteBranch("feat")
		if err := exec.Command("sh", "-c", "echo changed > "+filepath.Join(f.repo, "f.txt")).Run(); err != nil {
			t.Fatal(err)
		}
		gitRun(t, f.repo, "stash", "push", "-q")
		if ls := allLosses(f.judge()); len(ls) != 1 || ls[0].Kind != LossStash {
			t.Errorf("losses %+v; want the stash alone", ls)
		}
	})
}

// RecheckMerged asks everything again, so what changed since the scan keeps.
func TestRecheckMerged(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(f *mergedFixture)
		kind LossKind
		says string
	}{
		{"nothing changed", func(*mergedFixture) {}, "", ""},
		{"GitHub names no pull request", func(f *mergedFixture) { f.answer() }, LossUnlanded, "can't be shown any more"},
		{"GitHub can't be asked", func(f *mergedFixture) { f.forge.err = errors.New("no route to host") }, LossUnverified, "no route to host"},
		{"force-pushed", func(f *mergedFixture) { f.forcePushPull() }, LossUnlanded, "its head on origin doesn't hold these commits"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMergedFixture(t)
			f.deleteRemoteBranch("feat")
			s := f.judge()
			requireClean(t, s)
			c.set(f)
			again := RecheckMerged(s, f.options()...)
			if c.says == "" {
				requireClean(t, again)
			} else {
				requireBranchLoss(t, again, "feat", c.kind, "merged PR #7 held these commits when niwa first asked", c.says)
			}
			if len(f.forge.askedCommit) != 2 {
				t.Errorf("GitHub was asked %d times; want once by the scan and once again", len(f.forge.askedCommit))
			}
		})
	}
}
