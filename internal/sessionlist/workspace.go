package sessionlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ProbeWorkspaceRoot says what a registered workspace root holds, as one of
// the row states: ok, root-missing, root-unreadable, mid-refresh or
// not-a-workspace. It is the one root probe every command that reads the
// registry uses.
//
// It only looks: os.Stat and os.ReadDir, nothing else. It never calls
// config.Discover, takes no lock, writes nothing and renames nothing, so a
// root left mid-refresh (no .niwa/workspace.toml, .niwa.prev/workspace.toml
// present) is reported and left exactly as it was found.
func ProbeWorkspaceRoot(root string) string {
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

	present, err := ProbeConfigFile(filepath.Join(root, config.ConfigDir, config.ConfigFile))
	if err != nil {
		return clidoc.RowRootUnreadable
	}
	if present {
		return clidoc.RowOK
	}
	prev, err := ProbeConfigFile(filepath.Join(root, config.ConfigDir+config.PrevSuffix, config.ConfigFile))
	if err != nil {
		return clidoc.RowRootUnreadable
	}
	if prev {
		return clidoc.RowMidRefresh
	}
	return clidoc.RowNotAWorkspace
}

// ProbeConfigFile reports whether path is there and isn't a directory. A path
// that doesn't exist, or whose parent isn't a directory, is absent; any other
// stat failure is an error, since the probe can't tell what the root holds.
func ProbeConfigFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}

// WorkspaceConfigPath is the workspace configuration niwa reads at dispatch
// and at reap.
func WorkspaceConfigPath(workspaceRoot string) string {
	return filepath.Join(workspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
}

// LoadWorkspaceConfig loads the workspace configuration under workspaceRoot.
// A missing file returns an error that satisfies errors.Is(err,
// fs.ErrNotExist). A caller that may remove something can't read that as
// "nothing declared": it found the workspace by this file, so the file went
// since. One that doesn't parse is reported by line only: callers print and
// record the error.
func LoadWorkspaceConfig(workspaceRoot string) (*config.WorkspaceConfig, error) {
	res, err := config.Load(WorkspaceConfigPath(workspaceRoot))
	if err != nil {
		return nil, config.ParseProblem(workspace.WorkspaceConfigFile, err)
	}
	return res.Config, nil
}
