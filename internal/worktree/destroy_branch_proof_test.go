package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProver answers DestroySessionProving's two questions from fixed
// values and records what it was asked. live, liveTip and liveWhy are
// LiveDefault's answer: the default branch's name and live tip, or why they
// couldn't be read.
type fakeProver struct {
	live, liveTip, liveWhy string
	ok                     bool
	kept                   string

	mu        sync.Mutex
	liveAsked int
	asked     []string // "<branch>@<tip>"
}

func (p *fakeProver) LiveDefault(ctx context.Context, repoPath string) (string, string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.liveAsked++
	return p.live, p.liveTip, p.liveWhy
}

func (p *fakeProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, branch+"@"+tip)
	return p.ok, p.kept
}

func (p *fakeProver) provedAsked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

// proofFixture is a repository with no remote-tracking refs and an active
// session whose worktree is on a fresh branch at main's commit, base.
type proofFixture struct {
	root, repoPath, sid, worktreePath, branch, base string
}

func mustGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd("git", args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

// newProofFixture makes the repository and the session. The repository has
// no refs/remotes at all: a test that wants the refs a clone has sets them.
func newProofFixture(t *testing.T) proofFixture {
	t.Helper()
	if _, err := runCmd("git", "--version"); err != nil {
		t.Skip("git not available")
	}
	// git names a checkout by its resolved path, and TMPDIR may be a link.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(root, "group", "myrepo")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "-C", repoPath, "init", "-b", "main")
	mustGit(t, "-C", repoPath, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "init")
	if err := os.MkdirAll(filepath.Join(root, ".niwa", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	sid, worktreePath, branch, err := CreateSession(context.Background(), CreateSessionParams{
		InstanceRoot: root,
		Repo:         "myrepo",
		Purpose:      "branch proof test",
		GitInvoker:   StdGitInvoker{},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	base := mustGit(t, "-C", repoPath, "rev-parse", "refs/heads/main")
	return proofFixture{root: root, repoPath: repoPath, sid: sid, worktreePath: worktreePath, branch: branch, base: base}
}

// localOrigin sets refs/remotes/origin/main at target and
// refs/remotes/origin/HEAD naming it, as a clone that fetched has them.
func (f proofFixture) localOrigin(t *testing.T, target string) {
	t.Helper()
	mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/main", target)
	mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
}

// commit puts one commit on the session branch, so its tip is in no other
// ref, and returns the tip.
func (f proofFixture) commit(t *testing.T) string {
	t.Helper()
	mustGit(t, "-C", f.worktreePath, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "work")
	return mustGit(t, "-C", f.repoPath, "rev-parse", "refs/heads/"+f.branch)
}

func (f proofFixture) branchExists(t *testing.T) bool {
	t.Helper()
	_, err := runCmd("git", "-C", f.repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+f.branch)
	return err == nil
}

func (f proofFixture) destroy(t *testing.T, p BranchProver) SessionLifecycleState {
	t.Helper()
	state, err := DestroySessionProving(context.Background(), f.root, f.sid, StdGitInvoker{}, DiscardingGitWorktreeRemover{Git: StdGitInvoker{}}, p)
	if err != nil {
		t.Fatalf("DestroySessionProving: %v", err)
	}
	if state.Status != SessionStatusEnded {
		t.Errorf("status = %q, want ended: the worktree goes whether or not the branch is kept", state.Status)
	}
	if _, err := os.Stat(f.worktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree %s is still there (%v); it is removed whether or not the branch is kept", f.worktreePath, err)
	}
	return state
}

// A branch whose tip is in the default branch's live tip is deleted without
// asking the prover: deleting it loses nothing. The clone has no
// remote-tracking ref at all, so only the live read can show it.
func TestDestroySessionProving_LiveDefaultHoldingTheTipIsDeleted(t *testing.T) {
	f := newProofFixture(t)
	p := &fakeProver{live: "main", liveTip: f.base, kept: "should not be asked"}
	state := f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept; the default branch's live tip holds its tip", f.branch)
	}
	if got := p.provedAsked(); len(got) != 0 {
		t.Errorf("prover asked %v; the live default shows the tip is merged", got)
	}
	if p.liveAsked != 1 {
		t.Errorf("live default read %d times, want once", p.liveAsked)
	}
	if state.BranchWarning != "" {
		t.Errorf("BranchWarning = %q, want none", state.BranchWarning)
	}
}

// The clone's own remote-tracking refs are no proof: an agent in the
// instance can set refs/remotes/origin/main and origin/HEAD to anything, and
// a fetch that ran before a force-push leaves them stale. With both at the
// branch's tip and the live default not holding it, the branch is kept and
// the prover decides.
func TestDestroySessionProving_AStaleLocalDefaultIsNoProof(t *testing.T) {
	f := newProofFixture(t)
	tip := f.commit(t)
	f.localOrigin(t, tip)
	p := &fakeProver{live: "main", liveTip: f.base, kept: "branch kept: no proof"}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Fatalf("branch %s was deleted on the clone's own origin/main", f.branch)
	}
	if want := f.branch + "@" + tip; len(p.provedAsked()) != 1 || p.provedAsked()[0] != want {
		t.Errorf("prover asked %v, want [%s]", p.provedAsked(), want)
	}
	if state.BranchWarning != "branch kept: no proof" {
		t.Errorf("BranchWarning = %q, want the prover's text", state.BranchWarning)
	}
}

// A live tip this clone doesn't have shows nothing: no fetch runs, and the
// prover decides.
func TestDestroySessionProving_ALiveTipTheCloneLacksIsNoProof(t *testing.T) {
	f := newProofFixture(t)
	f.commit(t)
	p := &fakeProver{live: "main", liveTip: strings.Repeat("0123456789", 4), kept: "branch kept"}
	f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted on a live tip the clone doesn't hold", f.branch)
	}
	if len(p.provedAsked()) != 1 {
		t.Errorf("prover asked %v, want once", p.provedAsked())
	}
}

// With no live default (the read failed), the prover decides; a no keeps the
// branch with its text.
func TestDestroySessionProving_NoLiveDefaultAsksTheProver(t *testing.T) {
	f := newProofFixture(t)
	p := &fakeProver{liveWhy: "the remote couldn't be read", kept: "branch kept: no proof"}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted with no default branch and no proof", f.branch)
	}
	if len(p.provedAsked()) != 1 {
		t.Errorf("prover asked %v, want once", p.provedAsked())
	}
	if state.BranchWarning != "branch kept: no proof" {
		t.Errorf("BranchWarning = %q, want the prover's text", state.BranchWarning)
	}
}

// A branch with its own commits is deleted only on the prover's yes, and the
// prover is asked about the branch's tip.
func TestDestroySessionProving_ProvenBranchIsDeleted(t *testing.T) {
	f := newProofFixture(t)
	tip := f.commit(t)
	p := &fakeProver{live: "main", liveTip: f.base, ok: true}
	state := f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept after the prover's yes", f.branch)
	}
	if want := f.branch + "@" + tip; len(p.provedAsked()) != 1 || p.provedAsked()[0] != want {
		t.Errorf("prover asked %v, want [%s]", p.provedAsked(), want)
	}
	if state.BranchWarning != "" {
		t.Errorf("BranchWarning = %q, want none", state.BranchWarning)
	}
}

