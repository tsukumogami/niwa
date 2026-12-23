package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/worktree"
)

// The hook teardown releases a worktree's attach lock only when the session
// record's worktree path is absolute, passes the record check worktree
// removal applies, and reaches the lock with no symbolic link below the
// instance root. Any other record keeps every lock where it is and says so on
// stderr. Every directory, link and lock here is under t.TempDir().

// refusedLockLine is the warning a refused release prints for session id.
func refusedLockLine(id string) string {
	return "niwa: warning: not releasing attach lock for session " + id + ": "
}

// setHookRecordPath rewrites session id's record to carry path as its
// worktree path.
func setHookRecordPath(t *testing.T, f *createFlowFixture, id, path string) {
	t.Helper()
	got, err := worktree.ReadSessionLifecycleState(f.sessionsDir, id)
	if err != nil {
		t.Fatal(err)
	}
	got.WorktreePath = path
	if err := worktree.WriteSessionLifecycleState(f.sessionsDir, got); err != nil {
		t.Fatal(err)
	}
}

// plantLock writes a live attach lock, held by this process, under dir and
// returns the lock's path.
func plantLock(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	start, _ := worktree.PIDStartTime(pid)
	if err := worktree.WriteAttachState(dir, worktree.AttachState{
		V: 1, OwnerPID: pid, OwnerStartTime: start,
		StartedAt: time.Now().UTC().Format(time.RFC3339), LockPath: ".niwa/attach.lock",
	}); err != nil {
		t.Fatal(err)
	}
	return worktree.AttachStatePath(dir)
}

// assertLockKept fails when the file at lock is gone.
func assertLockKept(t *testing.T, lock string) {
	t.Helper()
	if _, err := os.Lstat(lock); err != nil {
		t.Errorf("attach lock %s was deleted: %v", lock, err)
	}
}

// assertRefusedLine fails unless out carries the refused-release warning for
// id exactly once.
func assertRefusedLine(t *testing.T, out, id string) {
	t.Helper()
	if c := strings.Count(out, refusedLockLine(id)); c != 1 {
		t.Errorf("stderr has %d lines %q, want 1:\n%s", c, refusedLockLine(id), out)
	}
}

// runTeardown runs the hook teardown for id as event and returns its stderr.
func runTeardown(t *testing.T, f *createFlowFixture, id, event string) string {
	t.Helper()
	var buf bytes.Buffer
	teardownHookSession(&buf, f.root, id, event)
	return buf.String()
}

// newLockFixture builds an instance with one hook-made worktree.
func newLockFixture(t *testing.T) (*createFlowFixture, worktree.SessionLifecycleState) {
	t.Helper()
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	return f, createViaHook(t, f, "locked")
}

// TestHookTeardownLock_OutsideDirWorktreeRemove is the reported case: a
// record naming a directory outside the instance, reached through the
// WorktreeRemove handler, must not delete the lock there.
func TestHookTeardownLock_OutsideDirWorktreeRemove(t *testing.T) {
	f, st := newLockFixture(t)
	outside := canonicalTempDir(t)
	lock := plantLock(t, outside)
	setHookRecordPath(t, f, st.SessionID, outside)

	_, out, err := runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
		"hook_event_name": "WorktreeRemove",
		"session_id":      "claude-sid",
		"worktree_path":   outside,
	}))
	if err != nil {
		t.Fatalf("WorktreeRemove must exit 0: %v\nstderr:\n%s", err, out)
	}
	assertLockKept(t, lock)
	assertRefusedLine(t, out, st.SessionID)
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("outside directory removed: %v", err)
	}
	if _, err := os.Stat(st.WorktreePath); err != nil {
		t.Errorf("instance worktree removed: %v", err)
	}
}

// TestHookTeardownLock_OutsideDirSubagentStop covers the same record on
// SubagentStop. The SubagentStop handler only reaches the teardown for a
// worktree that holds the payload's cwd inside the instance, so an outside
// record never reaches it from the handler; the teardown itself, run as
// SubagentStop, refuses it too.
func TestHookTeardownLock_OutsideDirSubagentStop(t *testing.T) {
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	commitGitignore(t, f, "build/\n")
	st := createAgentWorktree(t, f, testAgentID, "")
	outside := canonicalTempDir(t)
	lock := plantLock(t, outside)
	setHookRecordPath(t, f, st.SessionID, outside)

	out := subagentStop(t, f, testAgentID, outside)
	assertLockKept(t, lock)
	if strings.Contains(out, "attach lock") {
		t.Errorf("SubagentStop for an outside cwd touched the attach lock:\n%s", out)
	}

	out = runTeardown(t, f, st.SessionID, hookEventSubagentStop)
	assertLockKept(t, lock)
	assertRefusedLine(t, out, st.SessionID)
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("outside directory removed: %v", err)
	}
	if _, err := os.Stat(st.WorktreePath); err != nil {
		t.Errorf("instance worktree removed: %v", err)
	}
}

