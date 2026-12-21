package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if err := release.Put(userHomeDir(), f.ws, "inst", created, release.Release{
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