func TestDestroySessionProving_UnprovenBranchIsKept(t *testing.T) {
	f := newProofFixture(t)
	f.commit(t)
	p := &fakeProver{live: "main", liveTip: f.base, kept: "branch kept: pull request #7 is open"}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted on the prover's no", f.branch)
	}
	if state.BranchWarning != "branch kept: pull request #7 is open" {
		t.Errorf("BranchWarning = %q, want the prover's text", state.BranchWarning)
	}
}

// pushedUnmerged gives the session branch an upstream that holds its tip, as
// a push leaves it, with no fetch or push run: the remote only maps the
// upstream to its remote-tracking ref.
func (f proofFixture) pushedUnmerged(t *testing.T) {
	t.Helper()
	mustGit(t, "-C", f.repoPath, "remote", "add", "origin", "https://example.invalid/acme/myrepo.git")
	mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/"+f.branch, "refs/heads/"+f.branch)
	mustGit(t, "-C", f.repoPath, "config", "branch."+f.branch+".remote", "origin")
	mustGit(t, "-C", f.repoPath, "config", "branch."+f.branch+".merge", "refs/heads/"+f.branch)
}

// A branch pushed but not merged, whose upstream holds its tip, is the case
// `git branch -d` deletes; without a proof it is kept.
func TestDestroySessionProving_PushedUnmergedBranchIsKept(t *testing.T) {
	f := newProofFixture(t)
	f.commit(t)
	f.pushedUnmerged(t)
	p := &fakeProver{live: "main", liveTip: f.base, kept: "branch kept: no pull request"}
	f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted: its upstream holding its tip isn't a merge", f.branch)
	}
}

