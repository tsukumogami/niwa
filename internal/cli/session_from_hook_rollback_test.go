package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// A WorktreeCreate whose setup fails keeps what the failing step wrote and
// removes a worktree only niwa touched. Every repository, remote, instance,
// hook script and configuration here is under t.TempDir(), with HOME and the
// XDG directories pointed there too (isolateHome); nothing runs against a
// real path.

// rollbackScript writes the workspace's worktree-hook script, which runs in
// the worktree after niwa's install.
func rollbackScript(t *testing.T, f *verdictFixture, body string) {
	t.Helper()
	p := filepath.Join(f.ws, ".niwa", "worktree-hooks", "apply.sh")
	putFile(t, p, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// rollbackCreate sends WorktreeCreate and returns what the hook printed and
// the one session record it left, whatever its state.
func rollbackCreate(t *testing.T, f *verdictFixture, name string) (stdout, stderr string, err error, st worktree.SessionLifecycleState) {
	t.Helper()
	stdout, stderr, err = runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
		"hook_event_name": "WorktreeCreate",
		"session_id":      "claude-sid-rollback",
		"cwd":             f.repoPath,
		"name":            name,
	}))
	states, lerr := worktree.ListSessionLifecycleStates(f.sessionsDir)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(states) != 1 {
		t.Fatalf("want one session record after the create, got %d", len(states))
	}
	return stdout, stderr, err, states[0]
}

// rollbackBranchExists reports whether the session branch is still in the clone.
func rollbackBranchExists(t *testing.T, f *verdictFixture, st worktree.SessionLifecycleState) bool {
	t.Helper()
	return strings.TrimSpace(passGitOut(t, f.repoPath, "branch", "--list", st.EffectiveBranchName())) != ""
}

// wantRollbackKept checks the hook failed with an error ending (the worktree
// was kept: <reason>) that holds every want, the worktree, its branch and its
// active record are still there, and stderr has the kept line starting
// linePrefix.
func wantRollbackKept(t *testing.T, f *verdictFixture, st worktree.SessionLifecycleState, stdout, stderr string, err error, linePrefix string, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the hook succeeded; want a failure\nstderr:\n%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("a failed create printed %q on stdout", stdout)
	}
	msg := err.Error()
	if !strings.Contains(msg, "(the worktree was kept: ") || !strings.HasSuffix(msg, ")") {
		t.Errorf("error %q should end (the worktree was kept: <reason>)", msg)
	}
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Errorf("error %q does not name %q", msg, w)
		}
	}
	if _, serr := os.Stat(st.WorktreePath); serr != nil {
		t.Errorf("the kept worktree is gone: %v", serr)
	}
	if !rollbackBranchExists(t, f, st) {
		t.Errorf("the session branch %s is gone", st.EffectiveBranchName())
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
		t.Errorf("record status %q; want active", got)
	}
	line := "niwa: kept " + keptName(st) + ": " + linePrefix
	if !strings.Contains(stderr, line) {
		t.Errorf("stderr has no kept line starting %q:\n%s", line, stderr)
	}
}

// wantRollbackRemoved checks the hook failed with an error ending (the
// partially created worktree was rolled back) and the directory, the branch
// and the active record are gone.
func wantRollbackRemoved(t *testing.T, f *verdictFixture, st worktree.SessionLifecycleState, stdout, stderr string, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the hook succeeded; want a failure\nstderr:\n%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("a failed create printed %q on stdout", stdout)
	}
	if !strings.HasSuffix(err.Error(), "(the partially created worktree was rolled back)") {
		t.Errorf("error %q should end (the partially created worktree was rolled back)\nstderr:\n%s", err, stderr)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not name %q", err, w)
		}
	}
	if strings.Contains(stderr, "niwa: kept") {
		t.Errorf("stderr has a kept line:\n%s", stderr)
	}
	if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
		t.Errorf("the worktree is still on disk (stat err %v)", serr)
	}
	if rollbackBranchExists(t, f, st) {
		t.Errorf("the session branch %s is still there", st.EffectiveBranchName())
	}
	if got := f.record(t, st).Status; got == worktree.SessionStatusActive {
		t.Errorf("the record is still active")
	}
}

// failFingerprintAfter makes fingerprintWorktree return an error from its
// n-th call on (1 is the first call), counting calls.
func failFingerprintAfter(t *testing.T, n int) *int {
	t.Helper()
	prev := fingerprintWorktree
	calls := 0
	fingerprintWorktree = func(ctx context.Context, path string, git worktree.GitInvoker) (worktree.WorktreeFingerprint, error) {
		calls++
		if calls >= n {
			return worktree.WorktreeFingerprint{}, errors.New("fingerprint refused by the test")
		}
		return prev(ctx, path, git)
	}
	t.Cleanup(func() { fingerprintWorktree = prev })
	return &calls
}

