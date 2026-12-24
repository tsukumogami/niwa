package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// liveProofFixture is the single-instance layout with a local bare
// repository as origin, holding main, and the workspace configuration naming
// it by file URL. The clone has what a push leaves, refs/remotes/origin/main
// and no origin/HEAD, and the removal environment admits file remotes. No
// test here reaches a real remote.
type liveProofFixture struct {
	*verdictFixture
}

// newLiveProofFixture builds the fixture on newSingleVerdictFixture's live
// origin. defaultBranch is the configuration's [workspace] default_branch,
// or "" for none.
func newLiveProofFixture(t *testing.T, defaultBranch string) *liveProofFixture {
	t.Helper()
	lf := &liveProofFixture{verdictFixture: newSingleVerdictFixture(t, "")}
	lf.config(t, "file://"+lf.bare, defaultBranch)
	return lf
}

// config writes the workspace configuration naming the repository at url.
func (f *liveProofFixture) config(t *testing.T, url, defaultBranch string) {
	t.Helper()
	cfg := "[workspace]\nname = \"testws\"\n"
	if defaultBranch != "" {
		cfg += "default_branch = \"" + defaultBranch + "\"\n"
	}
	cfg += "\n[groups." + f.group + "]\n\n[repos." + f.repo + "]\nurl = \"" + url + "\"\ngroup = \"" + f.group +
		"\"\n\n[repos." + f.repo + ".claude]\nenabled = false\n"
	putFile(t, sessionlist.WorkspaceConfigPath(f.ws), cfg)
}

// committed makes a worktree with one commit of its own and returns it and
// the commit.
func (f *liveProofFixture) committed(t *testing.T, name string) (worktree.SessionLifecycleState, string) {
	t.Helper()
	st := f.worktree(t, name)
	return st, commitNew(t, st.WorktreePath, name+".txt")
}

// destroyWorktree runs `niwa worktree destroy` on st without --force.
func (f *liveProofFixture) destroyWorktree(t *testing.T, st worktree.SessionLifecycleState) string {
	t.Helper()
	_, stderr, err := f.destroy(t, "worktree", st.SessionID)
	if err != nil {
		t.Fatalf("destroy = %v\nstderr:\n%s", err, stderr)
	}
	if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
		t.Errorf("worktree still on disk (stat err %v)", serr)
	}
	return stderr
}

func (f *liveProofFixture) wantBranchKept(t *testing.T, st worktree.SessionLifecycleState, stderr string, want ...string) {
	t.Helper()
	if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Fatalf("branch %s was deleted\nstderr:\n%s", st.EffectiveBranchName(), stderr)
	}
	for _, w := range append([]string{"was not deleted"}, want...) {
		if !strings.Contains(stderr, w) {
			t.Errorf("stderr doesn't say %q:\n%s", w, stderr)
		}
	}
}

func (f *liveProofFixture) wantBranchDeleted(t *testing.T, st worktree.SessionLifecycleState, stderr string) {
	t.Helper()
	if branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Errorf("branch %s was kept\nstderr:\n%s", st.EffectiveBranchName(), stderr)
	}
	if strings.Contains(stderr, "was not deleted") {
		t.Errorf("stderr has a kept-branch warning:\n%s", stderr)
	}
}

// pushToBare points the bare repository's branch at commit, as a push to it
// from elsewhere would, without touching the clone's refs.
func (f *liveProofFixture) pushToBare(t *testing.T, from, branch, commit string) {
	t.Helper()
	passGit(t, from, "push", "-q", "file://"+f.bare, commit+":refs/heads/"+branch)
}

// The green control: the bare repository's main holds the tip, so the branch
// goes with no warning.
func TestWorktreeBranchLive_TheLiveDefaultHoldingTheTipDeletes(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, tip := f.committed(t, "landed")
	f.pushToBare(t, st.WorktreePath, "main", tip)
	f.wantBranchDeleted(t, st, f.destroyWorktree(t, st))
}