// A default the live read names is no default when it is a session branch,
// the branch being deleted, a name git would read as an option or one with
// white space; a tip that isn't a full commit id is no tip. Each holds the
// branch's tip, so only the refusal keeps it.
func TestDestroySessionProving_NoSessionOrSelfDefaultIsProof(t *testing.T) {
	for _, tc := range []struct {
		name string
		live string // "self" is the branch itself
		tip  string // "" is the branch's tip
	}{
		{"a session branch", "session/x", ""},
		{"the branch itself", "self", ""},
		{"a leading dash", "-main", ""},
		{"white space", "ma in", ""},
		{"no name", "", ""},
		{"a tip that is a ref name", "main", "refs/heads/main"},
		{"a short tip", "main", "abc123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProofFixture(t)
			tip := f.commit(t)
			live := tc.live
			if live == "self" {
				live = f.branch
			}
			liveTip := tc.tip
			if liveTip == "" {
				liveTip = tip
			}
			p := &fakeProver{live: live, liveTip: liveTip, kept: "branch kept"}
			f.destroy(t, p)
			if !f.branchExists(t) {
				t.Errorf("branch %s was deleted with no proof", f.branch)
			}
			if len(p.provedAsked()) != 1 {
				t.Errorf("prover asked %v, want once", p.provedAsked())
			}
		})
	}
}

// movingProver proves the branch, then moves it to a new commit on top of
// the proven tip before the delete runs, as a commit landing between the
// proof and the delete would. The worktree is gone by then, so the commit is
// made in the repository.
type movingProver struct {
	fakeProver
	t *testing.T
}

func (p *movingProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	p.fakeProver.ProveBranch(ctx, repoPath, branch, tip)
	moved := mustGit(p.t, "-C", repoPath, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit-tree", tip+"^{tree}", "-p", tip, "-m", "moved")
	mustGit(p.t, "-C", repoPath, "update-ref", "refs/heads/"+branch, moved)
	return true, ""
}

// The delete names the tip the proof was about, so a branch that moved after
// the proof is kept, with a warning, and its new commit isn't lost.
func TestDestroySessionProving_ABranchThatMovedAfterTheProofIsKept(t *testing.T) {
	f := newProofFixture(t)
	f.commit(t)
	p := &movingProver{t: t}
	state, err := DestroySessionProving(context.Background(), f.root, f.sid, StdGitInvoker{}, DiscardingGitWorktreeRemover{Git: StdGitInvoker{}}, p)
	if err != nil {
		t.Fatalf("DestroySessionProving: %v", err)
	}
	if !f.branchExists(t) {
		t.Fatalf("branch %s was deleted after it moved past the proven tip", f.branch)
	}
	if state.BranchWarning == "" {
		t.Error("no warning for a delete that refused")
	}
}

// A proven branch that another worktree has checked out (here the main
// clone) is kept, with a warning naming where: deleting it would leave that
// checkout on a branch that no longer exists. git branch -d refuses the same.
func TestDestroySessionProving_ABranchCheckedOutElsewhereIsKept(t *testing.T) {
	f := newProofFixture(t)
	mustGit(t, "-C", f.worktreePath, "checkout", "--quiet", "--detach")
	mustGit(t, "-C", f.repoPath, "checkout", "--quiet", f.branch)
	p := &fakeProver{live: "main", liveTip: f.base, ok: true}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Fatalf("branch %s was deleted while the main clone has it checked out", f.branch)
	}
	if !strings.Contains(state.BranchWarning, "checked out") || !strings.Contains(state.BranchWarning, f.repoPath) {
		t.Errorf("BranchWarning = %q, want it to say the branch is checked out in %s", state.BranchWarning, f.repoPath)
	}
	if got := mustGit(t, "-C", f.repoPath, "symbolic-ref", "HEAD"); got != "refs/heads/"+f.branch {
		t.Errorf("main clone HEAD = %q, want it still on refs/heads/%s", got, f.branch)
	}
}

