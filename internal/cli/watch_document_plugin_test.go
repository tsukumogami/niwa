package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// docPluginName is the workflow plugin a staged document session's prompt
// needs, as the test workspace declares it.
const docPluginName = "shirabe"

// placeDocPlugin puts a copy of a plugin named name in the instance, under
// its .niwa/marketplaces directory as apply places a resolved plugin, with
// the given skills, and returns the copy's path. skills may be empty.
func placeDocPlugin(t *testing.T, instancePath, name string, skills ...string) string {
	t.Helper()
	root := filepath.Join(instancePath, workspace.StateDir, "marketplaces", "wf", "plugins", name)
	writeTestFile(t, filepath.Join(root, ".claude-plugin", "plugin.json"), `{"name":"`+name+`","version":"0.1.0"}`)
	for _, skill := range skills {
		writeTestFile(t, filepath.Join(root, "skills", skill, "SKILL.md"), "---\nname: "+skill+"\n---\n")
	}
	return root
}

// writeDocLaunchPlugins writes the instance's launch plugin list as apply
// writes it: schema, the listed copies, the unresolved names, mode 0600.
func writeDocLaunchPlugins(t *testing.T, instancePath string, plugins []workspace.LaunchPlugin, unresolved []string) {
	t.Helper()
	if plugins == nil {
		plugins = []workspace.LaunchPlugin{}
	}
	if unresolved == nil {
		unresolved = []string{}
	}
	data, err := json.MarshalIndent(workspace.LaunchPlugins{Schema: workspace.LaunchPluginsSchema, Plugins: plugins, Unresolved: unresolved}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := workspace.LaunchPluginsPath(instancePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// provisionWithDocPlugin wraps the fake provisioning so each instance gets
// what apply leaves in a review instance whose workspace declares the
// workflow plugin: a copy of it providing scope, and the launch plugin list
// naming that copy. The returned pointer holds the copy's path once an
// instance is provisioned.
func provisionWithDocPlugin(t *testing.T) *string {
	t.Helper()
	copyPath := new(string)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		*copyPath = placeDocPlugin(t, res.Path, docPluginName, "scope")
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: *copyPath}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	return copyPath
}

// pluginDirValues returns the values of every --plugin-dir in passthrough.
func pluginDirValues(passthrough []string) []string {
	var dirs []string
	for i, a := range passthrough {
		if a == "--plugin-dir" && i+1 < len(passthrough) {
			dirs = append(dirs, passthrough[i+1])
		}
		if v, ok := strings.CutPrefix(a, "--plugin-dir="); ok {
			dirs = append(dirs, v)
		}
	}
	return dirs
}

// TestStageDocument_LaunchCarriesWorkflowPlugin is the report in #988: a
// staged document session's prompt runs the workflow plugin's command, and
// the developer has enabled no plugin in their user-level Claude Code
// settings (the test HOME has no Claude Code configuration at all). The
// launch itself must carry the plugin, as a plugin directory naming the copy
// apply placed in the instance; without it the session gets no workflow
// plugin and reports the command as unknown.
func TestStageDocument_LaunchCarriesWorkflowPlugin(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	copyPath := provisionWithDocPlugin(t)

	s, _ := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d; want 1", len(fakes.launches))
	}
	// No user-level plugin setting and no installed plugin: the user settings
	// file and Claude Code's plugin store are absent from the test HOME.
	for _, p := range []string{".claude/settings.json", ".claude/plugins"} {
		if _, err := os.Stat(filepath.Join(home, p)); err == nil {
			t.Fatalf("the test HOME holds %s; the session must get the plugin with no user-level setting", p)
		}
	}
	launch := fakes.launches[0]
	dirs := pluginDirValues(launch.Passthrough)
	if len(dirs) != 1 || dirs[0] != *copyPath {
		t.Fatalf("The session gets no workflow plugin: the document launch's --plugin-dir values are %q, want exactly [%s]", dirs, *copyPath)
	}
	first, _, _ := strings.Cut(launch.Body, "\n")
	if !strings.HasPrefix(first, "/"+docPluginName+":scope ") {
		t.Errorf("the prompt's first line is %q; want the command named with its plugin, /%s:scope <topic>", first, docPluginName)
	}
}