// The clone's own refs/remotes/origin/main is no proof: an agent can set it,
// and the remote never saw the commit.
func TestWorktreeBranchLive_AStaleLocalDefaultKeeps(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, tip := f.committed(t, "stale")
	passGit(t, f.repoPath, "update-ref", "refs/remotes/origin/main", tip)
	passGit(t, f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	f.wantBranchKept(t, st, f.destroyWorktree(t, st))
}

// main held the tip when the clone last fetched, and was force-moved since:
// the live tip decides, and the branch stays.
func TestWorktreeBranchLive_AForceMovedDefaultKeeps(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	base := strings.TrimSpace(passGitOut(t, f.repoPath, "rev-parse", "main"))
	st, tip := f.committed(t, "moved")
	passGit(t, st.WorktreePath, "push", "-q", "origin", "HEAD:main")
	if got := strings.TrimSpace(passGitOut(t, f.repoPath, "rev-parse", "refs/remotes/origin/main")); got != tip {
		t.Fatalf("the push left origin/main at %s, want %s", got, tip)
	}
	passGit(t, f.bare, "update-ref", "refs/heads/main", base)
	f.wantBranchKept(t, st, f.destroyWorktree(t, st))
}

// The clone's remote, rewritten by its URL or by an insteadOf in its own
// configuration, names a second repository whose main holds the tip. The
// proof reads the URL the workspace configuration names, so it stays.
func TestWorktreeBranchLive_ARewrittenOriginKeeps(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rewrite func(t *testing.T, f *liveProofFixture, other string)
	}{
		{"remote.origin.url", func(t *testing.T, f *liveProofFixture, other string) {
			passGit(t, f.repoPath, "config", "remote.origin.url", "file://"+other)
		}},
		{"insteadOf", func(t *testing.T, f *liveProofFixture, other string) {
			passGit(t, f.repoPath, "config", "url.file://"+other+".insteadOf", "file://"+f.bare)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveProofFixture(t, "main")
			st, tip := f.committed(t, "rewritten")
			other := filepath.Join(canonicalTempDir(t), "other.git")
			passGit(t, f.repoPath, "init", "-q", "--bare", "-b", "main", other)
			passGit(t, st.WorktreePath, "push", "-q", "file://"+other, tip+":refs/heads/main")
			tc.rewrite(t, f, other)
			passGit(t, f.repoPath, "fetch", "-q", "origin")
			if got := strings.TrimSpace(passGitOut(t, f.repoPath, "rev-parse", "refs/remotes/origin/main")); got != tip {
				t.Fatalf("the fetch left origin/main at %s, want %s", got, tip)
			}
			f.wantBranchKept(t, st, f.destroyWorktree(t, st))
		})
	}
}

// An insteadOf in the person's global git configuration doesn't apply
// either: the removal environment sets GIT_CONFIG_GLOBAL=/dev/null on every
// call but the credential-helper read, which reads only credential.helper.
func TestWorktreeBranchLive_AGlobalInsteadOfDoesNotApply(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, tip := f.committed(t, "global")
	other := filepath.Join(canonicalTempDir(t), "other.git")
	passGit(t, f.repoPath, "init", "-q", "--bare", "-b", "main", other)
	passGit(t, st.WorktreePath, "push", "-q", "file://"+other, tip+":refs/heads/main")
	putFile(t, filepath.Join(enginebase.HomeDir(), ".gitconfig"), "[url \"file://"+other+"\"]\n\tinsteadOf = file://"+f.bare+"\n")
	f.wantBranchKept(t, st, f.destroyWorktree(t, st))
}

// A URL that can't be read keeps the branch, and the warning says the live
// read failed and why.
func TestWorktreeBranchLive_AnUnreachableURLKeepsNamingTheFailure(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, tip := f.committed(t, "unreachable")
	passGit(t, f.repoPath, "update-ref", "refs/remotes/origin/main", tip)
	f.config(t, "file://"+filepath.Join(canonicalTempDir(t), "gone", "myrepo.git"), "main")
	f.wantBranchKept(t, st, f.destroyWorktree(t, st), "default branch", "couldn't be read", "fatal:")
}