// DestroySession without force and with no prover never runs `git branch
// -d`, which deletes a branch whose upstream holds its tip and one merged
// into the clone's HEAD, neither of which shows the work reached the default
// branch. It keeps the branch, with a warning that names the forced delete a
// person can run.
func TestDestroySession_UnforcedWithNoProverKeepsTheBranch(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f proofFixture)
	}{
		{"pushed, not merged", func(t *testing.T, f proofFixture) {
			f.commit(t)
			f.pushedUnmerged(t)
		}},
		{"fresh, at the clone's HEAD", func(t *testing.T, f proofFixture) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProofFixture(t)
			tc.set(t, f)
			state, err := DestroySession(context.Background(), f.root, f.sid, false, StdGitInvoker{}, DiscardingGitWorktreeRemover{Git: StdGitInvoker{}})
			if err != nil {
				t.Fatalf("DestroySession: %v", err)
			}
			if !f.branchExists(t) {
				t.Fatalf("branch %s was deleted with no proof", f.branch)
			}
			if !strings.Contains(state.BranchWarning, "delete it by hand") {
				t.Errorf("BranchWarning = %q, want it to ask for a delete by hand", state.BranchWarning)
			}
			// The command is the caller's to print: the warning holds none,
			// and the state names the clone and branch it would take.
			if strings.Contains(state.BranchWarning, "branch -D") {
				t.Errorf("BranchWarning = %q holds a command", state.BranchWarning)
			}
			if h := state.BranchByHand; h == nil || h.RepoPath != f.repoPath || h.Branch != f.branch {
				t.Errorf("BranchByHand = %+v, want clone %s and branch %s", h, f.repoPath, f.branch)
			}
		})
	}
}

// hungProver blocks in both calls until released, ignoring its context, as
// a prover stuck on a network read that never returns would.
type hungProver struct {
	release chan struct{}
}

func (p *hungProver) LiveDefault(ctx context.Context, repoPath string) (string, string, string) {
	<-p.release
	return "", "", ""
}

func (p *hungProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	<-p.release
	return true, ""
}

// A prover that never returns can't hold the destroy past
// BranchProofDeadline: the branch is kept with a warning naming the
// deadline, and a yes the prover gives after it is dropped.
func TestDestroySessionProving_AHungProverKeepsWithinTheDeadline(t *testing.T) {
	prev := BranchProofDeadline
	BranchProofDeadline = 300 * time.Millisecond
	t.Cleanup(func() { BranchProofDeadline = prev })
	f := newProofFixture(t)
	p := &hungProver{release: make(chan struct{})}
	start := time.Now()
	state := f.destroy(t, p)
	took := time.Since(start)
	close(p.release)
	if !f.branchExists(t) {
		t.Fatalf("branch %s was deleted on a proof that never finished", f.branch)
	}
	if !strings.Contains(state.BranchWarning, "didn't finish within 300ms") {
		t.Errorf("BranchWarning = %q, want it to name the deadline", state.BranchWarning)
	}
	// The destroy's own git calls come on top of the deadline; two seconds
	// is far more than they take.
	if took > BranchProofDeadline+2*time.Second {
		t.Errorf("the destroy took %s with a %s proof deadline", took, BranchProofDeadline)
	}
	time.Sleep(50 * time.Millisecond)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted after the deadline, on the prover's late yes", f.branch)
	}
}
