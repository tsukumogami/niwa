package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// noticeWorktreeSwitch tells a Claude Code session that ran `niwa worktree
// create` from inside a worktree that it has to switch before it can use the
// new one: Claude Code isolates a session in the worktree it works in, and
// refuses git commands aimed at another checkout. The caller passes stderr,
// so stdout stays as scripts read it. Nothing is printed outside Claude Code,
// where nothing isolates the shell, or from a directory that isn't in a
// linked worktree.
func noticeWorktreeSwitch(w io.Writer, created string) {
	if os.Getenv("CLAUDECODE") == "" {
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	current := linkedWorktreeRoot(cwd)
	if current == "" {
		return
	}
	fmt.Fprintf(w, "niwa: note: this session is in the worktree %s and can't work in the new one until it switches. "+
		"Leave this one with ExitWorktree, then call EnterWorktree with the path %s; "+
		"Claude Code may ask a person to approve the move. "+
		"If the session can't switch, start another one in that directory.\n", current, created)
}

// linkedWorktreeRoot is the root of the linked git worktree dir is in, or ""
// when the nearest .git above it is a clone's directory, a submodule's file,
// or missing.
func linkedWorktreeRoot(dir string) string {
	for {
		dotGit := filepath.Join(dir, ".git")
		if info, err := os.Lstat(dotGit); err == nil {
			if !info.Mode().IsRegular() {
				return ""
			}
			b, err := os.ReadFile(dotGit)
			if err != nil {
				return ""
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
			if !ok || filepath.Base(filepath.Dir(target)) != "worktrees" {
				return ""
			}
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
