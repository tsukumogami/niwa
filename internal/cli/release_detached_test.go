package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// detachedFixture is the release guard fixture with a linked worktree of
// tools/app at <instance>/app-wt, detached on a commit no branch or remote
// holds, and a placement and a forge fixed for release add.
type detachedFixture struct {
	releaseGuardFixture
	wt, head string
}

func newDetachedFixture(t *testing.T) detachedFixture {
	t.Helper()
	f := detachedFixture{releaseGuardFixture: newReleaseGuardFixture(t)}
	prevPlace := releasePlace
	t.Cleanup(func() { releasePlace = prevPlace })
	releasePlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
	}
	// The workspace names its repository by a file URL, which niwa can't
	// check on a forge, so release add asks none and needs --unchecked.
	releaseForge = func(func() string) release.Forge { return newStubReleaseForge() }

	f.wt = filepath.Join(f.inst, "app-wt")
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "worktree", "add", "-q", "--detach", f.wt)
	passGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "detached work")
	f.head = gitIn(t, f.wt, "rev-parse", "HEAD")
	return f
}

// TestReleaseAddDetachedPinsTheWorktreeHead: release add --detached names a
// worktree by its path inside the instance, pins the release to that
// worktree's HEAD, and withdraw --detached drops it again. A worktree the
// repository doesn't list, or one on a branch, is refused with
// release-item-unknown and nothing is written.
func TestReleaseAddDetachedPinsTheWorktreeHead(t *testing.T) {
	f := newDetachedFixture(t)
	inst := filepath.Base(f.inst)
	created, err := workspace.LoadState(f.inst)
	if err != nil {
		t.Fatal(err)
	}

	out, err := f.run(t, "add", inst, "--repo", "tools/app", "--detached", "app-wt", "--pr", "7", "--unchecked")
	if err != nil {
		t.Fatalf("release add --detached: %v\n%s", err, out)
	}
	if !strings.Contains(out, "released the detached HEAD of worktree app-wt in tools/app") || !strings.Contains(out, f.head) {
		t.Fatalf("release add said %q; want the worktree and its HEAD named", out)
	}
	item := release.Item{Repo: "tools/app", Kind: release.KindDetached, Name: "app-wt"}
	set := release.Load(f.home, f.root, inst, created.Created)
	if r, ok := set.Applies("tools/app", item, f.head); !ok || r.Checked {
		t.Fatalf("releases %+v; want an unchecked detached release of app-wt at %s", set.All(), f.head)
	}

	out, err = f.run(t, "list", inst)
	if err != nil || !strings.Contains(out, "tools/app detached app-wt at "+f.head) || !strings.Contains(out, "  applies") {
		t.Fatalf("release list = %q, %v; want the detached release applying", out, err)
	}

	for _, tc := range []struct {
		name, worktree, want string
	}{
		{"not listed", "elsewhere", "lists no worktree elsewhere"},
		{"on a branch", "tools/app", "is on a branch"},
	} {
		before, _ := os.ReadFile(f.file)
		_, err := f.run(t, "add", inst, "--repo", "tools/app", "--detached", tc.worktree, "--pr", "7", "--unchecked")
		var rr *releaseRefusal
		if !errors.As(err, &rr) || rr.Word != releaseItemUnknown || !strings.Contains(rr.Detail, tc.want) {
			t.Errorf("%s: release add = %v; want %s naming %q", tc.name, err, releaseItemUnknown, tc.want)
		}
		if after, _ := os.ReadFile(f.file); !bytes.Equal(before, after) {
			t.Errorf("%s: a refused release add changed the release file", tc.name)
		}
	}

	out, err = f.run(t, "withdraw", inst, "--repo", "tools/app", "--detached", "app-wt")
	if err != nil || !strings.Contains(out, "withdrew the release of the detached HEAD of worktree app-wt") {
		t.Fatalf("release withdraw --detached = %q, %v", out, err)
	}
	if _, ok := release.Load(f.home, f.root, inst, created.Created).Applies("tools/app", item, f.head); ok {
		t.Fatal("the withdrawn detached release still applies")
	}
}