// A hook script that writes a file and then fails keeps the worktree and the
// file whatever kind of file it is, under the default ignored_files and
// under unique.
func TestFailedCreateRollback_AScriptsOutputKeepsTheWorktree(t *testing.T) {
	cases := []struct {
		name    string
		removal string
		script  string
		path    string
	}{
		{"an ignored file", "", "mkdir -p out && echo built > out/result.txt && exit 3", "out/result.txt"},
		{"an ignored file under unique", removalUnique, "mkdir -p out && echo built > out/result.txt && exit 3", "out/result.txt"},
		{"an unignored file", "", "echo notes > notes.txt && exit 3", "notes.txt"},
		{"an edit to a file niwa installed", "", "echo edited >> AGENTS.override.md && exit 3", "AGENTS.override.md"},
		{"a niwa file deleted", "", "rm AGENTS.override.md && exit 3", "AGENTS.override.md"},
		{"a modified tracked file", "", "echo changed >> tracked.txt && exit 3", "tracked.txt"},
		{"a deleted tracked file", "", "rm tracked.txt && exit 3", "tracked.txt"},
		{"a file git doesn't ignore beside a tracked one", "", "echo x > untracked-two.txt && exit 3", "untracked-two.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newHookVerdictFixture(t, tc.removal)
			putFile(t, filepath.Join(f.repoPath, "tracked.txt"), "tracked\n")
			passGit(t, f.repoPath, "add", "tracked.txt")
			passGit(t, f.repoPath, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "tracked")
			f.exclude(t, "out/")
			rollbackScript(t, f, tc.script)

			stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
			wantRollbackKept(t, f, st, stdout, stderr, err, "setup output: "+tc.path, "apply.sh")
			if !strings.Contains(err.Error(), "(the worktree was kept: setup output: "+tc.path+")") {
				t.Errorf("error %q should end with the setup-output path", err)
			}
			if tc.path == "out/result.txt" {
				if _, serr := os.Stat(filepath.Join(st.WorktreePath, "out", "result.txt")); serr != nil {
					t.Errorf("the script's file is gone: %v", serr)
				}
			}
		})
	}
}

// A script that detaches HEAD and commits on it, leaving no uncommitted file,
// then fails: the worktree is kept by the removal rule, whose kept line names
// HEAD, and the commit is still reachable.
func TestFailedCreateRollback_ADetachedCommitKeepsTheWorktree(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	rollbackScript(t, f, "git checkout -q --detach && echo made > made-by-the-script.txt && git add made-by-the-script.txt && git -c user.email=t@t -c user.name=t commit -q -m made-by-the-script && exit 3")

	stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
	wantRollbackKept(t, f, st, stdout, stderr, err, "repository check: ", "apply.sh")
	if !strings.Contains(stderr, "HEAD") {
		t.Errorf("the kept line should name HEAD:\n%s", stderr)
	}
	oid := strings.TrimSpace(passGitOut(t, st.WorktreePath, "rev-parse", "HEAD"))
	if !commitExists(t, f.repoPath, oid) {
		t.Errorf("the script's commit %s is gone", oid)
	}
}

// A script that fails having changed nothing leaves the worktree to the
// removal rule, which lets it go.
func TestFailedCreateRollback_AScriptThatChangedNothingIsRolledBack(t *testing.T) {
	f := newHookVerdictFixture(t, removalUnique)
	rollbackScript(t, f, "exit 3")

	stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
	wantRollbackRemoved(t, f, st, stdout, stderr, err, "apply.sh")
}

// On the single-instance layout, a script that fails without changing
// anything is rolled back, and one that wrote a file is kept.
func TestFailedCreateRollback_SingleInstanceLayout(t *testing.T) {
	t.Run("nothing changed", func(t *testing.T) {
		f := newSingleVerdictFixture(t, "")
		rollbackScript(t, f, "exit 3")
		stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
		wantRollbackRemoved(t, f, st, stdout, stderr, err)
	})
	t.Run("a file written", func(t *testing.T) {
		f := newSingleVerdictFixture(t, "")
		rollbackScript(t, f, "echo x > wrote.txt && exit 3")
		stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
		wantRollbackKept(t, f, st, stdout, stderr, err, "setup output: wrote.txt")
	})
}

// When the rollback's own fingerprint fails, the worktree, its branch and its
// record stay, and the error names the failure.
func TestFailedCreateRollback_AFingerprintFailureKeeps(t *testing.T) {
	t.Run("the step five re-fingerprint", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		rollbackScript(t, f, "exit 3")
		failFingerprintAfter(t, 2)
		stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
		wantRollbackKept(t, f, st, stdout, stderr, err, "", "fingerprint refused by the test")
	})
	t.Run("the rollback-time baseline after a step two failure", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		putFile(t, sessionlist.WorkspaceConfigPath(f.ws), "[workspace]\nname = \"testws\"\ncontent_dir = \"claude\"\n\n"+
			"[content.repos."+f.repo+"]\nsource = \"repos/does-not-exist.md\"\n")
		calls := failFingerprintAfter(t, 1)
		stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
		wantRollbackKept(t, f, st, stdout, stderr, err, "", "fingerprint refused by the test")
		if *calls != 1 {
			t.Errorf("fingerprinted %d times; want only the rollback's own", *calls)
		}
	})
}

