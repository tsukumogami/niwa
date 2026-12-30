package launchplan

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
)

// Profile is a dispatch profile resolved for one launch: its name, the settings
// keys it adds to the launch document, and the env values it sets. The zero
// value is a launch without a profile and contributes nothing.
type Profile struct {
	Name string
	Keys map[string]any
	Env  map[string]string
}

// ResolveProfile resolves name for a launch of ag, from the workspace
// config dispatch loaded. Every refusal names its cause, and all of them come
// before provisioning: a profile asked for and silently not applied would
// leave the worker at full context with nobody told.
func ResolveProfile(name string, cfg *config.WorkspaceConfig, ag agent.Agent) (Profile, error) {
	if name == "" {
		return Profile{}, nil
	}
	if cfg == nil {
		return Profile{}, fmt.Errorf("dispatch profile %q: the workspace config didn't load, so no profile can be resolved", name)
	}
	declared, ok := cfg.Session.DispatchProfiles[name]
	if !ok {
		names := make([]string, 0, len(cfg.Session.DispatchProfiles))
		for n := range cfg.Session.DispatchProfiles {
			names = append(names, n)
		}
		slices.Sort(names)
		known := "none are declared"
		if len(names) > 0 {
			known = "declared: " + strings.Join(names, ", ")
		}
		return Profile{}, fmt.Errorf("unknown dispatch profile %q: [session.dispatch_profiles] has no such entry (%s)", name, known)
	}
	decl, err := agentplan.Lookup(agentplan.DispatchProfile, ag)
	if err != nil {
		return Profile{}, err
	}
	if decl.State != agentplan.StateImplemented {
		return Profile{}, fmt.Errorf("--profile does not apply to the %q agent. %s", ag, decl.Reason)
	}
	// The rule holds whether or not keep-alive is on: keep-alive resolves
	// only after provisioning, so a rule that waited for it couldn't refuse
	// before anything is created.
	for _, required := range agentplan.ProfileRequiredTools(ag) {
		if slices.Contains(declared.DropTools, required) {
			return Profile{}, fmt.Errorf("dispatch profile %q drops %s, which a dispatched %q worker needs; remove it from drop_tools", name, required, ag)
		}
	}
	window, ok := declared.AutoCompactWindow.Value()
	if declared.AutoCompactWindow.IsSet() && !ok {
		return Profile{}, fmt.Errorf("internal: dispatch profile %q holds an auto_compact_window config load should have refused", name)
	}
	keys, env, err := agentplan.ProfileSettings(ag, agentplan.ProfileDrops{
		Tools:             declared.DropTools,
		BundledSkills:     declared.DropBundledSkills,
		AccountConnectors: declared.DropAccountConnectors,
		AutoCompactWindow: window,
	})
	if err != nil {
		return Profile{}, err
	}
	if perms, ok := keys[permissionsKey]; ok {
		deny, err := profileDenyNames(perms)
		if err != nil {
			return Profile{}, fmt.Errorf("dispatch profile %q: %w", name, err)
		}
		keys[permissionsKey] = DenyList{Names: deny}
	}
	return Profile{Name: name, Keys: keys, Env: env}, nil
}

// permissionsKey is the settings key a profile's deny list rides.
const permissionsKey = "permissions"

// profileDenyNames takes the deny names out of the permissions value
// agentplan spells, refusing any other shape.
func profileDenyNames(perms any) ([]string, error) {
	m, ok := perms.(map[string]any)
	if !ok || len(m) != 1 {
		return nil, fmt.Errorf("internal: the profile's permissions value is not a lone deny list")
	}
	deny, ok := m["deny"].([]string)
	if !ok {
		return nil, fmt.Errorf("internal: the profile's deny list is not a list of names")
	}
	for _, n := range deny {
		if err := config.ValidateProfileToolName(n); err != nil {
			return nil, err
		}
	}
	return deny, nil
}

// DenyList is the launch settings document's permissions value for a
// profiled launch. It marshals to exactly {"deny":[...]} over names that pass
// config.ValidateProfileToolName, so no name can add a key, an allow rule, or
// change the document's shape.
type DenyList struct{ Names []string }

// MarshalJSON renders {"deny":[...]}, [] when empty, and refuses a name
// outside the tool-name grammar.
func (l DenyList) MarshalJSON() ([]byte, error) {
	names := l.Names
	if names == nil {
		names = []string{}
	}
	for _, n := range names {
		if err := config.ValidateProfileToolName(n); err != nil {
			return nil, err
		}
	}
	return json.Marshal(struct {
		Deny []string `json:"deny"`
	}{Deny: names})
}

// Denies reports whether the profile takes tool away from the worker.
func (p Profile) Denies(tool string) bool {
	deny, _ := p.Keys[permissionsKey].(DenyList)
	return slices.Contains(deny.Names, tool)
}

// AddTo puts the profile's settings keys into the launch document. A key some
// other contributor already set is a niwa bug, reported rather than
// overwritten.
func (p Profile) AddTo(settings map[string]any) error {
	for k, v := range p.Keys {
		if _, taken := settings[k]; taken {
			return fmt.Errorf("internal: the dispatch profile's %q key is already in the launch settings", k)
		}
		settings[k] = v
	}
	return nil
}
