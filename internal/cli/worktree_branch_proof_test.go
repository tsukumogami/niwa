package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
)

// stubProofForge answers the branch proof's GitHub calls from fixed values.
// No call reaches the network.
type stubProofForge struct {
	pulls   []github.PullByHead
	listErr error
	listed  [][4]string

	pull    release.PullInfo
	pullErr error
	// inHead is the compare answer for the tip against the pull request's
	// last head; the tip against the base always answers "ahead".
	inHead string
}

func (s *stubProofForge) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error) {
	s.listed = append(s.listed, [4]string{repoOwner, repo, headOwner, branch})
	return s.pulls, s.listErr
}

func (s *stubProofForge) Repo(ctx context.Context, owner, repo string) (release.RepoInfo, error) {
	return release.RepoInfo{DefaultBranch: "main"}, nil
}

func (s *stubProofForge) Pull(ctx context.Context, owner, repo string, n int) (release.PullInfo, error) {
	return s.pull, s.pullErr
}

func (s *stubProofForge) Compare(ctx context.Context, owner, repo, base, head string) (string, error) {
	if head == s.pull.HeadSHA {
		return s.inHead, nil
	}
	return "ahead", nil
}

const (
	proofTip    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	proofHead   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	proofBase   = "cccccccccccccccccccccccccccccccccccccccc"
	proofBranch = "session/abcd1234"
)

func mergedPull() release.PullInfo {
	return release.PullInfo{
		Merged: true, BaseRef: "main", BaseSHA: proofBase,
		BaseRepo: "acme/widget", BaseDefault: "main", HeadSHA: proofHead,
	}
}

func newTestProver(f *stubProofForge, token, cloneURL string, rs ...release.Release) *worktreeBranchProver {
	root := filepath.Join(string(filepath.Separator), "ws", "inst")
	return &worktreeBranchProver{
		instanceRoot: root,
		cloneURL:     cloneURL,
		releases:     release.NewSet(rs...),
		token:        func() string { return token },
		forge:        f,
	}
}

func proveTestBranch(p *worktreeBranchProver) (bool, string) {
	repoPath := filepath.Join(p.instanceRoot, "group", "widget")
	return p.ProveBranch(context.Background(), repoPath, proofBranch, proofTip)
}

// The branch is deleted on exactly one merged pull request into the default
// branch whose last head holds the tip, looked up in the clone's repository
// by a head qualified with that repository's owner.
func TestWorktreeBranchProver_MergedPullRequestProves(t *testing.T) {
	f := &stubProofForge{
		pulls:  []github.PullByHead{{Number: 7, State: "closed", MergedAt: "2026-12-01T00:00:00Z", HeadSHA: proofHead}},
		pull:   mergedPull(),
		inHead: "ahead",
	}
	ok, kept := proveTestBranch(newTestProver(f, "token", "https://github.com/acme/widget.git"))
	if !ok {
		t.Fatalf("ProveBranch kept the branch: %s", kept)
	}
	if want := [4]string{"acme", "widget", "acme", proofBranch}; len(f.listed) != 1 || f.listed[0] != want {
		t.Errorf("listed %v, want one lookup %v", f.listed, want)
	}
	// The tip equal to the head proves it too.
	f.inHead = "identical"
	if ok, kept := proveTestBranch(newTestProver(f, "token", "https://github.com/acme/widget.git")); !ok {
		t.Errorf("a tip equal to the head kept the branch: %s", kept)
	}
}

