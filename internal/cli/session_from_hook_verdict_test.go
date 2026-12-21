package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The session-end hooks (WorktreeRemove and SubagentStop) ask the removal
// rule about the one worktree they remove, as niwa worktree destroy does.
// Every repository, remote, instance and configuration here is under
// t.TempDir(), with HOME and the XDG directories pointed there too.

// newHookVerdictFixture is the single-instance layout with a clone URL in
// workspace.toml naming a local bare repository that holds main, and a
// removal environment that admits file remotes, so the held-ref proof runs
// against a remote instead of keeping on "no clone URL for this
// repository". removal is appended to the configuration.
func newHookVerdictFixture(t *testing.T, removalCfg string) *verdictFixture {
	t.Helper()
	f := newSingleVerdictFixture(t, removalCfg)
	bare := filepath.Join(canonicalTempDir(t), "myrepo.git")
	passGit(t, f.repoPath, "init", "-q", "--bare", "-b", "main", bare)
	passGit(t, f.repoPath, "remote", "add", "origin", "file://"+bare)
	passGit(t, f.repoPath, "push", "-q", "origin", "main")
	cfg := "[workspace]\nname = \"testws\"\ndefault_branch = \"main\"\n\n[groups." + f.group + "]\n\n[repos." + f.repo +
		"]\nurl = \"file://" + bare + "\"\ngroup = \"" + f.group + "\"\n\n[repos." + f.repo +
		".claude]\nenabled = false\n\n" + removalCfg
	putFile(t, workspaceConfigPath(f.ws), cfg)

	prev := newRemovalEnv
	newRemovalEnv = func(r, home, pathEnv string) *removal.Env {
		return removal.NewEnv(r, home, pathEnv, removal.WithFileRemotes())
	}
	t.Cleanup(func() { newRemovalEnv = prev })
	return f
}

// hookRemove sends WorktreeRemove for the worktree path as given.
func (f *verdictFixture) hookRemove(t *testing.T, path string) string {
	t.Helper()
	_, stderr, err := runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
		"hook_event_name": "WorktreeRemove",
		"session_id":      "claude-sid",
		"worktree_path":   path,
	}))
	if err != nil {
		t.Fatalf("WorktreeRemove must exit 0: %v\nstderr:\n%s", err, stderr)
	}
	return stderr
}

// agentWorktree makes a worktree named for an agent, as the Agent tool does.
func (f *verdictFixture) agentWorktree(t *testing.T, agentID string) worktree.SessionLifecycleState {
	t.Helper()
	return createAgentWorktree(t, f.createFlowFixture, agentID, "")
}

// commitNew commits a new file in the worktree.
func commitNew(t *testing.T, dir, name string) string {
	t.Helper()
	putFile(t, filepath.Join(dir, name), name+"\n")
	passGit(t, dir, "add", name)
	passGit(t, dir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", name)
	return strings.TrimSpace(passGitOut(t, dir, "rev-parse", "HEAD"))
}

// detachAtNewCommit detaches the worktree's HEAD at a commit nothing else
// reaches.
func detachAtNewCommit(t *testing.T, st worktree.SessionLifecycleState) string {
	t.Helper()
	passGit(t, st.WorktreePath, "checkout", "-q", "--detach")
	return commitNew(t, st.WorktreePath, "detached-work.txt")
}

func commitExists(t *testing.T, repo, oid string) bool {
	t.Helper()
	return exec.Command("git", "-C", repo, "cat-file", "-e", oid+"^{commit}").Run() == nil
}

// wantHookKept checks the worktree and its record stay, and stderr has a
// kept line naming the worktree whose text contains every want.
func (f *verdictFixture) wantHookKept(t *testing.T, st worktree.SessionLifecycleState, stderr string, want ...string) {
	t.Helper()
	if _, err := os.Stat(st.WorktreePath); err != nil {
		t.Errorf("the kept worktree is gone: %v", err)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
		t.Errorf("record status %q; want active", got)
	}
	prefix := "niwa: kept " + keptName(st) + ": "
	var line string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, prefix) {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("stderr has no line starting %q:\n%s", prefix, stderr)
	}
	for _, w := range want {
		if !strings.Contains(line, w) {
			t.Errorf("kept line %q does not name %q", line, w)
		}
	}
}

