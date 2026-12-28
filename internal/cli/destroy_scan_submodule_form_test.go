package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The scan can't tell which files are a submodule's when its repository names another
// folder, or when two folders name its repository. It has a finding, clean or not.
func TestDestroyScanSubmodule_FormsWithAFindingEvenWhenClean(t *testing.T) {
	for _, c := range []struct {
		name  string
		shape func(t *testing.T, s scanSubmodules, other string)
	}{
		{"core.worktree names another folder", func(t *testing.T, s scanSubmodules, other string) {
			passGit(t, s.root, "config", "--file", filepath.Join(s.clone, ".git", "modules", "sub", "config"), "core.worktree", other)
		}},
		{"two folders name its repository", func(t *testing.T, s scanSubmodules, other string) {
			writeTestFile(t, filepath.Join(other, ".git"), "gitdir: "+filepath.Join(s.clone, ".git", "modules", "sub")+"\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScanSubmodules(t)
			other := filepath.Join(s.root, "alpha", "other")
			if err := os.MkdirAll(other, 0o755); err != nil {
				t.Fatal(err)
			}
			c.shape(t, s, other)
			if got, err := s.tryScan(t); err == nil && len(got) == 0 {
				t.Error("no finding; want one")
			} else {
				t.Logf("findings %q, error %v", got, err)
			}
		})
	}
}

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
		{"its own .git folder, moved by absorbgitdirs", func(t *testing.T, s scanSubmodules) string {
			gitDir, stored := filepath.Join(s.nested, ".git"), filepath.Join(store(s), "modules", "nested")
			if err := os.Remove(gitDir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(stored, gitDir); err != nil {
				t.Fatal(err)
			}
			config(t, s, gitDir, "--unset", "core.worktree")
			passGit(t, s.sub, "submodule", "absorbgitdirs", "nested")
			if _, err := os.Stat(stored); err != nil {
				t.Fatal(err)
			}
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