// TestHookTeardownLock_MalformedPaths: an empty, a relative and a `..`
// recorded path each keep any lock and warn.
func TestHookTeardownLock_MalformedPaths(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		f, st := newLockFixture(t)
		// An empty path would name .niwa/attach.state under the process's
		// working directory.
		cwd := canonicalTempDir(t)
		lock := plantLock(t, cwd)
		t.Chdir(cwd)
		setHookRecordPath(t, f, st.SessionID, "")

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, lock)
		assertRefusedLine(t, out, st.SessionID)
	})
	t.Run("relative", func(t *testing.T) {
		f, st := newLockFixture(t)
		cwd := canonicalTempDir(t)
		lock := plantLock(t, filepath.Join(cwd, "rel"))
		t.Chdir(cwd)
		setHookRecordPath(t, f, st.SessionID, "rel")

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, lock)
		assertRefusedLine(t, out, st.SessionID)
	})
	t.Run("dotdot", func(t *testing.T) {
		f, st := newLockFixture(t)
		// The path names the instance's own worktree, spelled through "..".
		lock := plantLock(t, st.WorktreePath)
		dotted := st.WorktreePath + "/../" + filepath.Base(st.WorktreePath)
		setHookRecordPath(t, f, st.SessionID, dotted)

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, lock)
		assertRefusedLine(t, out, st.SessionID)
	})
}

// TestHookTeardownLock_Links: a linked worktrees directory, a linked .niwa
// directory and a linked attach.state, each pointing outside the instance,
// keep the outside file and warn.
func TestHookTeardownLock_Links(t *testing.T) {
	t.Run("worktrees directory", func(t *testing.T) {
		f, st := newLockFixture(t)
		wtRoot := filepath.Dir(st.WorktreePath)
		moved := filepath.Join(canonicalTempDir(t), "worktrees")
		if err := os.Rename(wtRoot, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, wtRoot); err != nil {
			t.Fatal(err)
		}
		lock := plantLock(t, filepath.Join(moved, filepath.Base(st.WorktreePath)))

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, lock)
		assertRefusedLine(t, out, st.SessionID)
	})
	t.Run("niwa directory", func(t *testing.T) {
		f, st := newLockFixture(t)
		outside := canonicalTempDir(t)
		lock := plantLock(t, outside)
		niwaDir := filepath.Join(st.WorktreePath, ".niwa")
		if err := os.RemoveAll(niwaDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, ".niwa"), niwaDir); err != nil {
			t.Fatal(err)
		}

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, lock)
		assertRefusedLine(t, out, st.SessionID)
	})
	t.Run("attach.state", func(t *testing.T) {
		f, st := newLockFixture(t)
		outside := canonicalTempDir(t)
		target := plantLock(t, outside)
		link := worktree.AttachStatePath(st.WorktreePath)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}

		out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
		assertLockKept(t, target)
		assertLockKept(t, link)
		assertRefusedLine(t, out, st.SessionID)
	})
}

// TestHookTeardownLock_MissingLockIsSilent: a valid path with no lock
// prints nothing about the lock and the worktree is removed.
func TestHookTeardownLock_MissingLockIsSilent(t *testing.T) {
	f, st := newLockFixture(t)
	if _, err := os.Lstat(worktree.AttachStatePath(st.WorktreePath)); !os.IsNotExist(err) {
		t.Fatalf("fixture worktree already holds a lock: %v", err)
	}

	out := runTeardown(t, f, st.SessionID, hookEventWorktreeRemove)
	if strings.Contains(out, "attach lock") {
		t.Errorf("a missing lock printed a line:\n%s", out)
	}
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree still present: %v\nstderr:\n%s", err, out)
	}
}

// TestHookTeardownLock_ValidLockReleased: a valid in-instance worktree held by
// its own agent's live lock is released and removed, as before.
func TestHookTeardownLock_ValidLockReleased(t *testing.T) {
	f, st := newLockFixture(t)
	lock := plantLock(t, st.WorktreePath)

	_, out, err := runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
		"hook_event_name": "WorktreeRemove",
		"session_id":      "claude-sid",
		"worktree_path":   st.WorktreePath,
	}))
	if err != nil {
		t.Fatalf("WorktreeRemove must exit 0: %v\nstderr:\n%s", err, out)
	}
	if strings.Contains(out, "attach lock") {
		t.Errorf("a valid release printed a line:\n%s", out)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Errorf("lock still present: %v", err)
	}
	got, err := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
	if err != nil || got.Status != worktree.SessionStatusEnded {
		t.Errorf("status = %q (%v), want ended\nstderr:\n%s", got.Status, err, out)
	}
	if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
		t.Errorf("worktree still present: %v", err)
	}
}
