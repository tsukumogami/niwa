package removal

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
)

// squashMerged gives the held fixture's clone a branch that was pushed with
// one commit, then rewritten on the remote by a second commit to the same
// line, squash-merged into main and deleted: no proof remote holds its tip
// by ancestry, and merge-tree can't match it by content. The clone is left
// on main, behind the remote's main. It returns the branch's tip.
func squashMerged(t *testing.T, h heldFixture, branch string) string {
	t.Helper()
	gitRun(t, h.clone, "checkout", "-q", "-b", branch)
	tip := commitFile(t, h.clone, "squashed.txt", "first version\n", "first version")
	gitRun(t, h.clone, "push", "-q", "-u", "origin", branch)
	gitRun(t, h.clone, "checkout", "-q", "main")

	gitRun(t, h.other, "fetch", "-q", "origin")
	gitRun(t, h.other, "checkout", "-q", "-b", branch, "origin/"+branch)
	head := commitFile(t, h.other, "squashed.txt", "second version\n", "second version")
	gitRun(t, h.other, "checkout", "-q", "main")
	gitRun(t, h.other, "merge", "-q", "--squash", head)
	gitRun(t, h.other, "commit", "-q", "-m", "squashed")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	gitRun(t, h.other, "push", "-q", "origin", "--delete", branch)
	return tip
}

func releaseOf(repo, branch, commit string) release.Release {
	return release.Release{
		Item:       release.Item{Repo: repo, Kind: release.KindBranch, Name: branch},
		Commit:     commit,
		Proof:      "https://github.com/o/app/pull/7",
		Checked:    true,
		ReleasedBy: release.Attribution{Kind: release.AttributionUnknown, Evidence: []string{}},
		ReleasedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestReleaseSquashMergedBranchIsKeptAndNamedAsPushed(t *testing.T) {
	h := newHeldFixture(t)
	squashMerged(t, h, "feature")
	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	keepWith(t, v, "tools/app: ", "pushed but not matched by content", "branch feature", "niwa release add")
	keepWith(t, v, "commits the clone URL does not show", "branch feature")
	noKeepWith(t, v, "isn't pushed")
	if len(v.Released) != 0 {
		t.Errorf("released %+v with no release", v.Released)
	}
}

func TestReleaseLetsTheSquashMergedBranchGo(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	u := h.unit()
	u.Releases = release.NewSet(releaseOf("tools/app", "feature", tip))
	v := Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the released branch let go", v.Kind, v.Checks)
	}
	if len(v.Released) != 1 || v.Released[0].Item.Name != "feature" || v.Released[0].Commit != tip {
		t.Fatalf("released %+v, want branch feature at %s", v.Released, tip)
	}
}

func TestReleaseOfAnotherCommitOrRepositoryDoesNotApply(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	for name, r := range map[string]release.Release{
		"another repository": releaseOf("tools/other", "feature", tip),
		"another branch":     releaseOf("tools/app", "other", tip),
	} {
		u := h.unit()
		u.Releases = release.NewSet(r)
		v := Evaluate(context.Background(), u, h.policy(t))
		if v.Kind != Keep || len(v.Released) != 0 {
			t.Errorf("%s: verdict %s, released %+v; want kept", name, v.Kind, v.Released)
		}
	}

	// The released branch moves to a new commit: it is judged again.
	u := h.unit()
	u.Releases = release.NewSet(releaseOf("tools/app", "feature", tip))
	gitRun(t, h.clone, "checkout", "-q", "feature")
	commitFile(t, h.clone, "later.txt", "later\n", "later work")
	gitRun(t, h.clone, "checkout", "-q", "main")
	v := Evaluate(context.Background(), u, h.policy(t))
	keepWith(t, v, "pushed but not matched by content", "branch feature")
	if len(v.Released) != 0 {
		t.Errorf("released %+v after the branch moved", v.Released)
	}
}

func TestReleaseBranchWithNoUpstreamReadsIsNotPushed(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	gitRun(t, h.clone, "checkout", "-q", "-b", "local")
	commitFile(t, h.clone, "local.txt", "l\n", "local work")
	gitRun(t, h.clone, "checkout", "-q", "main")
	u := h.unit()
	u.Releases = release.NewSet(releaseOf("tools/app", "feature", tip))
	v := Evaluate(context.Background(), u, h.policy(t))
	keepWith(t, v, "commits the clone URL does not show", "branch local (isn't pushed)")
	noKeepWith(t, v, "pushed but not matched by content")
	if len(v.Released) != 1 {
		t.Errorf("released %+v; want branch feature listed beside the keep", v.Released)
	}
}

func TestReleaseCoversABranchCheckedOutInALinkedWorktreeOnce(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	gitRun(t, h.clone, "worktree", "add", "-q", filepath.Join(h.instance, "wt"), "feature")
	u := h.unit()
	u.Releases = release.NewSet(releaseOf("tools/app", "feature", tip))
	v := Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the released branch and the worktree's HEAD on it let go", v.Kind, v.Checks)
	}
	if len(v.Released) != 1 {
		t.Errorf("released %+v; want branch feature once", v.Released)
	}

	// The clone's own HEAD on the released branch is let go with it.
	gitRun(t, filepath.Join(h.instance, "wt"), "checkout", "-q", "--detach")
	gitRun(t, h.clone, "checkout", "-q", "feature")
	v = Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want HEAD on the released branch let go", v.Kind, v.Checks)
	}
}

func TestReleaseNeedsAProofRemoteThatAnswered(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	u := h.unit()
	u.Releases = release.NewSet(releaseOf("tools/app", "feature", tip))
	p := h.policy(t)
	p.CloneURL = func(string) (string, bool) { return "file:///nonexistent/remote.git", true }
	p.CloneURLs = []string{"file:///nonexistent/remote.git"}
	v := Evaluate(context.Background(), u, p)
	if v.Kind != Keep || len(v.Released) != 0 {
		t.Fatalf("verdict %s, released %+v; want an unreachable clone URL to keep", v.Kind, v.Released)
	}
}