// A failure at the boundary removes the worktree: no script ran and only
// niwa wrote there. The callback failing runs no hook script.
func TestFailedCreateRollback_AFailureAtTheBoundaryRemoves(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	marker := filepath.Join(f.root, "script-ran")
	rollbackScript(t, f, "echo ran > '"+marker+"'")
	prev := fingerprintWorktree
	calls := 0
	fingerprintWorktree = func(ctx context.Context, path string, git worktree.GitInvoker) (worktree.WorktreeFingerprint, error) {
		calls++
		if calls == 1 {
			return worktree.WorktreeFingerprint{}, errors.New("boundary refused by the test")
		}
		return prev(ctx, path, git)
	}
	t.Cleanup(func() { fingerprintWorktree = prev })

	stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
	wantRollbackRemoved(t, f, st, stdout, stderr, err, "boundary refused by the test")
	if _, serr := os.Stat(marker); !os.IsNotExist(serr) {
		t.Errorf("a hook script ran although the boundary failed (stat err %v)", serr)
	}
}

// rollbackBreakInstall makes niwa's install fail after it wrote some of its
// files: the repository tracks a file where niwa needs the .claude
// directory, and the clone already ignores niwa's files.
func rollbackBreakInstall(t *testing.T, f *verdictFixture, removal string) {
	t.Helper()
	// Claude content stays on, so niwa installs into .claude. The live
	// origin holds the new main, so the rollback's branch proof finds the
	// fresh branch in it.
	putFile(t, sessionlist.WorkspaceConfigPath(f.ws), "[workspace]\nname = \"testws\"\n\n[groups.public]\n\n[repos.myrepo]\nurl = \"file://"+
		f.bare+"\"\ngroup = \"public\"\n\n"+removal)
	putFile(t, filepath.Join(f.repoPath, ".claude"), "a file where niwa needs a directory\n")
	passGit(t, f.repoPath, "add", ".claude")
	passGit(t, f.repoPath, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "claude as a file")
	passGit(t, f.repoPath, "push", "-q", "origin", "main")
	f.exclude(t, "*.local*\nAGENTS.override.md\n.niwa/")
}

// A failure inside niwa's own install, after it wrote some files, while git
// ignores all of them, removes the worktree, its branch and its record, under
// unique as well as the default.
func TestFailedCreateRollback_AFailureInNiwasInstallRemoves(t *testing.T) {
	for _, tc := range []struct{ name, removal string }{{"default", ""}, {"unique", removalUnique}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSingleVerdictFixture(t, tc.removal)
			rollbackBreakInstall(t, f, tc.removal)
			stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
			wantRollbackRemoved(t, f, st, stdout, stderr, err)
		})
	}
}

// A failure in niwa's install that leaves a niwa file git doesn't ignore keeps
// the worktree: DestroySession's status guard sees the untracked file and the
// rollback doesn't force past it. The test makes the clone's exclude file
// read-only once it already holds niwa's base block, so the pattern of the
// rules-import file step three writes isn't recorded. That alone is a warning.
// The template step four needs is missing, and that ends the install.
func TestFailedCreateRollback_AnUnexcludedNiwaFileKeeps(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only file doesn't stop root")
	}
	f := newSingleVerdictFixture(t, "")
	putFile(t, sessionlist.WorkspaceConfigPath(f.ws), "[workspace]\nname = \"testws\"\n\n[content.worktree]\nsource = \"missing.md\"\n")
	if err := gitexclude.EnsureRepoExclude(t.Context(), f.repoPath); err != nil {
		t.Fatal(err)
	}
	exclude := filepath.Join(f.repoPath, ".git", "info", "exclude")
	if err := os.Chmod(exclude, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exclude, 0o644) })

	stdout, stderr, err, st := rollbackCreate(t, f, "doomed")
	if err == nil {
		t.Fatalf("the hook succeeded\nstderr:\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "missing.md") {
		t.Errorf("error %q should name the install failure", err)
	}
	if want := "(the worktree was kept: it has uncommitted changes)"; !strings.HasSuffix(err.Error(), want) {
		t.Errorf("error %q should end %q", err, want)
	}
	if !strings.Contains(stderr, "retaining it") {
		t.Errorf("stderr should carry the retaining notice:\n%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("printed %q on stdout", stdout)
	}
	if _, serr := os.Stat(st.WorktreePath); serr != nil {
		t.Errorf("the worktree is gone: %v", serr)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
		t.Errorf("record status %q; want active", got)
	}
}
