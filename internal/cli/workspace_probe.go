package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
)

// probeWorkspaceRoot says what a registered workspace root holds, as one of
// the row states: ok, root-missing, root-unreadable, mid-refresh or
// not-a-workspace. It is the one root probe every command that reads the
// registry uses.
//
// It only looks: os.Stat and os.ReadDir, nothing else. It never calls
// config.Discover, takes no lock, writes nothing and renames nothing, so a
// root left mid-refresh (no .niwa/workspace.toml, .niwa.prev/workspace.toml
// present) is reported and left exactly as it was found.
func probeWorkspaceRoot(root string) string {
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return clidoc.RowRootMissing
		}
		return clidoc.RowRootUnreadable
	}
	if !info.IsDir() {
		return clidoc.RowNotAWorkspace
	}
	if _, err := os.ReadDir(root); err != nil {
		return clidoc.RowRootUnreadable
	}

	present, err := probeConfigFile(filepath.Join(root, config.ConfigDir, config.ConfigFile))
	if err != nil {
		return clidoc.RowRootUnreadable
	}
	if present {
		return clidoc.RowOK
	}
	prev, err := probeConfigFile(filepath.Join(root, config.ConfigDir+config.PrevSuffix, config.ConfigFile))
	if err != nil {
		return clidoc.RowRootUnreadable
	}
	if prev {
		return clidoc.RowMidRefresh
	}
	return clidoc.RowNotAWorkspace
}

// probeConfigFile reports whether path is there and isn't a directory. A path
// that doesn't exist, or whose parent isn't a directory, is absent; any other
// stat failure is an error, since the probe can't tell what the root holds.
func probeConfigFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}
