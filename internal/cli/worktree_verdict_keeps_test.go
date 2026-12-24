package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// Every removal keeps a worktree, with a reason, when the verdict can't be
// reached. Each fixture here is built under t.TempDir() (isolateHome points
// HOME, the XDG directories and niwa's home lookup there too), so nothing
// runs against a real path.

// failingGit puts a git on PATH, in a directory outside the workspace root,
// that prints msg on stderr and exits 1 for every call. The removal
// environment drops PATH entries inside the workspace root, so the stub has
// to sit elsewhere to be the git the verdict runs.
func failingGit(t *testing.T, msg string) {
	t.Helper()
	dir := canonicalTempDir(t)
	script := "#!/bin/sh\necho '" + msg + "' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// unreadableConfig makes the workspace configuration unreadable.
func unreadableConfig(t *testing.T, f *verdictFixture) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permissions don't bind root")
	}
	p := sessionlist.WorkspaceConfigPath(f.ws)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
}

func TestWorktreeVerdictKeeps_AnUnreadableConfigurationKeepsOnEveryRemoval(t *testing.T) {
	const want = "the workspace configuration can't be read"

	t.Run("destroy", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "cfg-destroy")
		unreadableConfig(t, f)
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		if err == nil || destroyExitCode(err) == 0 {
			t.Errorf("destroy = %v; want a non-zero exit\nstderr:\n%s", err, stderr)
		}
		if !strings.Contains(stderr, "niwa: kept "+keptName(st)+": "+want) {
			t.Errorf("stderr has no kept line naming the unreadable configuration:\n%s", stderr)
		}
		if _, serr := os.Stat(st.WorktreePath); serr != nil {
			t.Errorf("the kept worktree is gone: %v", serr)
		}
		if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
			t.Errorf("record status %q; want active", got)
		}
	})

	t.Run("WorktreeRemove", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "cfg-remove")
		unreadableConfig(t, f)
		stderr := f.hookRemove(t, st.WorktreePath)
		f.wantHookKept(t, st, stderr, want)
	})

	t.Run("SubagentStop", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.agentWorktree(t, testAgentID)
		unreadableConfig(t, f)
		stderr := subagentStop(t, f.createFlowFixture, testAgentID, st.WorktreePath)
		f.wantHookKept(t, st, stderr, want)
	})

	t.Run("failed-setup rollback", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "cfg-rollback")
		unreadableConfig(t, f)
		cause := os.ErrInvalid
		err := reconcileFailedHookCreate(&bytes.Buffer{}, f.root, st.SessionID, cause, nil)
		if err == nil || !strings.Contains(err.Error(), "(the worktree was kept: "+want) {
			t.Fatalf("error %v; want the worktree was kept naming the unreadable configuration", err)
		}
		if _, serr := os.Stat(st.WorktreePath); serr != nil {
			t.Errorf("the kept worktree is gone: %v", serr)
		}
		if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
			t.Errorf("record status %q; want active", got)
		}
	})
}

func TestWorktreeVerdictKeeps_AFailingGitKeepsWithTheRepositoryCheckForm(t *testing.T) {
	const gitFailure = "fatal: git is broken for this test"

	t.Run("destroy", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "git-destroy")
		failingGit(t, gitFailure)
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "git is broken for this test")
	})

	t.Run("WorktreeRemove", func(t *testing.T) {
		f := newHookVerdictFixture(t, "")
		st := f.worktree(t, "git-remove")
		failingGit(t, gitFailure)
		stderr := f.hookRemove(t, st.WorktreePath)
		f.wantHookKept(t, st, stderr, "repository check: ", "git is broken for this test")
	})
}

func TestWorktreeVerdictKeeps_AnExpiredDeadlineKeepsAndNamesTheDeadlineUsed(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "slow")

	// A git that outlasts the shortened deadline.
	dir := canonicalTempDir(t)
	real := realGit(t)
	script := "#!/bin/sh\nsleep 5\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	prev := worktreeVerdictDeadline
	worktreeVerdictDeadline = 300 * time.Millisecond
	t.Cleanup(func() { worktreeVerdictDeadline = prev })

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "the worktree's verdict timed out after 300ms")
}