// TestReleaseItemFlagsTakeOneOfBranchOrDetached: --branch and --detached
// together, or neither, are a usage error for add and withdraw, before
// anything is read.
func TestReleaseItemFlagsTakeOneOfBranchOrDetached(t *testing.T) {
	f := newReleaseGuardFixture(t)
	inst := filepath.Base(f.inst)
	for _, args := range [][]string{
		{"add", inst, "--repo", "tools/app", "--branch", "feature", "--detached", "app-wt", "--pr", "7"},
		{"add", inst, "--repo", "tools/app", "--pr", "7"},
		{"withdraw", inst, "--repo", "tools/app", "--branch", "feature", "--detached", "app-wt"},
		{"withdraw", inst, "--repo", "tools/app"},
	} {
		_, err := f.run(t, args...)
		if err == nil || !strings.Contains(err.Error(), "one of --branch or --detached") {
			t.Errorf("release %v = %v; want the usage error", args, err)
		}
		f.unchanged(t, "a release "+args[0]+" with bad item flags")
	}
}

// TestReleaseDetachedRefusedInsideAnInstance: the guard refuses a detached
// add and withdraw from inside the instance as it does a branch's.
func TestReleaseDetachedRefusedInsideAnInstance(t *testing.T) {
	f := newDetachedFixture(t)
	guardGetwd = func() (string, error) { return f.wt, nil }
	inst := filepath.Base(f.inst)
	for _, args := range [][]string{
		{"add", inst, "--repo", "tools/app", "--detached", "app-wt", "--pr", "7", "--unchecked"},
		{"withdraw", inst, "--repo", "tools/app", "--detached", "app-wt"},
	} {
		_, err := f.run(t, args...)
		var rr *releaseRefusal
		if !errors.As(err, &rr) || rr.Word != releaseInsideInstance {
			t.Errorf("release %v from inside = %v; want %s", args, err, releaseInsideInstance)
		}
	}
	f.unchanged(t, "a refused detached release")
}

