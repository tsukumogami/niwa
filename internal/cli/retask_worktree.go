package cli

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// workerWorktree returns the niwa worktree under instance that the worker's
// transcript shows it last running in, or "" when it can't tell or the worker
// wasn't in one (#676). A wake runs in the directory the transcript belongs
// to, most often the instance root, so a worker that was working in a
// worktree can come back outside it; retask then names the worktree in the
// task.
//
// The transcript's last cwd is the session's own record of where it ran, and
// any process running as the user can write it, so it is never used as it
// stands: it names a worktree only when niwa's lifecycle records for the
// instance hold an active worktree, directly under the instance's worktrees
// directory and passing the same checks teardown applies, whose directory
// exists and holds the cwd at or beneath it, both compared with symlinks
// resolved. A record made by niwa worktree create carries no Claude session
// id, so the records are matched by path, not by session.
func workerWorktree(instance, transcript string) string {
	cwd, err := sources.ReadLastCwd(transcript)
	if err != nil || cwd == "" || !filepath.IsAbs(cwd) {
		return ""
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	worktrees, err := filepath.EvalSymlinks(filepath.Join(instance, ".niwa", "worktrees"))
	if err != nil {
		return ""
	}
	states, err := worktree.ListSessionLifecycleStates(filepathJoinSessions(instance))
	if err != nil {
		return ""
	}
	for _, st := range states {
		p := st.WorktreePath
		if st.Status != worktree.SessionStatusActive || p == "" || strings.ContainsFunc(p, unicode.IsControl) {
			continue
		}
		if worktree.ValidateRecordFields(instance, p, st.EffectiveBranchName()) != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil || filepath.Dir(real) != worktrees {
			continue
		}
		if info, err := os.Stat(real); err != nil || !info.IsDir() {
			continue
		}
		if realCwd == real || strings.HasPrefix(realCwd, real+string(filepath.Separator)) {
			return p
		}
	}
	return ""
}

// worktreeNote is the line put ahead of a woken worker's task when its last
// turns ran in the niwa worktree at path and the wake starts in wakeDir,
// outside it. It points at env -C rather than EnterWorktree, which refuses a
// niwa worktree. The path in the command is shell-quoted, so the worker can
// run it as written whatever the path holds.
func worktreeNote(path, instance, wakeDir string) string {
	where := "at the instance root"
	if wakeDir != filepath.Clean(instance) {
		where = "in " + wakeDir
	}
	return "Before this stop you were working in the niwa worktree " + path +
		". This session resumes " + where + ", so run your commands in that worktree, for example with env -C " +
		shellword.Token(path) + " <command>.\n\n"
}
