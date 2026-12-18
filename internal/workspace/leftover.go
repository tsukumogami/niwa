package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A half-removed leftover is what a removal that stopped at its last steps
// leaves: instance.json is gone and the directory is not, so the directory
// holds nothing but an empty .niwa/. It has no marker, so EnumerateInstances
// never returns it and no LoadState caller sees it; EnumerateLeftovers is the
// one reader that does. A directory with nothing in it at all is not a
// leftover: a create claims its directory with a mkdir and may not have
// written anything yet, and niwa can't show it started anything there.

// IsLeftoverShape reports whether dir is a real directory, never a symlink,
// holding exactly one entry, a real directory named .niwa that is empty.
// It checks the shape only; whether a create is still building the
// directory is the lock's to say (see IsLeftover).
func IsLeftoverShape(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != StateDir {
		return false
	}
	ninfo, err := os.Lstat(filepath.Join(dir, StateDir))
	if err != nil || !ninfo.IsDir() || ninfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	inner, err := os.ReadDir(filepath.Join(dir, StateDir))
	return err == nil && len(inner) == 0
}

// IsLeftover reports whether dir is a half-removed leftover: the shape
// IsLeftoverShape reads and its instance lock free. A create takes the lock
// before it first writes under .niwa/, so a directory a create is still
// building fails the lock test.
func IsLeftover(dir string) bool {
	if !IsLeftoverShape(dir) {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	release, err := TryFileLock(InstanceLockPath(home, dir), "")
	if err != nil {
		// Held means a create or a removal is running; unsupported means the
		// lock can't say, and then the shape alone isn't enough to act on.
		return false
	}
	release()
	return IsLeftoverShape(dir)
}

// EnumerateLeftovers returns the half-removed leftovers directly under
// workspaceRoot, sorted: directories that pass IsLeftover. The names niwa
// keeps for itself (.niwa and every name starting .niwa-) and names that
// aren't valid instance names are skipped, as EnumerateInstances does.
func EnumerateLeftovers(workspaceRoot string) ([]string, error) {
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("reading workspace root: %w", err)
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == StateDir || strings.HasPrefix(name, StateDir+"-") || !ValidName(name) {
			continue
		}
		dir := filepath.Join(workspaceRoot, name)
		if IsLeftover(dir) {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out, nil
}
