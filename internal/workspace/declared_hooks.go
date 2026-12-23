package workspace

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/tsukumogami/niwa/internal/config"
)

// DeclaredHook is one hook script the workspace configuration declares, with
// where an install puts it.
type DeclaredHook struct {
	// Matcher is the tool matcher of its settings entry, empty for every tool.
	Matcher string
	// Installed is the script's path under the directory it is installed in,
	// slash-separated. The settings entry's command is that directory joined
	// with it.
	Installed string
	// Source is the script in the configuration that the installed one is a
	// copy of.
	Source string
}

// DeclaredPreToolUseHooks returns the PreToolUse hooks cfg declares for repo,
// those found under configDir's hooks/ included, as HooksMaterializer installs
// them and buildSettingsDoc registers them. An empty repo, for a directory
// that is in none, gives the instance root's.
//
// cfg has its overlay merged already. Whether Claude is enabled for the repo
// isn't asked: a repo it is disabled for gets no hooks installed, and the
// hooks are declared all the same.
func DeclaredPreToolUseHooks(cfg *config.WorkspaceConfig, configDir, repo string) ([]DeclaredHook, error) {
	var effective EffectiveConfig
	if repo == "" {
		effective = MergeInstanceOverrides(cfg)
	} else {
		effective = MergeOverrides(cfg, repo)
	}
	discovered, err := DiscoverHooks(configDir)
	if err != nil {
		return nil, fmt.Errorf("finding the hook scripts under %s: %w", configDir, err)
	}
	hooks, err := mergeDiscoveredHooks(configDir, discovered, effective.Claude.Hooks)
	if err != nil {
		return nil, err
	}

	// More than one spelling of an event can name PreToolUse.
	var events []string
	for event := range hooks {
		name, ok := hookEventMapping[event]
		if !ok {
			name = snakeToPascal(event)
		}
		if name == hookEventMapping["pre_tool_use"] {
			events = append(events, event)
		}
	}
	sort.Strings(events)

	var declared []DeclaredHook
	source := map[string]string{}
	for _, event := range events {
		for _, entry := range hooks[event] {
			for _, script := range entry.Scripts {
				installed := filepath.ToSlash(filepath.Join(".claude", "hooks", event, localRename(filepath.Base(script))))
				// Two scripts of one name share the installed path, and the
				// one copied last is what both entries run.
				source[installed] = resolveHookScriptPath(configDir, script)
				declared = append(declared, DeclaredHook{Matcher: entry.Matcher, Installed: installed})
			}
		}
	}
	for i := range declared {
		declared[i].Source = source[declared[i].Installed]
	}
	return declared, nil
}
