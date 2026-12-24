package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestApply_AnInstanceWithoutARecordIsFreed: an instance whose record of the
// settings file an earlier apply dropped is kept, and its next apply frees
// it when the file holds only what niwa generates. The workspace declares
// both kinds of marketplace, a GitHub one and one served from the workspace's
// managed copy of a repository, and hooks, permissions and env too, to show
// that none of those reaches that file. One more setting in the file still
// keeps the instance.
func TestApply_AnInstanceWithoutARecordIsFreed(t *testing.T) {
	for _, edited := range []bool{false, true} {
		name := "generated"
		if edited {
			name = "edited"
		}
		t.Run(name, func(t *testing.T) {
			w := newSettingsRecordWorkspace(t)
			w.addMarketplaceRepo(t)
			configDir := filepath.Join(w.root, config.ConfigDir)
			path := filepath.Join(configDir, config.ConfigFile)
			writeTestFile(t, filepath.Join(configDir, "hooks", "check.sh"), "#!/bin/sh\nexit 0\n")
			writeTestFile(t, path, `[workspace]
name = "demo-ws"

[[sources]]
org = "testorg"

[groups.default]
repos = ["app", "tools"]

[claude]
plugins = ["demo@demo", "kit@toolbox"]

[claude.settings]
permissions = "bypass"

[claude.env.vars]
DEMO = "a&b"

[[claude.hooks.pre_tool_use]]
matcher = "Bash"
scripts = ["hooks/check.sh"]

[[claude.marketplaces]]
source = "testorg/demo"
track = "v1.0.0"

[[claude.marketplaces]]
source = "repo:tools/.claude-plugin/marketplace.json"
`)
			loaded, err := config.Load(path)
			if err != nil {
				t.Fatalf("loading the configuration: %v", err)
			}
			if _, err := w.applier.Create(context.Background(), loaded.Config, configDir, w.root, "demo-ws"); err != nil {
				t.Fatalf("create: %v", err)
			}

			settings := filepath.Join(w.instance, ".claude", "settings.local.json")
			data, err := os.ReadFile(settings)
			if err != nil {
				t.Fatal(err)
			}
			for _, source := range []string{"github", "directory"} {
				if !strings.Contains(string(data), `"source": "`+source+`"`) {
					t.Fatalf("the pre-warm wrote no %s marketplace, so this test proves less than it says", source)
				}
			}

			// Drop the record, as an apply without this fix did.
			state, err := workspace.LoadState(w.instance)
			if err != nil {
				t.Fatal(err)
			}
			var kept []workspace.ManagedFile
			for _, mf := range state.ManagedFiles {
				if mf.Path != settings {
					kept = append(kept, mf)
				}
			}
			if len(kept) != len(state.ManagedFiles)-1 {
				t.Fatal("the new instance has no record of the settings file, so this test proves nothing")
			}
			state.ManagedFiles = kept
			if err := workspace.SaveState(w.instance, state); err != nil {
				t.Fatal(err)
			}
			if got := w.outsideEvidence(t); !strings.Contains(got, ".claude/settings.local.json") {
				t.Fatalf("an instance without the record isn't kept on the file: %q", got)
			}
			if edited {
				writeTestFile(t, settings, `{"model":"demo"}`+"\n")
			}

			if err := w.applier.Apply(context.Background(), loaded.Config, configDir, w.instance); err != nil {
				t.Fatalf("apply: %v", err)
			}

			got := w.outsideEvidence(t)
			if edited && !strings.Contains(got, ".claude/settings.local.json") {
				t.Errorf("the rule doesn't keep an instance whose settings file holds one more setting: %q", got)
			}
			if !edited && got != "" {
				t.Errorf("after an apply, the rule still keeps an instance holding only generated settings: %s", got)
			}
		})
	}
}

// addMarketplaceRepo adds a repository, tools, that holds the marketplace
// "toolbox". It is a git repository on disk, so the workspace's managed copy
// is made without the network. The plugin command then writes a directory
// marketplace the way the real one does, under the name its manifest gives.
func (w *settingsRecordWorkspace) addMarketplaceRepo(t *testing.T) {
	t.Helper()
	const manifest = ".claude-plugin/marketplace.json"
	source := t.TempDir()
	writeTestFile(t, filepath.Join(source, manifest), `{"name":"toolbox","plugins":[]}`)
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "marketplace"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", source}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(w.instance, "default", "tools", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.applier.GitHubClient = &stubRepoLister{repos: map[string][]github.Repo{
		"testorg": {
			{Name: "app", SSHURL: "git@github.com:testorg/app.git"},
			{Name: "tools", SSHURL: source, CloneURL: source},
		},
	}}

	provision.RunClaudePluginCmd = func(ctx context.Context, dir string, args ...string) error {
		if args[0] != "marketplace" || !filepath.IsAbs(args[2]) {
			return pluginCmdWritingLocalSettings(ctx, dir, args...)
		}
		path := filepath.Join(dir, ".claude", "settings.local.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		doc := map[string]any{}
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		marketplaces, _ := doc["extraKnownMarketplaces"].(map[string]any)
		marketplaces["toolbox"] = map[string]any{"source": map[string]any{"source": "directory", "path": args[2]}}
		out, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(path, append(out, '\n'), 0o644)
	}
}
