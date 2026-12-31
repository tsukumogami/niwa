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

func TestReleaseBranchAheadOfLiveUpstream(t *testing.T) {
	h := newHeldFixture(t)
	// The local branch and its upstream need not have the same name.
	gitRun(t, h.clone, "checkout", "-q", "-b", "work", "--track", "origin/main")
	commitFile(t, h.clone, "local.txt", "local\n", "local work")

	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	keepWith(t, v, "commits the clone URL does not show", "branch work")
	noKeepWith(t, v, "pushed but not matched by content")
	noKeepWith(t, v, "niwa release add")
	keepWith(t, v, "branch work", "push the branch")

	// The clone still has the old origin/main. Once the live branch
	// diverges, the merged-pull-request advice should appear again.
	commitFile(t, h.other, "other.txt", "remote\n", "remote work")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	v = Evaluate(context.Background(), h.unit(), h.policy(t))
	keepWith(t, v, "pushed but not matched by content", "branch work", "niwa release add")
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

func detachedReleaseOf(repo, worktree, commit string) release.Release {
	r := releaseOf(repo, worktree, commit)
	r.Item.Kind = release.KindDetached
	return r
}

// TestReleaseLetsADetachedHeadGoByItsWorktree: a squash-merged commit only a
// linked worktree's detached HEAD holds is kept with no release, and let go
// by a detached release naming that worktree's path inside the instance at
// that commit. A release naming another worktree, or the branch of the same
// name, doesn't apply, and neither does one once HEAD moves. The primary
// clone's detached HEAD is named by the repository's own path.
func TestReleaseLetsADetachedHeadGoByItsWorktree(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	wt := filepath.Join(h.instance, "wt")
	gitRun(t, h.clone, "worktree", "add", "-q", "--detach", wt, tip)
	gitRun(t, h.clone, "branch", "-q", "-D", "feature")
	// The remote branch is gone too; a stale remote-tracking ref would be an
	// item of its own, which a detached release doesn't name.
	gitRun(t, h.clone, "fetch", "-q", "--prune", "origin")

	v := Evaluate(context.Background(), h.unit(), h.policy(t))
	if v.Kind != Keep || len(v.Released) != 0 {
		t.Fatalf("verdict %s, released %+v; want the detached HEAD kept with no release", v.Kind, v.Released)
	}

	for name, r := range map[string]release.Release{
		"another worktree":    detachedReleaseOf("tools/app", "tools/app", tip),
		"the branch kind":     releaseOf("tools/app", "wt", tip),
		"another repository":  detachedReleaseOf("tools/other", "wt", tip),
		"another commit":      detachedReleaseOf("tools/app", "wt", "0123456789012345678901234567890123456789"),
		"an absolute path":    detachedReleaseOf("tools/app", wt, tip),
		"an unclean spelling": detachedReleaseOf("tools/app", "./wt", tip),
	} {
		u := h.unit()
		u.Releases = release.NewSet(r)
		v := Evaluate(context.Background(), u, h.policy(t))
		if v.Kind != Keep || len(v.Released) != 0 {
			t.Errorf("%s: verdict %s, released %+v; want kept", name, v.Kind, v.Released)
		}
	}

	u := h.unit()
	u.Releases = release.NewSet(detachedReleaseOf("tools/app", "wt", tip))
	v = Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the released detached HEAD let go", v.Kind, v.Checks)
	}
	if len(v.Released) != 1 || v.Released[0].Item.Kind != release.KindDetached || v.Released[0].Item.Name != "wt" || v.Released[0].Commit != tip {
		t.Fatalf("released %+v, want the detached HEAD of wt at %s", v.Released, tip)
	}

	// The primary clone, detached at the same commit, is named tools/app.
	gitRun(t, h.clone, "checkout", "-q", "--detach", tip)
	gitRun(t, wt, "checkout", "-q", "--detach", "main")
	u.Releases = release.NewSet(detachedReleaseOf("tools/app", "tools/app", tip))
	v = Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap || len(v.Released) != 1 || v.Released[0].Item.Name != "tools/app" {
		t.Fatalf("verdict %s, released %+v; want the primary's detached HEAD let go", v.Kind, v.Released)
	}

	// HEAD moves past the release: it is judged again.
	commitFile(t, h.clone, "later.txt", "later\n", "later work")
	v = Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Keep || len(v.Released) != 0 {
		t.Fatalf("verdict %s, released %+v; want a moved HEAD kept", v.Kind, v.Released)
	}
}

// TestADetachedReleaseLetsGoOnlyTheWorktreeItNames: two linked worktrees
// detached at the same squash-merged commit, one of them released. The
// other worktree's HEAD still keeps the unit; releasing it too lets both go.
func TestADetachedReleaseLetsGoOnlyTheWorktreeItNames(t *testing.T) {
	h := newHeldFixture(t)
	tip := squashMerged(t, h, "feature")
	for _, name := range []string{"wt", "wt2"} {
		gitRun(t, h.clone, "worktree", "add", "-q", "--detach", filepath.Join(h.instance, name), tip)
	}
	gitRun(t, h.clone, "branch", "-q", "-D", "feature")
	gitRun(t, h.clone, "fetch", "-q", "--prune", "origin")

	u := h.unit()
	u.Releases = release.NewSet(detachedReleaseOf("tools/app", "wt", tip))
	v := Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Keep {
		t.Fatalf("verdict %s, released %+v; want wt2's HEAD at the same commit to keep the unit", v.Kind, v.Released)
	}
	keepWith(t, v, "wt2")
	if len(v.Released) != 1 || v.Released[0].Item.Name != "wt" {
		t.Fatalf("released %+v; want only wt's detached HEAD", v.Released)
	}

	u.Releases = release.NewSet(detachedReleaseOf("tools/app", "wt", tip), detachedReleaseOf("tools/app", "wt2", tip))
	v = Evaluate(context.Background(), u, h.policy(t))
	if v.Kind != Reap || len(v.Released) != 2 {
		t.Fatalf("verdict %s, released %+v; want both detached HEADs let go", v.Kind, v.Released)
	}
}

// TestReadWorktreeHeadsNamesEachWorktreeInsideTheInstance: every worktree a
// repository lists inside the instance comes back with its path there, its
// HEAD and whether that HEAD is detached.
func TestReadWorktreeHeadsNamesEachWorktreeInsideTheInstance(t *testing.T) {
	h := newHeldFixture(t)
	wt := filepath.Join(h.instance, "wt")
	gitRun(t, h.clone, "worktree", "add", "-q", "--detach", wt)
	heads, err := h.policy(t).Env.ReadWorktreeHeads(context.Background(), h.instance)
	if err != nil {
		t.Fatal(err)
	}
	if len(heads) != 2 {
		t.Fatalf("heads %+v; want the clone and wt", heads)
	}
	if heads[0].Repo != "tools/app" || heads[0].Path != "tools/app" || heads[0].Detached || heads[0].Head == "" {
		t.Errorf("first head %+v; want the clone on its branch", heads[0])
	}
	if heads[1].Repo != "tools/app" || heads[1].Path != "wt" || !heads[1].Detached || heads[1].Head != heads[0].Head {
		t.Errorf("second head %+v; want wt detached at the clone's HEAD", heads[1])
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