// With no default recorded, the default is the branch the remote's HEAD
// names live. The clone's refs/remotes/origin/HEAD, repointed at a branch
// that holds the tip, is no proof.
func TestWorktreeBranchLive_NoRecordedDefaultIgnoresTheLocalOriginHead(t *testing.T) {
	f := newLiveProofFixture(t, "")
	st, tip := f.committed(t, "repointed")
	passGit(t, f.repoPath, "update-ref", "refs/remotes/origin/feature", tip)
	passGit(t, f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/feature")
	f.wantBranchKept(t, st, f.destroyWorktree(t, st))
}

// With no default recorded, the remote's HEAD naming main, whose live tip
// holds the branch's, is the proof.
func TestWorktreeBranchLive_NoRecordedDefaultFollowsTheLiveHead(t *testing.T) {
	f := newLiveProofFixture(t, "")
	st, tip := f.committed(t, "head")
	f.pushToBare(t, st.WorktreePath, "main", tip)
	f.wantBranchDeleted(t, st, f.destroyWorktree(t, st))
}

// A remote HEAD naming a session branch names no default, though that
// branch holds the tip.
func TestWorktreeBranchLive_ALiveHeadOnASessionBranchKeeps(t *testing.T) {
	f := newLiveProofFixture(t, "")
	st, tip := f.committed(t, "session-head")
	f.pushToBare(t, st.WorktreePath, "session/x", tip)
	passGit(t, f.bare, "symbolic-ref", "HEAD", "refs/heads/session/x")
	f.wantBranchKept(t, st, f.destroyWorktree(t, st))
}

// pushUpstream pushes the session branch to origin with its upstream set, as
// an agent pushing its work for review does: `git branch -d` then deletes it,
// since its upstream holds its tip, though nothing merged it.
func pushUpstream(t *testing.T, st worktree.SessionLifecycleState) {
	t.Helper()
	passGit(t, st.WorktreePath, "push", "-q", "-u", "origin", st.EffectiveBranchName())
}

// wantKeptBranchLine checks stderr has the kept-branch line for st.
func wantKeptBranchLine(t *testing.T, st worktree.SessionLifecycleState, stderr string) {
	t.Helper()
	prefix := "niwa: kept branch " + st.EffectiveBranchName() + " of worktree "
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, prefix) {
			return
		}
	}
	t.Errorf("stderr has no line starting %q:\n%s", prefix, stderr)
}

// The hook teardown proves the branch as `niwa worktree destroy` does: a
// branch pushed for review and never merged stays, with a line saying so,
// and the hook still exits 0.
func TestWorktreeBranchLive_HookTeardownKeepsAPushedUnmergedBranch(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, _ := f.committed(t, "pushed")
	pushUpstream(t, st)
	stderr := f.hookRemove(t, st.WorktreePath)
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree still on disk (stat err %v)\nstderr:\n%s", err, stderr)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
		t.Errorf("record status %q; want ended", got)
	}
	if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Fatalf("branch %s was deleted: its upstream holding its tip isn't a merge\nstderr:\n%s", st.EffectiveBranchName(), stderr)
	}
	wantKeptBranchLine(t, st, stderr)
}

// The hook teardown deletes a branch the live default holds.
func TestWorktreeBranchLive_HookTeardownDeletesABranchTheLiveDefaultHolds(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st, tip := f.committed(t, "merged")
	f.pushToBare(t, st.WorktreePath, "main", tip)
	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookRemoved(t, st, stderr)
}

// The reap sweep proves the branch too. It removes only a worktree still at
// its base commit, so the case `git branch -d` loses is a base no local
// branch holds any more (main was reset past it) that the session branch's
// upstream holds.
func TestWorktreeBranchLive_ReapKeepsAPushedUnmergedBranch(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	t.Setenv("NIWA_REAP_IDLE_GRACE", "24h")
	jobs := scratchJobsDir(t)
	commitNew(t, f.repoPath, "second.txt")
	st := createHookWorktreeFor(t, f.createFlowFixture, "reaped", otherSessionID, idleTranscript(t, 48*time.Hour))
	pushUpstream(t, st)
	passGit(t, f.repoPath, "reset", "-q", "--hard", "HEAD~1")
	backdate(t, f.createFlowFixture, st, 48*time.Hour)

	n, stderr := sweep(t, f.createFlowFixture, jobs)
	if n != 1 {
		t.Fatalf("sweep removed %d, want 1\nstderr:\n%s", n, stderr)
	}
	if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Fatalf("branch %s was deleted: its upstream holding its tip isn't a merge\nstderr:\n%s", st.EffectiveBranchName(), stderr)
	}
	wantKeptBranchLine(t, st, stderr)
}