// destroyReleaseFixture is an instance under a workspace whose one
// repository has a detached HEAD on a commit nothing else holds, released by
// a detached release, with the home directory a temporary one.
func destroyReleaseFixture(t *testing.T) (root, home string, created time.Time) {
	t.Helper()
	home = lockTestHome(t)
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })

	root, clone := destroyScanInstance(t, nil)
	scanFileRemotes(t)
	passGit(t, clone, "checkout", "-q", "--detach")
	writeTestFile(t, filepath.Join(clone, "work.txt"), "detached work\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "detached work")
	head := gitIn(t, clone, "rev-parse", "HEAD")

	st, err := workspace.LoadState(filepath.Join(root, "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	created = st.Created
	if err := release.Put(home, root, "alpha", created, release.Release{
		Item: release.Item{Repo: "app", Kind: release.KindDetached, Name: "app"}, Commit: head,
		Proof: stubPriorProof, Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	return root, home, created
}

// TestRunDestroy_HonoursAReleaseAndWritesTheRecordFirst: niwa destroy lets
// a released detached HEAD go, removes the instance and leaves one removal
// record naming the release.
func TestRunDestroy_HonoursAReleaseAndWritesTheRecordFirst(t *testing.T) {
	root, home, _ := destroyReleaseFixture(t)
	cmd := destroyCmd
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	if err := runDestroy(cmd, []string{"alpha"}); err != nil {
		t.Fatalf("runDestroy: %v\nstderr:\n%s", err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Fatalf("alpha should be removed; got %v", err)
	}
	recs, err := release.Removals(home, root, time.Now(), "")
	if err != nil || len(recs) != 1 || recs[0].Instance != "alpha" || len(recs[0].Released) != 1 || recs[0].Released[0].Item.Kind != release.KindDetached {
		t.Fatalf("removal records %+v, %v; want one for alpha naming the detached release", recs, err)
	}
}

// TestRunDestroy_KeepsTheInstanceWhenTheRecordCantBeWritten: a removal
// record that can't be written keeps the instance, refuses with
// removal-record-unwritten and leaves no record.
func TestRunDestroy_KeepsTheInstanceWhenTheRecordCantBeWritten(t *testing.T) {
	root, home, _ := destroyReleaseFixture(t)
	prev := removalpass.WriteRemovalRecordFunc
	removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
	t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })

	cmd := destroyCmd
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := runDestroy(cmd, []string{"alpha"})
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten {
		t.Fatalf("runDestroy = %v; want %s", err, removalpass.RemovalRecordUnwritten)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "app", "work.txt")); err != nil {
		t.Fatalf("the instance wasn't kept whole: %v", err)
	}
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Fatalf("removal records %+v, %v; want none", recs, err)
	}
}

// goneReleaseFixture is the gone-worktree fixture with the session branch
// one unpushed commit ahead, released at that commit, and the instance's
// creation time recorded. It returns the workspace root releases are kept
// under and the branch.
func goneReleaseFixture(t *testing.T, name string) (*createFlowFixture, worktree.SessionLifecycleState, string, string) {
	t.Helper()
	f, st := newGoneHeldFixture(t, name)
	branch := st.EffectiveBranchName()
	// A change of content, so no merge-tree match on the remote's main can
	// hold it either.
	writeTestFile(t, filepath.Join(st.WorktreePath, "work.txt"), "unpushed work\n")
	gitIn(t, st.WorktreePath, "add", "work.txt")
	gitIn(t, st.WorktreePath, "commit", "-q", "-m", "unpushed work")
	commit := gitIn(t, st.WorktreePath, "rev-parse", "HEAD")

	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	data, err := json.Marshal(map[string]any{"instance_name": "testws", "created": created.Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "instance.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	class, err := workspace.ClassifyCwd(f.root)
	if err != nil || class.WorkspaceRoot == "" {
		t.Fatalf("classify %s: %+v, %v", f.root, class, err)
	}
	if err := release.Put(enginebase.HomeDir(), class.WorkspaceRoot, filepath.Base(f.root), created, release.Release{
		Item: release.Item{Repo: f.group + "/" + f.repo, Kind: release.KindBranch, Name: branch}, Commit: commit,
		Proof: stubPriorProof, Checked: true,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson, Evidence: []string{}}, NiwaVersion: "dev", ReleasedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	return f, st, class.WorkspaceRoot, branch
}

// TestWorktreeDestroyGone_HonoursAReleaseAndWritesTheRecord: a gone
// worktree's branch no proof remote holds is deleted when a release covers
// it at its tip, with one removal record written before the delete.
func TestWorktreeDestroyGone_HonoursAReleaseAndWritesTheRecord(t *testing.T) {
	f, st, wsRoot, branch := goneReleaseFixture(t, "gone-released")
	_, stderr, err := goneForcedDestroy(t, f, st, false)
	if err != nil {
		t.Fatalf("destroyOneWorktree --force = %v; want the released branch deleted\nstderr:\n%s", err, stderr)
	}
	if listed := gitIn(t, f.repoPath, "branch", "--list", branch); listed != "" {
		t.Errorf("branch %s is still there: %q", branch, listed)
	}
	if !strings.Contains(stderr, "released branch "+branch) {
		t.Errorf("stderr doesn't name the release:\n%s", stderr)
	}
	recs, err := release.Removals(enginebase.HomeDir(), wsRoot, time.Now(), "")
	if err != nil || len(recs) != 1 || len(recs[0].Released) != 1 || recs[0].Released[0].Item.Name != branch {
		t.Fatalf("removal records %+v, %v; want one naming branch %s", recs, err, branch)
	}
}

// TestWorktreeDestroyGone_KeepsWhenTheRecordCantBeWritten: a record that
// can't be written keeps the branch and the record Active, says
// removal-record-unwritten, and leaves no record; a branch delete that fails
// after the write takes the record back.
func TestWorktreeDestroyGone_KeepsWhenTheRecordCantBeWritten(t *testing.T) {
	t.Run("record write fails", func(t *testing.T) {
		f, st, wsRoot, branch := goneReleaseFixture(t, "gone-unwritten")
		prev := removalpass.WriteRemovalRecordFunc
		removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
		t.Cleanup(func() { removalpass.WriteRemovalRecordFunc = prev })

		_, stderr, err := goneForcedDestroy(t, f, st, false)
		if code := goneExitCode(err); code != 1 {
			t.Errorf("destroyOneWorktree --force = %v; want exit 1", err)
		}
		if !strings.Contains(stderr, removalpass.RemovalRecordUnwritten) {
			t.Errorf("stderr doesn't say %s:\n%s", removalpass.RemovalRecordUnwritten, stderr)
		}
		if listed := gitIn(t, f.repoPath, "branch", "--list", branch); listed == "" {
			t.Errorf("branch %s was deleted with no removal record", branch)
		}
		if status := goneRecordStatus(t, f, st); status != worktree.SessionStatusActive {
			t.Errorf("record is %q, want active", status)
		}
		if recs, err := release.Removals(enginebase.HomeDir(), wsRoot, time.Now(), ""); err != nil || len(recs) != 0 {
			t.Fatalf("removal records %+v, %v; want none", recs, err)
		}
	})
	t.Run("branch delete fails after the write", func(t *testing.T) {
		f, st, wsRoot, branch := goneReleaseFixture(t, "gone-takeback")
		failingBranchDeleteGit(t)
		_, stderr, err := goneForcedDestroy(t, f, st, false)
		if code := goneExitCode(err); code != 1 {
			t.Errorf("destroyOneWorktree --force = %v; want exit 1\nstderr:\n%s", err, stderr)
		}
		if listed := gitIn(t, f.repoPath, "branch", "--list", branch); listed == "" {
			t.Errorf("branch %s is gone though its delete failed", branch)
		}
		if recs, err := release.Removals(enginebase.HomeDir(), wsRoot, time.Now(), ""); err != nil || len(recs) != 0 {
			t.Fatalf("removal records %+v, %v; want the record taken back", recs, err)
		}
	})
}

// A reap that keeps a unit after its worktree walk began leaves the
// removal record in place when a released item is a detached HEAD, which
// the walk may have removed with its worktree, or when it lists a leftover
// commit, whose log may have gone the same way. A released branch lives in
// the clone, so its record is taken back, and nothing is kept before the
// walk.
func TestRemovalRecordStaysOnceTheWalkMayHaveTakenADetachedHead(t *testing.T) {
	branch := release.Release{Item: release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feat"}, Commit: "aaa"}
	detached := release.Release{Item: release.Item{Repo: "tools/app", Kind: release.KindDetached, Name: "app-wt"}, Commit: "bbb"}
	leftover := []release.LetGo{{Repo: "tools/app", Commit: "ccc"}}
	cases := []struct {
		name     string
		walked   bool
		rmRan    bool
		released []release.Release
		letGo    []release.LetGo
		want     bool
	}{
		{"before the walk, detached", false, false, []release.Release{detached}, nil, false},
		{"before the walk, leftover", false, false, nil, leftover, false},
		{"after the walk, branch only", true, false, []release.Release{branch}, nil, false},
		{"after the walk, detached", true, false, []release.Release{detached}, nil, true},
		{"after the walk, branch and detached", true, false, []release.Release{branch, detached}, nil, true},
		{"after the walk, leftover", true, false, nil, leftover, true},
		{"after the walk, none", true, false, nil, nil, false},
		{"no walk, claude rm ran, leftover", false, true, nil, leftover, true},
		{"no walk, claude rm ran, branch", false, true, []release.Release{branch}, nil, true},
	}
	for _, c := range cases {
		if got := removalpass.RemovalRecordStays(c.walked, c.rmRan, c.released, c.letGo); got != c.want {
			t.Errorf("%s: removalRecordStays = %v, want %v", c.name, got, c.want)
		}
	}
}