// A release recorded for the branch at this commit is enough, with no
// query.
func TestWorktreeBranchProver_RecordedReleaseProves(t *testing.T) {
	f := &stubProofForge{listErr: errors.New("must not be called")}
	rel := release.Release{
		Item:       release.Item{Repo: "group/widget", Kind: release.KindBranch, Name: proofBranch},
		Commit:     proofTip,
		Proof:      "https://github.com/acme/widget/pull/7",
		Checked:    true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{"test"}},
		ReleasedAt: time.Now(),
	}
	home, root := t.TempDir(), t.TempDir()
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	p := newTestProver(f, "", "", rel)
	p.root = root
	ok, kept := proveTestBranch(p)
	if !ok {
		t.Fatalf("a recorded release kept the branch: %s", kept)
	}
	if len(f.listed) != 0 {
		t.Errorf("asked GitHub %v with a recorded release", f.listed)
	}
	// As in every removal a release lets an item go in, the removal record
	// is written before the branch is deleted.
	recs, err := release.Removals(home, root, time.Now().Add(time.Minute), "inst")
	if err != nil || len(recs) != 1 || len(recs[0].Released) != 1 || recs[0].Released[0].Item.Name != proofBranch {
		t.Errorf("removal records %+v (%v); want one naming %s", recs, err, proofBranch)
	}
	// The record stays while the branch can't be shown to be where it was,
	// and is taken back once it is.
	p.instanceRoot = t.TempDir()
	p.takeBack(&strings.Builder{})
	if recs, _ := release.Removals(home, root, time.Now().Add(time.Minute), "inst"); len(recs) != 1 {
		t.Errorf("removal records %+v after taking back the one of a branch that is gone; want it kept", recs)
	}
	repo := filepath.Join(p.instanceRoot, "group", "widget")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	ref := filepath.Join(repo, ".git", "refs", "heads", filepath.FromSlash(proofBranch))
	if err := os.MkdirAll(filepath.Dir(ref), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ref, []byte(proofTip+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.takeBack(&strings.Builder{})
	if recs, _ := release.Removals(home, root, time.Now().Add(time.Minute), "inst"); len(recs) != 0 {
		t.Errorf("takeBack left removal records %+v", recs)
	}
	// A release pinned to another commit doesn't apply.
	rel.Commit = proofHead
	if ok, _ := proveTestBranch(newTestProver(f, "", "", rel)); ok {
		t.Error("a release for another commit deleted the branch")
	}
}

func TestWorktreeBranchProver_KeepCases(t *testing.T) {
	merged := github.PullByHead{Number: 7, State: "closed", MergedAt: "2026-12-01T00:00:00Z", HeadSHA: proofHead}
	cases := []struct {
		name     string
		forge    *stubProofForge
		token    string
		clone    string
		want     string // in the kept text
		pr       string // the --pr value the command names; a placeholder is a plain word, not <number>, which a shell reads as redirects
		noLookup bool
	}{
		{name: "clone not on GitHub", forge: &stubProofForge{}, token: "t", clone: "https://git.example.org/acme/widget.git", want: "github.com", pr: "NUMBER", noLookup: true},
		{name: "no clone URL", forge: &stubProofForge{}, token: "t", clone: "", want: "github.com", pr: "NUMBER", noLookup: true},
		{name: "no GitHub login", forge: &stubProofForge{}, token: "", clone: "https://github.com/acme/widget.git", want: "GitHub login", pr: "NUMBER", noLookup: true},
		{name: "lookup fails", forge: &stubProofForge{listErr: errors.New("dial tcp: no route to host")}, token: "t", clone: "https://github.com/acme/widget.git", want: "no route to host", pr: "NUMBER"},
		{name: "no pull request", forge: &stubProofForge{}, token: "t", clone: "https://github.com/acme/widget.git", want: "no pull request", pr: "NUMBER"},
		{name: "several pull requests", forge: &stubProofForge{pulls: []github.PullByHead{merged, {Number: 9, State: "closed", MergedAt: "2026-12-02T00:00:00Z"}}}, token: "t", clone: "https://github.com/acme/widget.git", want: "2 pull requests", pr: "NUMBER"},
		{name: "open", forge: &stubProofForge{pulls: []github.PullByHead{{Number: 7, State: "open"}}}, token: "t", clone: "https://github.com/acme/widget.git", want: "open", pr: "7"},
		{name: "closed unmerged", forge: &stubProofForge{pulls: []github.PullByHead{{Number: 7, State: "closed"}}}, token: "t", clone: "https://github.com/acme/widget.git", want: "closed without merging", pr: "7"},
		{name: "tip has commits the head doesn't", forge: &stubProofForge{pulls: []github.PullByHead{merged}, pull: mergedPull(), inHead: "diverged"}, token: "t", clone: "https://github.com/acme/widget.git", want: "isn't in the history", pr: "7"},
		{name: "merged into another branch", forge: &stubProofForge{pulls: []github.PullByHead{merged}, pull: func() release.PullInfo { p := mergedPull(); p.BaseRef = "dev"; return p }(), inHead: "ahead"}, token: "t", clone: "https://github.com/acme/widget.git", want: "not the default branch", pr: "7"},
		{name: "pull request read fails", forge: &stubProofForge{pulls: []github.PullByHead{merged}, pullErr: &release.StatusError{Code: 502}}, token: "t", clone: "https://github.com/acme/widget.git", want: "failed", pr: "7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newTestProver(c.forge, c.token, c.clone)
			ok, kept := proveTestBranch(p)
			if ok {
				t.Fatal("ProveBranch deleted the branch")
			}
			if !strings.Contains(kept, c.want) {
				t.Errorf("kept text %q doesn't say %q", kept, c.want)
			}
			// The command follows the kept text, from keptHint, and isn't in
			// it: cleaning the kept text must never change the command.
			cmd := "niwa release add --repo group/widget --branch " + proofBranch + " --pr " + c.pr + " -- inst"
			if strings.Contains(kept, "niwa release add") {
				t.Errorf("kept text %q holds the release command", kept)
			}
			if hint := p.keptHint(kept); hint != "; to release it: "+cmd {
				t.Errorf("keptHint = %q, want it to name %s", hint, cmd)
			}
			if !strings.Contains(kept, "outside the workspace's instances") {
				t.Errorf("kept text %q doesn't say where to run it", kept)
			}
			if strings.Contains(kept, "branch -D") {
				t.Errorf("kept text %q names git branch -D", kept)
			}
			if c.noLookup && len(c.forge.listed) != 0 {
				t.Errorf("asked GitHub %v", c.forge.listed)
			}
		})
	}
}

