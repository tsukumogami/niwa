package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gitAvailable returns false if the git binary isn't on PATH.
func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// scanInitGitRepo creates a git repo at dir with a single committed file
// and an "origin" remote pointing to a bare repo created in a sibling
// directory. The bare repo lives next to dir as `<dir>.bare`. Returns
// the path to the bare remote so tests can assert "ahead-of-upstream"
// states by pushing or not pushing.
func scanInitGitRepo(t *testing.T, dir string) string {
	t.Helper()
	if !gitAvailable() {
		t.Skip("git not available")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Bare remote.
	bare := dir + ".bare"
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "init", "--bare", "--initial-branch=main", bare).Run(); err != nil {
		t.Fatalf("init bare: %v", err)
	}

	// Working repo.
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@example.com",
			"HOME="+t.TempDir(),
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	run("remote", "add", "origin", bare)
	run("push", "-u", "origin", "main")
	return bare
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@example.com",
		"HOME="+t.TempDir(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// setupInstanceWithRepo wires a destroy-style instance dir containing one
// repo at <instance>/<repoName>, pushed to origin so the baseline is clean.
func setupInstanceWithRepo(t *testing.T, instanceName, repoName string) (instanceDir, repoDir string) {
	t.Helper()
	root := destroySetupWorkspace(t)
	instanceDir = destroySetupInstance(t, root, instanceName)
	repoDir = filepath.Join(instanceDir, repoName)
	scanInitGitRepo(t, repoDir)
	return instanceDir, repoDir
}

// --- ScanInstance ---

func TestScanInstance_CleanRepo(t *testing.T) {
	instanceDir, _ := setupInstanceWithRepo(t, "alpha", "myrepo")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if scan.HasLoss() {
		t.Errorf("expected no losses on clean repo; got %+v", scan)
	}
	if scan.InstanceName != "alpha" {
		t.Errorf("InstanceName = %q, want alpha", scan.InstanceName)
	}
}

func TestScanInstance_ModifiedFile(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if !scan.HasLoss() {
		t.Fatalf("expected loss on modified file; got %+v", scan)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossWorkingTreeDirty {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossWorkingTreeDirty; got %+v", scan)
	}
}

func TestScanInstance_UntrackedFile(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if err := os.WriteFile(filepath.Join(repoDir, "newfile.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossUntracked {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossUntracked; got %+v", scan)
	}
}

func TestScanInstance_UnpushedCommits(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if err := os.WriteFile(filepath.Join(repoDir, "second.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "second.txt")
	gitRun(t, repoDir, "commit", "-m", "second")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossUnpushedCommits {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossUnpushedCommits; got %+v", scan)
	}
}

func TestScanInstance_LocalOnlyBranch(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	gitRun(t, repoDir, "checkout", "-b", "feature/local-only")
	if err := os.WriteFile(filepath.Join(repoDir, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "local.txt")
	gitRun(t, repoDir, "commit", "-m", "local")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossLocalOnlyBranch && l.Branch == "feature/local-only" {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossLocalOnlyBranch; got %+v", scan)
	}
}

func TestScanInstance_Stash(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "stash")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossStash {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossStash; got %+v", scan)
	}
}

func TestScanInstance_DetachedHead(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	// Create a commit, then detach with a new commit on top.
	if err := os.WriteFile(filepath.Join(repoDir, "second.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "second.txt")
	gitRun(t, repoDir, "commit", "-m", "second")
	gitRun(t, repoDir, "push", "origin", "main")

	// Move to detached HEAD on the previous commit, then add an orphan commit.
	gitRun(t, repoDir, "checkout", "HEAD~0") // detach at current HEAD
	if err := os.WriteFile(filepath.Join(repoDir, "orphan.txt"), []byte("orphan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "orphan.txt")
	gitRun(t, repoDir, "commit", "-m", "orphan")

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossDetachedOrphan {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected LossDetachedOrphan; got %+v", scan)
	}
}

// WithCommits lists every commit of a branch and of a detached HEAD, newest
// first, an empty subject included.
func TestScanInstance_WithCommits(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	commit := func(subject string) Commit {
		gitRun(t, repoDir, "commit", "-q", "--allow-empty", "--allow-empty-message", "-m", subject)
		out, err := exec.Command("git", "-C", repoDir, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return Commit{ID: strings.TrimSpace(string(out)), Subject: subject}
	}
	gitRun(t, repoDir, "checkout", "-q", "-b", "work")
	if err := os.WriteFile(filepath.Join(repoDir, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "add", "work.txt")
	first, second := commit("first"), commit("")
	gitRun(t, repoDir, "checkout", "-q", "--detach")
	third := commit("third")
	want := map[LossKind][]Commit{
		LossLocalOnlyBranch: {second, first},
		LossDetachedOrphan:  {third, second, first},
	}
	for _, opts := range [][]ScanOption{{withPlainGit()}, {withPlainGit(), WithCommits()}} {
		scan, err := ScanInstance(instanceDir, opts...)
		if err != nil {
			t.Fatalf("ScanInstance: %v", err)
		}
		got := map[LossKind][]Commit{}
		for _, r := range scan.Repos {
			for _, l := range r.Losses {
				got[l.Kind] = l.Commits
			}
		}
		for kind, commits := range want {
			if len(opts) == 1 {
				commits = nil
			}
			if !slices.Equal(got[kind], commits) {
				t.Errorf("%d options: %v lists %v, want %v", len(opts), kind, got[kind], commits)
			}
		}
	}
}

func TestScanInstance_Worktree(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	wtDir := filepath.Join(instanceDir, ".niwa", "worktrees", "myrepo-session1")
	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "worktree", "add", "-b", "session/abc", wtDir)
	// Make the worktree dirty so we have something to detect inside it.
	if err := os.WriteFile(filepath.Join(wtDir, "wt.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	scan, err := ScanInstance(instanceDir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if !scan.HasLoss() {
		t.Fatalf("expected loss in worktree; got %+v", scan)
	}
	// The losses should include either local-only branch (session/abc has no upstream)
	// or untracked (wt.txt) — both qualify; we just need *something* worktree-flagged.
	found := false
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Path != "" && (l.Kind == LossUntracked || l.Kind == LossLocalOnlyBranch) {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("expected loss with non-empty Path (worktree); got %+v", scan)
	}
}

// TestScanInstance_WorktreeUnderSymlinkedInstancePath reaches a real instance
// through a symlinked ancestor directory, the shape a user gets whenever their
// workspace sits under a symlinked home, mount point, or (on macOS, for
// anything under /var) the OS's own layout.
//
// `git worktree list` reports worktree paths with symlinks already resolved,
// so the instance dir and the worktree paths are spelled differently. A scan
// that compares them unresolved calls every worktree inside the instance
// external, which both invents an external-wt loss and skips the worktree when
// looking for real uncommitted work -- so genuinely dirty state stops being
// reported before a destroy.
func TestScanInstance_WorktreeUnderSymlinkedInstancePath(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	wtDir := filepath.Join(instanceDir, ".niwa", "worktrees", "myrepo-session1")
	if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repoDir, "worktree", "add", "-b", "session/abc", wtDir)
	if err := os.WriteFile(filepath.Join(wtDir, "wt.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Dirty the primary too: git lists it among the worktrees under its own
	// resolved spelling, so a scan that fails to recognise it as the primary
	// inspects the same tree twice and double-reports everything in it.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink the instance's parent, then scan through the symlinked spelling.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(instanceDir), link); err != nil {
		t.Fatal(err)
	}

	scan, err := ScanInstance(filepath.Join(link, "alpha"), withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}

	foundInside := false
	dirtyPrimary := 0
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossExternalWorktree {
				t.Errorf("worktree inside the instance reported as external: %+v", l)
			}
			if l.Path != "" && (l.Kind == LossUntracked || l.Kind == LossLocalOnlyBranch) {
				foundInside = true
			}
			if l.Kind == LossWorkingTreeDirty {
				dirtyPrimary++
			}
		}
	}
	if !foundInside {
		t.Errorf("expected the worktree's own losses to be reported; got %+v", scan)
	}
	if dirtyPrimary != 1 {
		t.Errorf("dirty primary reported %d times, want 1; got %+v", dirtyPrimary, scan)
	}
}

// Git lists a repository's main working tree first. The scan leaves that entry out
// when it is the scanned working tree or, as for a submodule, the scanned repository's
// own git directory: the clone behind a scanned worktree is another place, and is named.
func TestScanInstance_TheCloneBehindAWorktreeIsNamed(t *testing.T) {
	_, clone := setupInstanceWithRepo(t, "alpha", "myrepo")
	root := filepath.Dir(filepath.Dir(clone))
	beta := destroySetupInstance(t, root, "beta")
	tree := filepath.Join(beta, "tree")
	gitRun(t, clone, "worktree", "add", "-q", "--detach", tree)

	scan, err := ScanInstance(beta, withPlainGit(), WithRepositoryWalk(func(context.Context, string) []WalkedRepository {
		return []WalkedRepository{{Name: "tree", WorkTree: tree}}
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			if l.Kind == LossExternalWorktree && l.Path == resolveForCompare(clone) {
				return
			}
		}
	}
	t.Errorf("no loss names the clone %s: %+v", clone, scan)
}

func TestScanInstance_OrphanInstanceDir(t *testing.T) {
	root := destroySetupWorkspace(t)
	dir := filepath.Join(root, "orphan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// No instance.json — should be flagged as Skipped.

	scan, err := ScanInstance(dir, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	if !scan.HasLoss() {
		t.Errorf("expected orphan instance to be flagged as dirty; got %+v", scan)
	}
}

// --- ScanInstancesParallel ---

func TestScanInstancesParallel_PreservesOrder(t *testing.T) {
	root := destroySetupWorkspace(t)
	a := destroySetupInstance(t, root, "alpha")
	b := destroySetupInstance(t, root, "beta")
	c := destroySetupInstance(t, root, "gamma")
	scanInitGitRepo(t, filepath.Join(a, "r1"))
	scanInitGitRepo(t, filepath.Join(b, "r2"))
	scanInitGitRepo(t, filepath.Join(c, "r3"))

	scans, err := ScanInstancesParallel(root, []string{a, b, c}, 2, withPlainGit())
	if err != nil {
		t.Fatalf("ScanInstancesParallel: %v", err)
	}
	if len(scans) != 3 {
		t.Fatalf("got %d scans, want 3", len(scans))
	}
	wantNames := []string{"alpha", "beta", "gamma"}
	for i, w := range wantNames {
		if scans[i].InstanceName != w {
			t.Errorf("scans[%d].InstanceName = %q, want %q", i, scans[i].InstanceName, w)
		}
	}
}

// --- FormatScans ---

func TestFormatScans_NoLossSaysSo(t *testing.T) {
	var buf bytes.Buffer
	FormatScans([]InstanceScan{{InstanceName: "alpha"}}, &buf, "myws")
	if !strings.Contains(buf.String(), "No unpushed work detected") {
		t.Errorf("expected no-loss summary; got: %s", buf.String())
	}
}

func TestFormatScans_RendersLossWithConfirmPrompt(t *testing.T) {
	scan := InstanceScan{
		InstanceName: "alpha",
		Repos: []RepoScan{{
			Name: "myrepo",
			Losses: []Loss{{
				Kind:   LossUnpushedCommits,
				Branch: "feature/foo",
				Detail: "ahead 2",
			}},
		}},
	}
	var buf bytes.Buffer
	FormatScans([]InstanceScan{scan}, &buf, "myws")
	out := buf.String()
	for _, want := range []string{
		"unpushed work",
		"alpha",
		"myrepo",
		"feature/foo",
		`Type "myws" to confirm`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("FormatScans output missing %q; full output:\n%s", want, out)
		}
	}
}

func TestFormatScans_CleanInstanceShownAsClean(t *testing.T) {
	scans := []InstanceScan{
		{
			InstanceName: "alpha",
			Repos: []RepoScan{{
				Name: "myrepo",
				Losses: []Loss{{
					Kind:   LossWorkingTreeDirty,
					Detail: "1 modified",
				}},
			}},
		},
		{InstanceName: "beta"},
	}
	var buf bytes.Buffer
	FormatScans(scans, &buf, "myws")
	out := buf.String()
	if !strings.Contains(out, "beta (clean)") {
		t.Errorf("expected 'beta (clean)' tag; got: %s", out)
	}
}
