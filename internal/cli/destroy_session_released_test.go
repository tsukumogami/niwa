package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
)

// The by-session form of `niwa worktree destroy` (an agent session's id or
// handle, every active worktree of the instance it backs) says which release
// let a branch go, as the gone-worktree route does: the release stays in the
// store, so the line is the only place the destroy shows it used one.
func TestWorktreeDestroyBySession_SaysWhichReleaseLetTheBranchGo(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	putFile(t, filepath.Join(f.root, ".niwa", "instance.json"), `{"instance_name":"inst","created":"`+created.Format(time.RFC3339)+`"}`)
	st := f.worktree(t, "released")
	passGit(t, st.WorktreePath, "commit", "-q", "--allow-empty", "-m", "work")
	tip := strings.TrimSpace(passGitOut(t, st.WorktreePath, "rev-parse", "HEAD"))
	branch := st.EffectiveBranchName()
	const proof = "https://github.com/acme/myrepo/pull/7"
	if err := release.Put(enginebase.HomeDir(), f.ws, "inst", created, release.Release{
		Item: release.Item{Repo: "public/myrepo", Kind: release.KindBranch, Name: branch}, Commit: tip,
		Proof: proof, Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{"test"}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}

	_, stderr, err := f.destroy(t, "worktree", verdictMappingID)
	if err != nil {
		t.Fatalf("destroy = %v\nstderr:\n%s", err, stderr)
	}
	if branchInRepo(t, f.repoPath, branch) {
		t.Fatalf("branch %s was kept though a release holds its tip\nstderr:\n%s", branch, stderr)
	}
	if want := "released branch " + branch + " in public/myrepo at " + tip + " on " + proof; !strings.Contains(stderr, want) {
		t.Errorf("stderr %q doesn't say %q", stderr, want)
	}
}

// A branch the release proved but git then kept (here it is checked out in
// the main clone, so git branch -D refuses it) gets no released line: the
// destroy takes the proof back, and the release let nothing go.
func TestWorktreeDestroyBySession_KeptBranchSaysNoRelease(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	putFile(t, filepath.Join(f.root, ".niwa", "instance.json"), `{"instance_name":"inst","created":"`+created.Format(time.RFC3339)+`"}`)
	st := f.worktree(t, "kept")
	passGit(t, st.WorktreePath, "commit", "-q", "--allow-empty", "-m", "work")
	tip := strings.TrimSpace(passGitOut(t, st.WorktreePath, "rev-parse", "HEAD"))
	branch := st.EffectiveBranchName()
	if err := release.Put(enginebase.HomeDir(), f.ws, "inst", created, release.Release{
		Item: release.Item{Repo: "public/myrepo", Kind: release.KindBranch, Name: branch}, Commit: tip,
		Proof: "https://github.com/acme/myrepo/pull/7", Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{"test"}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	passGit(t, f.repoPath, "checkout", "-q", "--ignore-other-worktrees", branch)

	_, stderr, _ := f.destroy(t, "worktree", verdictMappingID)
	if !branchInRepo(t, f.repoPath, branch) {
		t.Fatalf("branch %s was deleted though the main clone has it checked out\nstderr:\n%s", branch, stderr)
	}
	if !strings.Contains(stderr, "was not deleted") {
		t.Fatalf("stderr doesn't warn that the branch was kept:\n%s", stderr)
	}
	if strings.Contains(stderr, "released branch") {
		t.Errorf("stderr names a release for a kept branch:\n%s", stderr)
	}
}