// destroyWithProofForge runs `niwa worktree destroy` without --force on a
// session whose branch has one commit of its own, in a workspace whose
// configuration puts the repository on github.com, with GitHub answered by f.
// It returns the fixture, the session, stdout and stderr.
func destroyWithProofForge(t *testing.T, f *stubProofForge) (*createFlowFixture, string, string, string) {
	t.Helper()
	fx := newCreateFlowFixture(t)
	wsTOML := "[workspace]\nname = \"testws\"\n\n[repos." + fx.repo + "]\nurl = \"https://github.com/acme/" + fx.repo + ".git\"\n\n[repos." + fx.repo + ".claude]\nenabled = false\n"
	if err := os.WriteFile(filepath.Join(fx.root, ".niwa", "workspace.toml"), []byte(wsTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	st := createViaHook(t, fx, "branch-proof")
	commit := exec.Command("git", "-C", st.WorktreePath, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "work")
	commit.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	t.Setenv("GITHUB_TOKEN", "test-token")
	prev := worktreeProofForge
	worktreeProofForge = func(token func() string) branchProofForge { return f }
	t.Cleanup(func() { worktreeProofForge = prev })

	sessionDestroyForce = false
	cmd, out, errb := newCallerCmd()
	if err := destroyOneWorktree(cmd, fx.root, st.SessionID); err != nil {
		t.Fatalf("destroyOneWorktree = %v\nstderr:\n%s", err, errb.String())
	}
	if want := "session: destroyed " + st.SessionID; !strings.Contains(out.String(), want) {
		t.Errorf("stdout %q; want %q", out.String(), want)
	}
	return fx, st.EffectiveBranchName(), out.String(), errb.String()
}

func branchInRepo(t *testing.T, repoPath, branch string) bool {
	t.Helper()
	return exec.Command("git", "-C", repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func TestWorktreeDestroy_DeletesABranchAMergedPullRequestHolds(t *testing.T) {
	f := &stubProofForge{
		pulls:  []github.PullByHead{{Number: 7, State: "closed", MergedAt: "2026-12-01T00:00:00Z", HeadSHA: proofHead}},
		pull:   func() release.PullInfo { p := mergedPull(); p.BaseRepo = "acme/myrepo"; return p }(),
		inHead: "ahead",
	}
	fx, branch, _, stderr := destroyWithProofForge(t, f)
	if branchInRepo(t, fx.repoPath, branch) {
		t.Errorf("branch %s was kept; a merged pull request holds its tip\nstderr:\n%s", branch, stderr)
	}
	if want := [4]string{"acme", fx.repo, "acme", branch}; len(f.listed) != 1 || f.listed[0] != want {
		t.Errorf("listed %v, want one lookup %v", f.listed, want)
	}
}

func TestWorktreeDestroy_KeepsABranchNoPullRequestHolds(t *testing.T) {
	fx, branch, _, stderr := destroyWithProofForge(t, &stubProofForge{})
	if !branchInRepo(t, fx.repoPath, branch) {
		t.Fatalf("branch %s was deleted with no pull request", branch)
	}
	for _, want := range []string{"warning:", "no pull request", "to release it: niwa release add --repo ", "--branch " + branch, "outside the workspace's instances"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q doesn't say %q", stderr, want)
		}
	}
}

// The by-session form of `niwa worktree destroy` proves the branch too: a
// tip nothing holds stays with the release add text. (The live default's
// proof is in worktree_branch_live_test.go.)
func TestWorktreeDestroyBySession_KeepsABranchNothingHoldsNamingReleaseAdd(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	st := f.worktree(t, "unmerged")
	passGit(t, st.WorktreePath, "commit", "-q", "--allow-empty", "-m", "work")

	_, stderr, err := f.destroy(t, "worktree", verdictMappingID)
	if err != nil {
		t.Fatalf("destroy = %v\nstderr:\n%s", err, stderr)
	}
	if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
		t.Fatalf("branch %s was deleted though nothing holds its tip", st.EffectiveBranchName())
	}
	for _, want := range []string{"was not deleted", "to release it: niwa release add --repo ", "--branch " + st.EffectiveBranchName(), "outside the workspace's instances"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q doesn't say %q", stderr, want)
		}
	}
}
