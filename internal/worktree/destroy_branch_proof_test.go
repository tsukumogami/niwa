package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeProver answers DestroySessionProving's proof question from fixed
// values and records what it was asked.
type fakeProver struct {
	recorded string
	ok       bool
	kept     string
	asked    []string // "<branch>@<tip>"
}

func (p *fakeProver) RecordedDefaultBranch() string { return p.recorded }

func (p *fakeProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	p.asked = append(p.asked, branch+"@"+tip)
	return p.ok, p.kept
}

// proofFixture is a repository with a remote-tracking default branch and an
// active session whose worktree is on a fresh branch.
type proofFixture struct {
	root, repoPath, sid, worktreePath, branch string
}

func mustGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCmd("git", args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

// newProofFixture makes the repository with refs/remotes/origin/main at
// main's commit and, when originHead is set, refs/remotes/origin/HEAD
// pointing at it, as a clone has them.
func newProofFixture(t *testing.T, originHead bool) proofFixture {
	t.Helper()
	if _, err := runCmd("git", "--version"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	repoPath := filepath.Join(root, "group", "myrepo")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "-C", repoPath, "init", "-b", "main")
	mustGit(t, "-C", repoPath, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "init")
	mustGit(t, "-C", repoPath, "update-ref", "refs/remotes/origin/main", "refs/heads/main")
	if originHead {
		mustGit(t, "-C", repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	}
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
	return proofFixture{root: root, repoPath: repoPath, sid: sid, worktreePath: worktreePath, branch: branch}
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

func (f proofFixture) destroy(t *testing.T, p *fakeProver) SessionLifecycleState {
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

// A branch with no commits of its own, whose tip is in origin's default
// branch, is deleted without asking the prover: deleting it loses nothing.
func TestDestroySessionProving_TipInOriginDefaultIsDeleted(t *testing.T) {
	f := newProofFixture(t, true)
	p := &fakeProver{recorded: "main", kept: "should not be asked"}
	state := f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept; its tip is in refs/remotes/origin/main", f.branch)
	}
	if len(p.asked) != 0 {
		t.Errorf("prover asked %v; the local ref shows the tip is merged", p.asked)
	}
	if state.BranchWarning != "" {
		t.Errorf("BranchWarning = %q, want none", state.BranchWarning)
	}
}

// With no refs/remotes/origin/HEAD, the recorded default branch names the
// ref the tip is checked against.
func TestDestroySessionProving_RecordedDefaultNamesTheRef(t *testing.T) {
	f := newProofFixture(t, false)
	p := &fakeProver{recorded: "main", kept: "should not be asked"}
	f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept; the recorded default main's remote-tracking ref holds its tip", f.branch)
	}
	if len(p.asked) != 0 {
		t.Errorf("prover asked %v", p.asked)
	}
}

// With neither origin/HEAD nor a recorded default, the local check shows
// nothing, so the prover decides; a no keeps the branch.
func TestDestroySessionProving_NoDefaultAsksTheProver(t *testing.T) {
	f := newProofFixture(t, false)
	p := &fakeProver{kept: "branch kept: no proof"}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted with no default branch and no proof", f.branch)
	}
	if len(p.asked) != 1 {
		t.Errorf("prover asked %v, want once", p.asked)
	}
	if state.BranchWarning != "branch kept: no proof" {
		t.Errorf("BranchWarning = %q, want the prover's text", state.BranchWarning)
	}
}

// A branch with its own commits is deleted only on the prover's yes, and the
// prover is asked about the branch's tip.
func TestDestroySessionProving_ProvenBranchIsDeleted(t *testing.T) {
	f := newProofFixture(t, true)
	tip := f.commit(t)
	p := &fakeProver{ok: true}
	state := f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept after the prover's yes", f.branch)
	}
	if want := f.branch + "@" + tip; len(p.asked) != 1 || p.asked[0] != want {
		t.Errorf("prover asked %v, want [%s]", p.asked, want)
	}
	if state.BranchWarning != "" {
		t.Errorf("BranchWarning = %q, want none", state.BranchWarning)
	}
}

func TestDestroySessionProving_UnprovenBranchIsKept(t *testing.T) {
	f := newProofFixture(t, true)
	f.commit(t)
	p := &fakeProver{kept: "branch kept: pull request #7 is open"}
	state := f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted on the prover's no", f.branch)
	}
	if state.BranchWarning != "branch kept: pull request #7 is open" {
		t.Errorf("BranchWarning = %q, want the prover's text", state.BranchWarning)
	}
}

