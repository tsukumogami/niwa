package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/shownurl"
)

// authorityMachineConfig returns the machine layer for apply's authority
// warnings: the caller's MachineConfig, or the machine config loaded now. A
// config that fails to load gives no machine layer; its loader reports it.
func (a *Applier) authorityMachineConfig() *config.GlobalConfig {
	if a.MachineConfig != nil {
		return a.MachineConfig
	}
	g, err := config.LoadGlobalConfig()
	if err != nil {
		return nil
	}
	return g
}

// ResolveAuthorityOverlay finds the overlay whose [authority] table narrows
// the policy, mirroring the three branches provisioning uses to pick an
// overlay (the overlay sync step in runPipeline), without cloning or syncing
// anything:
//
//   - NoOverlay in stateDir's .niwa/instance.json: no overlay.
//   - An overlay_url the state records: that overlay. Its clone must exist
//     and parse, or this returns an error naming `niwa apply`. Treating a
//     recorded overlay that's missing as "no narrowing" would silently widen
//     policy on exactly the machine that lacks it.
//   - Otherwise the convention overlay derived from configSourceURL (the
//     registered config source, looked up by the effective workspace name):
//     used when its clone exists locally, treated as absent when it doesn't,
//     because provisioning itself skips a convention overlay it can't clone.
//     A clone that exists but doesn't parse is still an error: provisioning
//     would fail on it too, and reading it as absent would widen policy.
//
// A missing state file is read as recording no overlay. When there is no
// overlay it returns nil and no error.
func ResolveAuthorityOverlay(stateDir, configSourceURL string) (*config.WorkspaceOverlay, error) {
	o, _, err := ResolveOverlayDir(context.Background(), stateDir, configSourceURL)
	return o, err
}

// ResolveOverlayDir is ResolveAuthorityOverlay with the directory the overlay
// was read from, which its hook scripts are relative to.
func ResolveOverlayDir(ctx context.Context, stateDir, configSourceURL string) (*config.WorkspaceOverlay, string, error) {
	state, err := LoadState(stateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}
	if state == nil {
		state = &InstanceState{}
	}
	return overlayChosen(ctx, state, configSourceURL)
}

// overlayChosen is ResolveOverlayDir for a state that is already read.
func overlayChosen(ctx context.Context, state *InstanceState, configSourceURL string) (*config.WorkspaceOverlay, string, error) {
	if state.NoOverlay {
		return nil, "", nil
	}
	if state.OverlayURL != "" {
		stored := shownurl.Source(state.OverlayURL)
		shown := childoutput.ShownURL(ctx, stored)
		dir, err := config.OverlayDir(state.OverlayURL)
		if err != nil && shown != stored {
			// err repeats the URL with the account name.
			return nil, "", fmt.Errorf("locating the workspace overlay %s; run niwa apply to restore it", shown)
		}
		if err != nil {
			return nil, "", fmt.Errorf("locating the workspace overlay %s: %w; run niwa apply to restore it", shown, err)
		}
		if _, err := os.Stat(dir); err != nil {
			// The clone's folder is named after the URL's path as it was written, so
			// it's named only when the whole URL is shown.
			at := ""
			if shown == state.OverlayURL {
				at = " at " + dir
			}
			return nil, "", fmt.Errorf("the workspace overlay %s recorded for this workspace has no local clone%s; run niwa apply to restore it", shown, at)
		}
		o, err := config.ParseOverlay(filepath.Join(dir, "workspace-overlay.toml"))
		if err != nil {
			return nil, "", fmt.Errorf("reading the workspace overlay %s: %w; run niwa apply to restore it", shown, err)
		}
		return o, dir, nil
	}
	if configSourceURL == "" {
		return nil, "", nil
	}
	conventionURL, ok := config.DeriveOverlayURL(configSourceURL)
	if !ok {
		return nil, "", nil
	}
	dir, err := config.OverlayDir(conventionURL)
	if err != nil {
		return nil, "", nil
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, "", nil
	}
	o, err := config.ParseOverlay(filepath.Join(dir, "workspace-overlay.toml"))
	if err != nil {
		return nil, "", fmt.Errorf("reading the workspace overlay %s: %w; run niwa apply to restore it", childoutput.ShownURL(ctx, shownurl.Source(conventionURL)), err)
	}
	return o, dir, nil
}
