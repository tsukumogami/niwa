package authcheck

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Finder finds the config of the workspace containing dir: config.Discover for
// a command, which puts back a config dir an interrupted refresh left aside,
// and config.DiscoverReadOnly for the library, which may change nothing and
// fails there instead.
type Finder func(dir string) (configPath, configDir string, err error)

// LoadPolicy finds the workspace containing dir and builds its authority
// policy from the base config, the overlay provisioning would use and the
// machine config.
func LoadPolicy(dir string) (authority.Policy, []string, error) {
	return policyFoundBy(config.Discover, dir)
}

func policyFoundBy(find Finder, dir string) (authority.Policy, []string, error) {
	layers, err := layersFoundBy(find, dir)
	if err != nil {
		return authority.Policy{}, nil, err
	}
	return config.AuthorityPolicy(layers.Config, layers.Overlay, layers.Global)
}

// PolicyLayers are the three config layers a policy is built from, the
// workspace root they were found under and the directory the overlay was read
// from, empty without one.
type PolicyLayers struct {
	Config        *config.WorkspaceConfig
	Overlay       *config.WorkspaceOverlay
	Global        *config.GlobalConfig
	WorkspaceRoot string
	OverlayDir    string
}

// LoadPolicyLayers finds the workspace containing dir and loads its base
// config, the overlay provisioning would use and the machine config: one
// load that both the authority policy and the gate policy are built from.
func LoadPolicyLayers(dir string) (PolicyLayers, error) {
	return layersFoundBy(config.Discover, dir)
}

func layersFoundBy(find Finder, dir string) (PolicyLayers, error) {
	configPath, configDir, err := find(dir)
	if err != nil {
		return PolicyLayers{}, fmt.Errorf("not inside a niwa workspace: %w", err)
	}
	result, err := config.LoadForPolicy(configPath)
	if err != nil {
		return PolicyLayers{}, fmt.Errorf("loading %s: %w", configPath, err)
	}
	globalCfg, err := config.LoadGlobalConfig()
	if err != nil {
		return PolicyLayers{}, fmt.Errorf("loading global config: %w", err)
	}
	workspaceRoot := filepath.Dir(configDir)
	sourceURL, err := removalpass.RegisteredConfigSourceURL(workspaceRoot, result.Config, globalCfg)
	if err != nil {
		return PolicyLayers{}, err
	}
	overlay, overlayDir, err := workspace.ResolveOverlayDir(context.Background(), workspaceRoot, sourceURL)
	if err != nil {
		return PolicyLayers{}, err
	}
	return PolicyLayers{Config: result.Config, Overlay: overlay, Global: globalCfg, WorkspaceRoot: workspaceRoot, OverlayDir: overlayDir}, nil
}