// wantHookRemoved checks the worktree and its branch are gone, the record
// is ended and stderr holds no kept line.
func (f *verdictFixture) wantHookRemoved(t *testing.T, st worktree.SessionLifecycleState, stderr string) {
	t.Helper()
	if strings.Contains(stderr, "niwa: kept") {
		t.Errorf("stderr has a kept line:\n%s", stderr)
	}
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree still on disk (stat err %v)", err)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
		t.Errorf("record status %q; want ended", got)
	}
	if out := passGitOut(t, f.repoPath, "branch", "--list", st.EffectiveBranchName()); strings.TrimSpace(out) != "" {
		t.Errorf("session branch %s still exists", st.EffectiveBranchName())
	}
}

// loggingGit puts a git on PATH that logs each call's arguments and runs the
// real git. It returns the log's path.
func loggingGit(t *testing.T) string {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	log := filepath.Join(canonicalTempDir(t), "git-calls.log")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\nexec '%s' \"$@\"\n", log, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestHookTeardownVerdict_ADetachedCommitNoRefReachesKeepsOnAllThreeRemovals(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "detached")
	oid := detachAtNewCommit(t, st)

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "repository check: ", "HEAD")
	if !commitExists(t, f.repoPath, oid) {
		t.Errorf("the detached commit %s is gone", oid)
	}

	ag := f.agentWorktree(t, testAgentID)
	agOid := detachAtNewCommit(t, ag)
	agErr := subagentStop(t, f.createFlowFixture, testAgentID, ag.WorktreePath)
	if _, err := os.Stat(ag.WorktreePath); err != nil {
		t.Errorf("SubagentStop removed a worktree holding a detached commit: %v\n%s", err, agErr)
	}
	if got := f.record(t, ag).Status; got != worktree.SessionStatusActive {
		t.Errorf("SubagentStop left the record %q; want active", got)
	}
	if !commitExists(t, f.repoPath, agOid) {
		t.Errorf("the agent's detached commit %s is gone", agOid)
	}

	_, destroyErr, err := f.destroy(t, "worktree", st.SessionID)
	f.assertKeptByRule(t, st, destroyErr, err, "HEAD")
	if destroyExitCode(err) == 0 {
		t.Errorf("destroy exited 0 for a kept worktree")
	}
}

func TestHookTeardownVerdict_ADetachedCommitARefReachesGoesWithNoProofQueried(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "reached")
	passGit(t, st.WorktreePath, "checkout", "-q", "--detach", "main")
	log := loggingGit(t)

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookRemoved(t, st, stderr)

	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "ls-remote") {
		t.Errorf("a proof remote was queried:\n%s", b)
	}

	// niwa worktree destroy lets the same state go too.
	st2 := f.worktree(t, "reached-again")
	passGit(t, st2.WorktreePath, "checkout", "-q", "--detach", "main")
	_, destroyErr, err := f.destroy(t, "worktree", st2.SessionID)
	f.assertRemovedClean(t, st2, destroyErr, err)
	b, _ = os.ReadFile(log)
	if strings.Contains(string(b), "ls-remote") {
		t.Errorf("a proof remote was queried by destroy:\n%s", b)
	}
}

func TestHookTeardownVerdict_ADetachedCommitKeepsThroughALinkedInstanceDirectory(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "linked")
	detachAtNewCommit(t, st)
	link := filepath.Join(canonicalTempDir(t), "inst-link")
	if err := os.Symlink(f.root, link); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	linked := filepath.Join(link, ".niwa", "worktrees", filepath.Base(st.WorktreePath))

	stderr := f.hookRemove(t, linked)
	f.wantHookKept(t, st, stderr, "repository check: ", "HEAD")
}

func TestHookTeardownVerdict_AWorktreeGitDoesNotListKeeps(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "unlisted")
	detachAtNewCommit(t, st)
	admin := goneAdminDir(t, st.WorktreePath)
	// Point the admin directory at another path: git's listing then has no
	// entry naming this worktree, while the worktree itself still works.
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(canonicalTempDir(t), "elsewhere", ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "worktree listing has no entry")
}

