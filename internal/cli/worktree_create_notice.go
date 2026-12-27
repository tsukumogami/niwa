package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellword"
)

// noticeWorktreeSwitch tells a Claude Code session that ran `niwa worktree
// create` from inside a worktree how to use the new one: Claude Code isolates
// a session in a worktree it entered, and refuses git commands aimed at
// another checkout. niwa can't tell such a session from one that only cd'd
// there, so the notice is a condition. It doesn't offer EnterWorktree with
// the new path, which fails for a session launched at an instance root
// (#508). The caller passes stderr, so stdout stays as scripts read it.
// Nothing is printed outside Claude Code, where nothing isolates the shell,
// or from a directory that isn't in a linked worktree.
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
	fmt.Fprintf(w, "niwa: note: if this session is isolated in %s, it can't run git in the new worktree until it leaves with ExitWorktree, action \"keep\" (\"remove\" deletes the worktree it leaves).\n"+
		"Then run commands in the new one with env -C %s <command>, or start another session there.\n"+
		"To edit files in another repo, call EnterWorktree with the name <repo>/<slug> instead: it makes its own worktree, so this one isn't needed.\n", current, shellword.Token(created))
}

// linkedWorktreeRoot is the root of the linked git worktree dir is in, or ""
// when the nearest .git above it is a clone's directory, a submodule's file,
// or missing. Git puts a commondir file in a linked worktree's directory and
// none in a submodule's.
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
			if !ok {
				return ""
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			if _, err := os.Stat(filepath.Join(target, "commondir")); err != nil {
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
