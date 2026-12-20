package gate

import (
	"os"
	"path/filepath"
)

// RepoRoot returns the root of the git repository holding dir: the nearest
// directory at or above it with a .git entry (a directory, or the file a
// worktree or submodule has). It returns "" for a relative dir or one in no
// repository. A relative [gate] sourced_keeps_dir entry names a file there.
func RepoRoot(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	d := filepath.Clean(dir)
	for {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}