func TestHookTeardownVerdict_AGoneWorktreeDirectoryEndsTheRecordWithNoGitCall(t *testing.T) {
	for _, event := range []string{"WorktreeRemove", "SubagentStop"} {
		t.Run(event, func(t *testing.T) {
			f := newHookVerdictFixture(t, "")
			var st worktree.SessionLifecycleState
			if event == "SubagentStop" {
				st = f.agentWorktree(t, testAgentID)
			} else {
				st = f.worktree(t, "gone")
			}
			admin := goneAdminDir(t, st.WorktreePath)
			if err := os.RemoveAll(st.WorktreePath); err != nil {
				t.Fatal(err)
			}
			log := loggingGit(t)

			var stderr string
			if event == "SubagentStop" {
				stderr = subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
			} else {
				stderr = f.hookRemove(t, st.WorktreePath)
			}
			if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
				t.Errorf("record status %q; want ended\n%s", got, stderr)
			}
			if strings.Contains(stderr, "niwa: kept") {
				t.Errorf("stderr has a kept line:\n%s", stderr)
			}
			if b, err := os.ReadFile(log); err == nil && len(bytes.TrimSpace(b)) > 0 {
				t.Errorf("a git call ran:\n%s", b)
			}
			if _, err := os.Stat(admin); err != nil {
				t.Errorf("the worktree's admin directory is gone: %v", err)
			}
			if out := passGitOut(t, f.repoPath, "branch", "--list", st.EffectiveBranchName()); strings.TrimSpace(out) == "" {
				t.Errorf("session branch %s is gone", st.EffectiveBranchName())
			}
		})
	}
}

func TestHookTeardownVerdict_AWorktreeDirectoryThatCantBeReadKeepsTheRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions don't bind root")
	}
	for _, event := range []string{"WorktreeRemove", "SubagentStop"} {
		t.Run(event, func(t *testing.T) {
			f := newHookVerdictFixture(t, "")
			var st worktree.SessionLifecycleState
			if event == "SubagentStop" {
				st = f.agentWorktree(t, testAgentID)
			} else {
				st = f.worktree(t, "unreadable")
			}
			parent := filepath.Dir(st.WorktreePath)
			if err := os.Chmod(parent, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

			var stderr string
			if event == "SubagentStop" {
				stderr = subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
			} else {
				stderr = f.hookRemove(t, st.WorktreePath)
			}
			if err := os.Chmod(parent, 0o755); err != nil {
				t.Fatal(err)
			}
			if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
				t.Errorf("record status %q; want active", got)
			}
			if !strings.Contains(stderr, "niwa: kept "+keptName(st)+": the worktree directory can't be read") {
				t.Errorf("stderr has no kept line naming the read error:\n%s", stderr)
			}
		})
	}
}

func TestHookTeardownVerdict_UniqueIgnoredFilesKeepAndTheDefaultLetsThemGo(t *testing.T) {
	t.Run("WorktreeRemove keeps under unique", func(t *testing.T) {
		f := newHookVerdictFixture(t, removalUnique)
		st := f.worktree(t, "unique")
		f.exclude(t, "notes.secret")
		putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
		stderr := f.hookRemove(t, st.WorktreePath)
		f.wantHookKept(t, st, stderr, "repository check: ", "notes.secret")
	})
	t.Run("SubagentStop keeps under unique", func(t *testing.T) {
		f := newHookVerdictFixture(t, removalUnique)
		st := f.agentWorktree(t, testAgentID)
		f.exclude(t, "notes.secret")
		putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
		stderr := subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
		if _, err := os.Stat(st.WorktreePath); err != nil {
			t.Errorf("SubagentStop removed the worktree: %v", err)
		}
		if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
			t.Errorf("record status %q; want active", got)
		}
		if !strings.Contains(stderr, st.WorktreePath) || !strings.Contains(stderr, "keeping worktree") {
			t.Errorf("stderr doesn't name the worktree and why:\n%s", stderr)
		}
	})
	t.Run("WorktreeRemove removes under the default", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "default")
		f.exclude(t, "notes.secret")
		putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
		stderr := f.hookRemove(t, st.WorktreePath)
		f.wantHookRemoved(t, st, stderr)
	})
}

