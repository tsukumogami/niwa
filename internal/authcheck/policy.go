package authcheck

import (
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// LoadPolicy finds the workspace containing dir and builds its authority
// policy from the base config, the overlay provisioning would use and the
// machine config.
func LoadPolicy(dir string) (authority.Policy, []string, error) {
	layers, err := LoadPolicyLayers(dir)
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
	configPath, configDir, err := config.Discover(dir)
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
	overlay, overlayDir, err := workspace.ResolveOverlayDir(workspaceRoot, sourceURL)
	if err != nil {
		return PolicyLayers{}, err
	}
	return PolicyLayers{Config: result.Config, Overlay: overlay, Global: globalCfg, WorkspaceRoot: workspaceRoot, OverlayDir: overlayDir}, nil
}
