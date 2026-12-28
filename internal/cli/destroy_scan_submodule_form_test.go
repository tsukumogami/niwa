package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The forms a submodule's repository can have in which a clean, pushed one has no
// finding. Each has to have one for work.
func TestDestroyScanSubmodule_FormsWithNoFindingWhenClean(t *testing.T) {
	config := func(t *testing.T, s scanSubmodules, gitDir string, args ...string) {
		t.Helper()
		passGit(t, s.root, append([]string{"config", "--file", filepath.Join(gitDir, "config")}, args...)...)
	}
	store := func(s scanSubmodules) string { return filepath.Join(s.clone, ".git", "modules", "sub") }
	for _, c := range []struct {
		name string
		// shape gives the submodule its form, and returns the folder work is put in.
		shape func(t *testing.T, s scanSubmodules) string
	}{
		{"a submodule of a linked worktree", func(t *testing.T, s scanSubmodules) string {
			side := filepath.Join(s.root, "alpha", "side")
			passGit(t, s.clone, "worktree", "add", "-q", "--detach", side)
			passGit(t, side, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
			return filepath.Join(side, "sub")
		}},
		{"a worktree of its own, with worktree configuration on", func(t *testing.T, s scanSubmodules) string {
			config(t, s, store(s), "--unset", "core.worktree")
			config(t, s, store(s), "extensions.worktreeConfig", "true")
			own := filepath.Join(s.root, "alpha", "own")
			passGit(t, s.sub, "worktree", "add", "-q", "--detach", own)
			return own
		}},
		{"core.worktree is absolute", func(t *testing.T, s scanSubmodules) string {
			config(t, s, store(s), "core.worktree", s.sub)
			return s.sub
		}},
		{"core.worktree isn't set", func(t *testing.T, s scanSubmodules) string {
			config(t, s, store(s), "--unset", "core.worktree")
			return s.sub
		}},
		{"moved with git mv", func(t *testing.T, s scanSubmodules) string {
			passGit(t, s.clone, "mv", "sub", "moved")
			passGit(t, s.clone, "commit", "-q", "-m", "move sub")
			passGit(t, s.clone, "push", "-q", "origin", "HEAD:main")
			return filepath.Join(s.clone, "moved")
		}},
		{"its repository is its own .git folder", func(t *testing.T, s scanSubmodules) string {
			// nested has no submodule of its own, whose .git file would have to follow.
			gitDir := filepath.Join(s.nested, ".git")
			if err := os.Remove(gitDir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(store(s), "modules", "nested"), gitDir); err != nil {
				t.Fatal(err)
			}
			config(t, s, gitDir, "--unset", "core.worktree")
			return s.nested
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Run("clean", func(t *testing.T) {
				s := newScanSubmodules(t)
				c.shape(t, s)
				if got := s.scan(t); len(got) != 0 {
					t.Errorf("findings %q, want none", got)
				}
			})
			for _, w := range scanWork {
				t.Run(w.name, func(t *testing.T) {
					s := newScanSubmodules(t)
					w.put(t, c.shape(t, s))
					got := s.scan(t)
					for _, f := range got {
						if strings.Contains(f, "|"+string(w.kind)+"|") {
							return
						}
					}
					t.Errorf("findings %q; want one of kind %s", got, w.kind)
				})
			}
		})
	}
}
