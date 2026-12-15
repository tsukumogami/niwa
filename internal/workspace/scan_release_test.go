package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
)

// pushedThenDeleted makes branch in repoDir a branch that was pushed with an
// upstream and whose remote branch was then deleted, the shape a squash
// merge leaves, and returns its tip.
func pushedThenDeleted(t *testing.T, repoDir, branch string) string {
	t.Helper()
	gitRun(t, repoDir, "checkout", "-q", "-b", branch)
	if err := os.WriteFile(filepath.Join(repoDir, "work.txt"), []byte(branch+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "work.txt")
	gitRun(t, repoDir, "commit", "-q", "-m", "work")
	gitRun(t, repoDir, "push", "-q", "-u", "origin", branch)
	gitRun(t, repoDir, "push", "-q", "origin", "--delete", branch)
	out, err := exec.Command("git", "-C", repoDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestScanInstanceNamesAPushedBranchNotMatchedByContent(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	pushedThenDeleted(t, repoDir, "feature")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	var detail string
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Branch == "feature" {
				detail = l.Detail
			}
		}
	}
	if !strings.Contains(detail, "pushed but not matched by content") || !strings.Contains(detail, "niwa release add") {
		t.Fatalf("the loss for feature says %q, want the pushed-but-not-matched pointer", detail)
	}
}

func TestScanInstanceLetsAReleasedBranchGoOnlyAtItsCommit(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	tip := pushedThenDeleted(t, repoDir, "feature")
	item := release.Item{Repo: "myrepo", Kind: release.KindBranch, Name: "feature"}
	set := release.NewSet(release.Release{Item: item, Commit: tip, Proof: "https://github.com/o/r/pull/1", Checked: true})

	scan, err := ScanInstance(instanceDir, withPlainGit(), WithReleases(set))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if scan.HasLoss() {
		t.Fatalf("a released branch is still a loss: %+v", scan)
	}
	if len(scan.Repos) != 1 || len(scan.Repos[0].Released) != 1 || scan.Repos[0].Released[0].Item != item {
		t.Fatalf("Released = %+v, want the feature release", scan.Repos)
	}

	// A commit after the release makes the branch a loss again.
	if err := os.WriteFile(filepath.Join(repoDir, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "more.txt")
	gitRun(t, repoDir, "commit", "-q", "-m", "more")
	scan, err = ScanInstance(instanceDir, withPlainGit(), WithReleases(set))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if !scan.HasLoss() || len(scan.Repos[0].Released) != 0 {
		t.Fatalf("a branch moved past its release was let go: %+v", scan)
	}
}

func TestScanInstanceReleaseOfOneBranchKeepsAnother(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	tip := pushedThenDeleted(t, repoDir, "feature")
	gitRun(t, repoDir, "checkout", "-q", "-b", "other")
	if err := os.WriteFile(filepath.Join(repoDir, "other.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "other.txt")
	gitRun(t, repoDir, "commit", "-q", "-m", "other")
	set := release.NewSet(release.Release{Item: release.Item{Repo: "myrepo", Kind: release.KindBranch, Name: "feature"}, Commit: tip, Checked: true})

	scan, err := ScanInstance(instanceDir, withPlainGit(), WithReleases(set))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	other := false
	for _, l := range scan.Repos[0].Losses {
		if l.Branch == "other" {
			other = true
		}
		if l.Branch == "feature" {
			t.Errorf("the released branch is still a loss: %+v", l)
		}
	}
	if !other {
		t.Fatalf("the unreleased branch isn't a loss: %+v", scan)
	}
}

// detachedCommit commits once on a detached HEAD in treeDir, a commit no
// branch holds, and returns it.
func detachedCommit(t *testing.T, treeDir, file string) string {
	t.Helper()
	gitRun(t, treeDir, "checkout", "-q", "--detach")
	if err := os.WriteFile(filepath.Join(treeDir, file), []byte(file+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, treeDir, "add", file)
	gitRun(t, treeDir, "commit", "-q", "-m", "detached work")
	out, err := exec.Command("git", "-C", treeDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// TestScanInstanceLetsAReleasedDetachedHeadGoOnlyAtItsCommit: a detached
// HEAD whose commits no branch or remote holds is a loss, unless a detached
// release names its worktree (the repository's own path for the primary, the
// linked worktree's path inside the instance otherwise) at that HEAD. A
// release of another worktree, or a HEAD moved past the release, is a loss
// again.
func TestScanInstanceLetsAReleasedDetachedHeadGoOnlyAtItsCommit(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	wt := filepath.Join(instanceDir, "myrepo-wt")
	gitRun(t, repoDir, "worktree", "add", "-q", "--detach", wt)
	linked := detachedCommit(t, wt, "linked.txt")
	primary := detachedCommit(t, repoDir, "primary.txt")

	detachedLosses := func(scan InstanceScan) int {
		n := 0
		for _, r := range scan.Repos {
			for _, l := range r.Losses {
				if l.Kind == LossDetachedOrphan {
					n++
				}
			}
		}
		return n
	}
	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if detachedLosses(scan) != 2 {
		t.Fatalf("with no release the two detached HEADs aren't both losses: %+v", scan)
	}

	rel := func(name, commit string) release.Release {
		return release.Release{Item: release.Item{Repo: "myrepo", Kind: release.KindDetached, Name: name}, Commit: commit, Checked: true}
	}
	set := release.NewSet(rel("myrepo-wt", linked), rel("myrepo", primary))
	scan, err = ScanInstance(instanceDir, withPlainGit(), WithReleases(set))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if detachedLosses(scan) != 0 || len(scan.Repos) != 1 || len(scan.Repos[0].Released) != 2 {
		t.Fatalf("the released detached HEADs weren't let go: %+v", scan)
	}

	// Each release names its own worktree: swapped, neither applies.
	swapped := release.NewSet(rel("myrepo", linked), rel("myrepo-wt", primary))
	scan, err = ScanInstance(instanceDir, withPlainGit(), WithReleases(swapped))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if detachedLosses(scan) != 2 || len(scan.Repos[0].Released) != 0 {
		t.Fatalf("a release of one worktree let another go: %+v", scan)
	}

	// A commit after the release makes the linked worktree's HEAD a loss
	// again.
	detachedCommit(t, wt, "more.txt")
	scan, err = ScanInstance(instanceDir, withPlainGit(), WithReleases(set))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if detachedLosses(scan) != 1 || len(scan.Repos[0].Released) != 1 {
		t.Fatalf("a detached HEAD moved past its release was let go: %+v", scan)
	}
}

func TestDestroyKeepsTheInstanceWhenTheRemovalRecordFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := destroySetupWorkspace(t)
	dir := destroySetupInstance(t, root, "alpha")
	err := DestroyInstance(root, dir, WithRemovalRecord(func() error { return os.ErrPermission }))
	var unwritten *UnwrittenRemovalRecordError
	if !errors.As(err, &unwritten) {
		t.Fatalf("DestroyInstance = %v, want an unwritten removal record", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the instance is gone after a failed record write: %v", err)
	}

	wrote := false
	if err := DestroyInstance(root, dir, WithRemovalRecord(func() error { wrote = true; return nil })); err != nil {
		t.Fatalf("DestroyInstance: %v", err)
	}
	if !wrote {
		t.Fatal("the removal record wasn't written")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the instance survived a written record: %v", err)
	}
}