// A branch pushed but not merged, whose upstream holds its tip, is the case
// `git branch -d` deletes; without a proof it is kept.
func TestDestroySessionProving_PushedUnmergedBranchIsKept(t *testing.T) {
	f := newProofFixture(t, true)
	f.commit(t)
	// No fetch or push runs: the remote only maps the upstream to its
	// remote-tracking ref.
	mustGit(t, "-C", f.repoPath, "remote", "add", "origin", "https://example.invalid/acme/myrepo.git")
	mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/"+f.branch, "refs/heads/"+f.branch)
	mustGit(t, "-C", f.repoPath, "config", "branch."+f.branch+".remote", "origin")
	mustGit(t, "-C", f.repoPath, "config", "branch."+f.branch+".merge", "refs/heads/"+f.branch)
	p := &fakeProver{kept: "branch kept: no pull request"}
	f.destroy(t, p)
	if !f.branchExists(t) {
		t.Errorf("branch %s was deleted: its upstream holding its tip isn't a merge", f.branch)
	}
}

// refs/remotes/origin/HEAD or the default branch's ref pointing back at the
// branch itself shows nothing: deleting the branch would leave its commits
// reachable from no ref.
func TestDestroySessionProving_SymbolicRefToTheBranchIsNoProof(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(f proofFixture)
	}{
		{"origin HEAD names the branch", func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/heads/"+f.branch)
		}},
		{"origin main is a symbolic ref to the branch", func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "-d", "refs/remotes/origin/main")
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/main", "refs/heads/"+f.branch)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProofFixture(t, true)
			f.commit(t)
			tc.set(f)
			p := &fakeProver{kept: "branch kept"}
			f.destroy(t, p)
			if !f.branchExists(t) {
				t.Errorf("branch %s was deleted on a symbolic ref back to itself", f.branch)
			}
			if len(p.asked) != 1 {
				t.Errorf("prover asked %v, want once", p.asked)
			}
		})
	}
}

// A session branch, or the branch being deleted, is never the default, and
// a recorded default is the default: refs/remotes/origin/HEAD naming another
// branch shows nothing. With no recorded default, origin/HEAD names it, but
// never as the branch's own remote-tracking ref, a session branch or a ref
// that isn't there.
func TestDestroySessionProving_NoSessionOrSelfDefaultIsProof(t *testing.T) {
	for _, tc := range []struct {
		name     string
		recorded string // "" for none; self records the branch itself
		self     bool
		set      func(f proofFixture)
	}{
		{"origin HEAD names the branch's own tracking ref", "", false, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/"+f.branch, "refs/heads/"+f.branch)
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+f.branch)
		}},
		{"origin HEAD names a session branch", "", false, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/session/x", "refs/heads/"+f.branch)
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/session/x")
		}},
		{"origin HEAD names a missing ref", "", false, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/main", "refs/heads/"+f.branch)
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")
		}},
		{"origin HEAD names another branch than the recorded default", "main", false, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/main", "refs/heads/"+f.branch)
			mustGit(t, "-C", f.repoPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/feature")
		}},
		{"the recorded default is a session branch", "session/other", false, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/session/other", "refs/heads/"+f.branch)
		}},
		{"the recorded default is the branch itself", "", true, func(f proofFixture) {
			mustGit(t, "-C", f.repoPath, "update-ref", "refs/remotes/origin/"+f.branch, "refs/heads/"+f.branch)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProofFixture(t, false)
			f.commit(t)
			tc.set(f)
			recorded := tc.recorded
			if tc.self {
				recorded = f.branch
			}
			p := &fakeProver{recorded: recorded, kept: "branch kept"}
			f.destroy(t, p)
			if !f.branchExists(t) {
				t.Errorf("branch %s was deleted with no proof", f.branch)
			}
			if len(p.asked) != 1 {
				t.Errorf("prover asked %v, want once", p.asked)
			}
		})
	}
}

// With no recorded default, origin/HEAD naming origin's main names the
// default: a branch whose tip refs/remotes/origin/main holds is deleted
// without asking the prover, since that ref still holds its commits.
func TestDestroySessionProving_OriginHeadNamesTheDefaultWhenNoneIsRecorded(t *testing.T) {
	f := newProofFixture(t, true)
	p := &fakeProver{kept: "should not be asked"}
	f.destroy(t, p)
	if f.branchExists(t) {
		t.Errorf("branch %s was kept; origin/HEAD names origin/main, which holds its tip", f.branch)
	}
	if len(p.asked) != 0 {
		t.Errorf("prover asked %v", p.asked)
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
	f := newProofFixture(t, false)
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
	f := newProofFixture(t, true)
	mustGit(t, "-C", f.worktreePath, "checkout", "--quiet", "--detach")
	mustGit(t, "-C", f.repoPath, "checkout", "--quiet", f.branch)
	p := &fakeProver{recorded: "main", ok: true}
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