// An unreadable session record keeps the worktree on disk: teardown names
// the read error and calls neither DestroySession nor git, and the record and
// branch stay as they were.
func TestHookTeardownVerdict_AnUnreadableSessionRecordKeepsTheWorktree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions don't bind root")
	}
	for _, name := range []string{"WorktreeRemove", "SubagentStop"} {
		isAgent := name == "SubagentStop"
		t.Run(name, func(t *testing.T) {
			f := newHookVerdictFixture(t, "")
			var st worktree.SessionLifecycleState
			if isAgent {
				st = f.agentWorktree(t, testAgentID)
			} else {
				st = f.worktree(t, "bad-record")
			}
			rec := filepath.Join(f.sessionsDir, st.SessionID+".json")
			before, err := os.ReadFile(rec)
			if err != nil {
				t.Fatal(err)
			}
			// The hooks find the session by listing records, so they would
			// stop before teardown on an unreadable one; teardownHookSession
			// is what both run once the session is found, and the read it
			// makes is the one that fails here.
			if err := os.Chmod(rec, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(rec, 0o644) })
			log := loggingGit(t)

			event := hookEventWorktreeRemove
			if isAgent {
				event = hookEventSubagentStop
			}
			var errBuf bytes.Buffer
			teardownHookSession(&errBuf, f.root, st.SessionID, event)
			stderr := errBuf.String()
			_ = os.Chmod(rec, 0o644)

			gitLog, _ := os.ReadFile(log)
			if _, serr := os.Stat(st.WorktreePath); serr != nil {
				t.Errorf("the worktree is gone: %v", serr)
			}
			after, _ := os.ReadFile(rec)
			if !bytes.Equal(before, after) {
				t.Errorf("the session record changed")
			}
			if out := passGitOut(t, f.repoPath, "branch", "--list", st.EffectiveBranchName()); strings.TrimSpace(out) == "" {
				t.Errorf("session branch %s is gone", st.EffectiveBranchName())
			}
			if !strings.Contains(stderr, "keeping the worktree of session "+st.SessionID) || !strings.Contains(stderr, "permission denied") {
				t.Errorf("stderr has no line naming the read error:\n%s", stderr)
			}
			if len(bytes.TrimSpace(gitLog)) > 0 {
				t.Errorf("a git call ran:\n%s", gitLog)
			}
		})
	}
}

// An already-ended record stays the silent no-op it is today.
func TestHookTeardownVerdict_AnEndedRecordIsStillASilentNoOp(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "ended")
	if _, _, err := f.destroy(t, "worktree", "--force", st.SessionID); err != nil {
		t.Fatal(err)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
		t.Fatalf("record status %q; want ended", got)
	}
	var stderr bytes.Buffer
	teardownHookSession(&stderr, f.root, st.SessionID, hookEventWorktreeRemove)
	if stderr.Len() != 0 {
		t.Errorf("an ended record printed %q", stderr.String())
	}
}

// A kept line carries no control character, whatever a file name holds.
func TestWorktreeVerdictKeeps_AControlCharacterInAFileNameIsRemovedFromTheKeptLine(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "control")
	putFile(t, filepath.Join(st.WorktreePath, "bad\x1b[31mname\x07.txt"), "mine\n")

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "repository check: ")
	for _, l := range strings.Split(stderr, "\n") {
		if !strings.HasPrefix(l, "niwa: kept ") {
			continue
		}
		for _, r := range l {
			if r < 0x20 || r == 0x7f {
				t.Errorf("kept line %q holds the control character %q", l, r)
			}
		}
		if !strings.Contains(l, "name") {
			t.Errorf("kept line %q lost the file name", l)
		}
	}
}

// A worktree whose HEAD is detached at a commit no local ref reaches, in a
// clone whose remote URL was edited to another host, is kept and no network
// call is made.
func TestWorktreeVerdictKeeps_AnEditedRemoteURLKeepsWithNoNetworkCall(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "edited-remote")
	detachAtNewCommit(t, st)
	passGit(t, f.repoPath, "remote", "set-url", "origin", "https://other.invalid/elsewhere/myrepo.git")
	log := loggingGit(t)

	stderr := f.hookRemove(t, st.WorktreePath)
	f.wantHookKept(t, st, stderr, "repository check: ", "remote not recognized")
	b, _ := os.ReadFile(log)
	for _, banned := range []string{"ls-remote", " fetch ", " clone ", "other.invalid"} {
		if strings.Contains(string(b), banned) {
			t.Errorf("git was called with %q:\n%s", banned, b)
		}
	}

	_, destroyErr, err := f.destroy(t, "worktree", st.SessionID)
	f.assertKeptByRule(t, st, destroyErr, err, "remote not recognized")
	b, _ = os.ReadFile(log)
	for _, banned := range []string{"ls-remote", " fetch ", " clone ", "other.invalid"} {
		if strings.Contains(string(b), banned) {
			t.Errorf("destroy called git with %q:\n%s", banned, b)
		}
	}
}

// keep is the verdict's own contract: a deadline already past keeps with the
// timed-out reason, naming the deadline passed in.
func TestWorktreeVerdictKeeps_ADeadlineAlreadyPastKeeps(t *testing.T) {
	f := newHookVerdictFixture(t, "")
	st := f.worktree(t, "past")
	var out bytes.Buffer
	swept, done, reason := worktreeVerdict(&out, f.root, st, recordedFingerprints(st), time.Nanosecond)
	done()
	if swept != nil {
		t.Fatalf("a worktree was released to removal past its deadline")
	}
	if !strings.Contains(reason, "timed out after 1ns") {
		t.Errorf("reason %q does not name the deadline used", reason)
	}
}