func TestHookTeardownVerdict_UntrackedAndModifiedFilesKeepUnderTheDefault(t *testing.T) {
	for _, event := range []string{"WorktreeRemove", "SubagentStop"} {
		for _, kind := range []string{"untracked", "modified"} {
			t.Run(event+" "+kind, func(t *testing.T) {
				f := newHookVerdictFixture(t, "")
				commitNew(t, f.repoPath, "tracked.txt")
				var st worktree.SessionLifecycleState
				if event == "SubagentStop" {
					st = f.agentWorktree(t, testAgentID)
				} else {
					st = f.worktree(t, "dirty-"+kind)
				}
				if kind == "untracked" {
					putFile(t, filepath.Join(st.WorktreePath, "new.txt"), "x\n")
				} else {
					putFile(t, filepath.Join(st.WorktreePath, "tracked.txt"), "changed\n")
				}
				var stderr string
				if event == "SubagentStop" {
					stderr = subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
				} else {
					stderr = f.hookRemove(t, st.WorktreePath)
				}
				if _, err := os.Stat(st.WorktreePath); err != nil {
					t.Errorf("the worktree is gone: %v\n%s", err, stderr)
				}
				if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
					t.Errorf("record status %q; want active", got)
				}
			})
		}
	}
}

func TestHookTeardownVerdict_AWorktreeHoldingOnlyNiwasFilesIsRemoved(t *testing.T) {
	for _, removalCfg := range []string{removalUnique, ""} {
		name := "default"
		if removalCfg != "" {
			name = "unique"
		}
		t.Run("WorktreeRemove "+name, func(t *testing.T) {
			f := newHookVerdictFixture(t, removalCfg)
			st := f.worktree(t, "niwa-only")
			stderr := f.hookRemove(t, st.WorktreePath)
			f.wantHookRemoved(t, st, stderr)
		})
		t.Run("SubagentStop "+name, func(t *testing.T) {
			f := newHookVerdictFixture(t, removalCfg)
			st := f.agentWorktree(t, testAgentID)
			stderr := subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
			f.wantHookRemoved(t, st, stderr)
		})
	}
}

func TestHookTeardownVerdict_AnEditedNiwaFileKeepsUnderUnique(t *testing.T) {
	f := newHookVerdictFixture(t, removalUnique)
	st := f.worktree(t, "edited")
	// Any ignored file the baseline holds outside .niwa/.
	var target string
	for rel := range st.IgnoredFingerprints.Files {
		if !strings.HasPrefix(rel, ".niwa/") && !strings.HasSuffix(rel, "/") {
			target = rel
			break
		}
	}
	if target == "" {
		t.Skipf("the baseline holds no file outside .niwa/: %v", st.IgnoredFingerprints.Files)
	}
	if err := os.WriteFile(filepath.Join(st.WorktreePath, target), []byte("edited by the agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "repository check: ", target)
}

func TestHookTeardownVerdict_ASiblingsWorkDoesNotKeepTheEmptyWorktree(t *testing.T) {
	f := newHookVerdictFixture(t, removalUnique)
	first := f.worktree(t, "first")
	f.exclude(t, "notes.secret")
	putFile(t, filepath.Join(first.WorktreePath, "notes.secret"), "mine\n")
	oid := detachAtNewCommit(t, first)
	second := f.worktree(t, "second")

	stderr := f.hookRemove(t, second.WorktreePath)
	f.wantHookRemoved(t, second, stderr)
	if _, err := os.Stat(filepath.Join(first.WorktreePath, "notes.secret")); err != nil {
		t.Errorf("the first worktree's file is gone: %v", err)
	}
	if got := f.record(t, first).Status; got != worktree.SessionStatusActive {
		t.Errorf("first record status %q; want active", got)
	}
	if !commitExists(t, f.repoPath, oid) {
		t.Errorf("the first worktree's commit %s is gone", oid)
	}
}

func TestHookTeardownVerdict_CommitsOnTheSessionBranchLeaveTheBranchAndNoWarning(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "committed")
	oid := commitNew(t, st.WorktreePath, "work.txt")

	stderr := f.hookRemove(t, st.WorktreePath)
	if strings.Contains(stderr, "niwa: kept") || strings.Contains(stderr, "warning") {
		t.Errorf("stderr has a kept line or a warning:\n%s", stderr)
	}
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree still on disk (stat err %v)", err)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
		t.Errorf("record status %q; want ended", got)
	}
	if got := strings.TrimSpace(passGitOut(t, f.repoPath, "rev-parse", st.EffectiveBranchName())); got != oid {
		t.Errorf("session branch at %q; want the commit %s", got, oid)
	}
}
