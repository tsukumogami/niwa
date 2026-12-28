package provision

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// DeclaredPosture is the permissions posture a new instance of the workspace
// is expected to record, read before there is one so a launch can be refused
// before anything is created. It merges the layers a create does, the overlay
// and the person's own file as they are on this machine, without fetching
// either or asking a vault. A workspace set up to skip the person's own file
// skips it here too. The state the create saves has the last word.
func DeclaredPosture(ctx context.Context, root string, cfg *config.WorkspaceConfig, gc *config.GlobalConfig) (string, error) {
	url, err := removalpass.RegisteredConfigSourceURL(root, cfg, gc)
	if err != nil {
		return "", err
	}
	overlay, overlayDir, err := workspace.ResolveOverlayDir(ctx, root, url)
	if err != nil {
		return "", err
	}
	if overlay != nil {
		if cfg, err = workspace.MergeWorkspaceOverlay(cfg, overlay, overlayDir); err != nil {
			return "", err
		}
	}
	state, err := workspace.LoadState(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if state != nil && state.SkipGlobal {
		return workspace.PermissionsPosture(cfg), nil
	}
	dir, err := config.GlobalConfigDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, workspace.GlobalConfigOverrideFile)
	data, err := tomlread.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return workspace.PermissionsPosture(cfg), nil
	}
	if err != nil {
		return "", err
	}
	own, err := config.ParseGlobalConfigOverrideFrom(path, data)
	if err != nil {
		return "", err
	}
	merged, err := workspace.MergeGlobalOverride(cfg, workspace.ResolveGlobalOverride(own, cfg.Workspace.Name), dir)
	if err != nil {
		return "", err
	}
	return workspace.PermissionsPosture(merged), nil
}
