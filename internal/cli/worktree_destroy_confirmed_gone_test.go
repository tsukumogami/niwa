package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/worktree"
)

// A non-forced destroy of an active record whose worktree directory is
// confirmed gone (os.Lstat answers not-exist) ends the record with no git call:
// the session branch and the worktree admin directory stay as they were.
func TestWorktreeDestroy_ConfirmedGoneIsRemovedWithoutForce(t *testing.T) {
	f := newCreateFlowFixture(t)
	goneIsolatedHome(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	st := createViaHook(t, f, "confirmed-gone")
	branch := st.EffectiveBranchName()
	admin := goneAdminDir(t, st.WorktreePath)
	tip := gitIn(t, f.repoPath, "rev-parse", "refs/heads/"+branch)
	if err := os.RemoveAll(st.WorktreePath); err != nil {
		t.Fatal(err)
	}

	log := goneLoggingGit(t)
	sessionDestroyForce = false
	cmd, out, errb := newCallerCmd()
	err := destroyOneWorktree(cmd, f.root, st.SessionID)
	lines := goneLogLines(t, log)

	if err != nil {
		t.Errorf("confirmed gone is removed with exit 0, got %v\nstderr:\n%s", err, errb.String())
	}
	if status := goneRecordStatus(t, f, st); status != worktree.SessionStatusEnded {
		t.Errorf("confirmed gone is removed: the record reads %q, want ended", status)
	}
	if !strings.Contains(out.String(), "session: destroyed") {
		t.Errorf("stdout lacks the destroyed line:\n%s", out.String())
	}
	if got := gitIn(t, f.repoPath, "rev-parse", "refs/heads/"+branch); got != tip {
		t.Errorf("branch %s moved to %s, want %s", branch, got, tip)
	}
	if _, serr := os.Stat(admin); serr != nil {
		t.Errorf("admin dir %s is gone: %v", admin, serr)
	}
	// goneLogLines returns one empty line when git was never called.
	if len(lines) > 0 && lines[0] != "" {
		t.Errorf("confirmed gone ran git:\n%s", strings.Join(lines, "\n"))
	}
}

// Any Lstat error other than not-exist keeps the record, names the read
// error and exits non-zero.
func TestWorktreeDestroy_UnreadableWorktreePathIsKept(t *testing.T) {
	f := newCreateFlowFixture(t)
	goneIsolatedHome(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	st := createViaHook(t, f, "unreadable")
	parent := filepath.Dir(st.WorktreePath)
	goneUnreadable(t, parent, 0o000)
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	sessionDestroyForce = false
	cmd, out, errb := newCallerCmd()
	err := destroyOneWorktree(cmd, f.root, st.SessionID)

	if goneExitCode(err) != 1 {
		t.Errorf("unreadable is kept with exit 1, got %v", err)
	}
	if !strings.Contains(errb.String(), "niwa: kept ") || !strings.Contains(errb.String(), "can't be read") {
		t.Errorf("stderr lacks a kept line naming the read error:\n%s", errb.String())
	}
	if strings.Contains(out.String(), "session: destroyed") {
		t.Errorf("stdout says destroyed:\n%s", out.String())
	}
	_ = os.Chmod(parent, 0o755)
	if status := goneRecordStatus(t, f, st); status != worktree.SessionStatusActive {
		t.Errorf("unreadable is kept: the record reads %q, want active", status)
	}
}