// The reap sweep deletes a branch at its base when the live default holds
// it.
func TestWorktreeBranchLive_ReapDeletesABranchTheLiveDefaultHolds(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	t.Setenv("NIWA_REAP_IDLE_GRACE", "24h")
	jobs := scratchJobsDir(t)
	st := createHookWorktreeFor(t, f.createFlowFixture, "reaped", otherSessionID, idleTranscript(t, 48*time.Hour))
	backdate(t, f.createFlowFixture, st, 48*time.Hour)

	n, stderr := sweep(t, f.createFlowFixture, jobs)
	if n != 1 {
		t.Fatalf("sweep removed %d, want 1\nstderr:\n%s", n, stderr)
	}
	if branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Errorf("branch %s was kept; the live default holds its tip\nstderr:\n%s", st.EffectiveBranchName(), stderr)
	}
}

// A sweep whose every read of the default fails the same way, as with the
// network down, keeps each branch with its own line and then says once that
// every read failed alike; a sweep that made one read says nothing more.
func TestWorktreeBranchLive_ReapWithEveryReadFailingSaysSoOnce(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f := newLiveProofFixture(t, "main")
			t.Setenv("NIWA_REAP_IDLE_GRACE", "24h")
			jobs := scratchJobsDir(t)
			var sts []worktree.SessionLifecycleState
			for i := 0; i < n; i++ {
				st := createHookWorktreeFor(t, f.createFlowFixture, "down-"+strconv.Itoa(i), otherSessionID, idleTranscript(t, 48*time.Hour))
				backdate(t, f.createFlowFixture, st, 48*time.Hour)
				sts = append(sts, st)
			}
			f.config(t, "file://"+filepath.Join(canonicalTempDir(t), "gone", "myrepo.git"), "main")

			removed, stderr := sweep(t, f.createFlowFixture, jobs)
			if removed != n {
				t.Fatalf("sweep removed %d, want %d\nstderr:\n%s", removed, n, stderr)
			}
			for _, st := range sts {
				if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
					t.Errorf("branch %s was deleted with its default unreadable\nstderr:\n%s", st.EffectiveBranchName(), stderr)
				}
				wantKeptBranchLine(t, st, stderr)
			}
			summary := "niwa: the default branch couldn't be read for any of the "
			got := strings.Count(stderr, summary)
			want := 0
			if n > 1 {
				want = 1
			}
			if got != want {
				t.Fatalf("stderr has %d summary lines, want %d:\n%s", got, want, stderr)
			}
			if want == 1 && !strings.Contains(stderr, summary+"2 branches this sweep checked, each failing the same way: fatal:") {
				t.Errorf("the summary doesn't count the reads or name git's failure:\n%s", stderr)
			}
		})
	}
}

// rollback runs the failed-create rollback on st and returns its error.
func rollback(t *testing.T, f *liveProofFixture, st worktree.SessionLifecycleState) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := reconcileFailedHookCreate(&stderr, f.root, st.SessionID, errCallerCause, nil)
	if err == nil || !errors.Is(err, errCallerCause) {
		t.Fatalf("reconcileFailedHookCreate = %v; want the cause wrapped", err)
	}
	if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
		t.Errorf("worktree still on disk (stat err %v)\nerror: %v\nstderr:\n%s", serr, err, stderr.String())
	}
	return stderr.String(), err
}

// The failed-create rollback deletes a fresh branch at a base the live
// default holds, with no warning.
func TestWorktreeBranchLive_RollbackDeletesAFreshBranchTheLiveDefaultHolds(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	st := f.worktree(t, "rolled")
	stderr, err := rollback(t, f, st)
	if !strings.HasSuffix(err.Error(), "(the partially created worktree was rolled back)") {
		t.Errorf("rollback = %v; want a clean rollback\nstderr:\n%s", err, stderr)
	}
	if branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Errorf("branch %s was kept; the live default holds its tip", st.EffectiveBranchName())
	}
}

// A fresh branch at a base the remote never saw (the clone's main is ahead of
// origin's) is kept with the warning, since nothing proves it: the rollback
// error carries it.
func TestWorktreeBranchLive_RollbackKeepsAFreshBranchTheLiveDefaultLacks(t *testing.T) {
	f := newLiveProofFixture(t, "main")
	commitNew(t, f.repoPath, "ahead.txt")
	st := f.worktree(t, "rolled-ahead")
	stderr, err := rollback(t, f, st)
	if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Fatalf("branch %s was deleted though the remote never saw its tip\nerror: %v", st.EffectiveBranchName(), err)
	}
	if !strings.Contains(err.Error(), "was not deleted") {
		t.Errorf("rollback = %v; want it to carry the kept-branch warning\nstderr:\n%s", err, stderr)
	}
}
