package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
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

// docPluginCopy is where placeDocPlugin puts the workflow plugin's copy in
// an instance.
func docPluginCopy(instancePath string) string {
	return filepath.Join(instancePath, workspace.StateDir, "marketplaces", "wf", "plugins", docPluginName)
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

// TestStageDocument_RefusesWithoutTheWorkflowPlugin covers each way niwa
// can't give a staged document session its workflow plugin. Each one refuses
// the stage before anything launches, with a message naming the plugin and
// the cause, removes the instance and leaves the document pending for a later
// pass.
func TestStageDocument_RefusesWithoutTheWorkflowPlugin(t *testing.T) {
	cases := []struct {
		name string
		// alter changes what the fake provisioning left in the instance.
		alter func(t *testing.T, instance string)
		want  string
	}{
		{
			name: "no launch plugin list",
			alter: func(t *testing.T, instance string) {
				if err := os.Remove(workspace.LaunchPluginsPath(instance)); err != nil {
					t.Fatal(err)
				}
			},
			want: "the launch plugin list is missing",
		},
		{
			name: "plugin not declared",
			alter: func(t *testing.T, instance string) {
				other := placeDocPlugin(t, instance, "other", "scope")
				writeDocLaunchPlugins(t, instance, []workspace.LaunchPlugin{{Name: "other", Root: other}}, nil)
			},
			want: "doesn't declare it",
		},
		{
			name: "plugin unresolved",
			alter: func(t *testing.T, instance string) {
				writeDocLaunchPlugins(t, instance, nil, []string{docPluginName})
			},
			want: "no copy of it was found",
		},
		{
			name: "copy without the command",
			alter: func(t *testing.T, instance string) {
				if err := os.RemoveAll(filepath.Join(docPluginCopy(instance), "skills")); err != nil {
					t.Fatal(err)
				}
			},
			want: "has no scope command",
		},
		{
			name: "manifest names another plugin",
			alter: func(t *testing.T, instance string) {
				writeTestFile(t, filepath.Join(docPluginCopy(instance), ".claude-plugin", "plugin.json"), `{"name":"odd"}`)
			},
			want: `names the plugin "odd"`,
		},
		{
			name: "copy outside the instance",
			alter: func(t *testing.T, instance string) {
				outside := placeDocPlugin(t, t.TempDir(), docPluginName, "scope")
				writeDocLaunchPlugins(t, instance, []workspace.LaunchPlugin{{Name: docPluginName, Root: outside}}, nil)
			},
			want: "outside the instance",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
			setReviewCallerEnv(t)
			prev := provisionInstanceFunc
			provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
				res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
				if err == nil {
					tc.alter(t, res.Path)
				}
				return res, err
			}
			t.Cleanup(func() { provisionInstanceFunc = prev })
			destroyed := 0
			destroyInstanceFunc = func(string) error { destroyed++; return nil } // installWatchCharFakes restores the original

			s, key := newTestDocumentSource(t, root, true)
			_, err := stageOneDocument(t, s)
			if err == nil {
				t.Fatal("Stage launched a document session that can't get its workflow plugin")
			}
			for _, want := range []string{`workflow plugin "` + docPluginName + `"`, "/" + docPluginName + ":scope", tc.want} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal doesn't say %q: %v", want, err)
				}
			}
			if len(fakes.launches) != 0 {
				t.Errorf("launches = %d; want none", len(fakes.launches))
			}
			if destroyed != 1 {
				t.Errorf("destroyed %d instances; want the refused stage's one removed", destroyed)
			}
			if e := s.state.Documents[key]; e.State != watch.DocPending {
				t.Errorf("entry state = %s; want pending", e.State)
			}
		})
	}
}

// TestStageDocument_RefusesACopyTheSessionCanWrite covers a copy apply placed
// inside the instance, as a github marketplace fetched into the instance or a
// repo marketplace's own clone is. The document session reads untrusted input
// and can write its instance, so a hostile document could rewrite the
// plugin's skills or hooks there. Staging refuses such a copy, naming the
// plugin and the cause, before anything launches.
func TestStageDocument_RefusesACopyTheSessionCanWrite(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		inside := placeDocPlugin(t, res.Path, docPluginName, "scope")
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: inside}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	destroyed := 0
	destroyInstanceFunc = func(string) error { destroyed++; return nil } // installWatchCharFakes restores the original

	s, key := newTestDocumentSource(t, root, true)
	_, err := stageOneDocument(t, s)
	if err == nil {
		var dirs []string
		if len(fakes.launches) > 0 {
			dirs = pluginDirValues(fakes.launches[0].Passthrough)
		}
		t.Fatalf("Stage launched with a plugin dir inside the instance where the session can write it: --plugin-dir %q", dirs)
	}
	for _, want := range []string{`workflow plugin "` + docPluginName + `"`, "/" + docPluginName + ":scope", "where the session can write it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}
	if len(fakes.launches) != 0 {
		t.Errorf("launches = %d; want none", len(fakes.launches))
	}
	if destroyed != 1 {
		t.Errorf("destroyed %d instances; want the refused stage's one removed", destroyed)
	}
	if e := s.state.Documents[key]; e.State != watch.DocPending {
		t.Errorf("entry state = %s; want pending", e.State)
	}
}

// TestWatchDocumentLaunch_OnlyTheDocumentCarriesAPluginDir pins that the
// plugin directory rides the document launch alone: a review's launch is
// woken later with its saved options, and that check refuses one.
func TestWatchDocumentLaunch_OnlyTheDocumentCarriesAPluginDir(t *testing.T) {
	env := launchEnvShape{ReapKey: "k"}
	review := watchReviewLaunch("/i", "s", "p", "", true, env)
	if dirs := pluginDirValues(review.Passthrough); len(dirs) != 0 {
		t.Errorf("review launch carries --plugin-dir %q", dirs)
	}
	doc := watchDocumentLaunch("/i", "s", "p", "", "/i/.niwa/marketplaces/wf/plugins/shirabe", env)
	if dirs := pluginDirValues(doc.Passthrough); len(dirs) != 1 || dirs[0] != "/i/.niwa/marketplaces/wf/plugins/shirabe" {
		t.Errorf("document launch --plugin-dir = %q", dirs)
	}
	// Everything else the review launch carries, the document launch carries
	// too: the sandbox's MCP restriction and the settings document.
	for _, flag := range []string{"--strict-mcp-config", "--settings"} {
		if !slices.Contains(doc.Passthrough, flag) {
			t.Errorf("document launch lacks %s: %q", flag, doc.Passthrough)
		}
	}
}
