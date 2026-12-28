package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Issue 1628: an apply that moves a plugin to a new version has the plugin
// pre-warm write the version into the instance-root settings.local.json. The
// apply dropped its record of the file for that, and the removal rule then
// kept a finished instance on a file nobody but niwa had written.

// settingsRecordWorkspace is a made-up workspace with one repository and one
// plugin, pinned to version.
type settingsRecordWorkspace struct {
	root, instance string
	applier        *workspace.Applier
}

func newSettingsRecordWorkspace(t *testing.T) *settingsRecordWorkspace {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	stubRegisteredMarketplaces(t, nil, nil)
	prev := provision.RunClaudePluginCmd
	provision.RunClaudePluginCmd = pluginCmdWritingLocalSettings
	t.Cleanup(func() { provision.RunClaudePluginCmd = prev })

	w := &settingsRecordWorkspace{root: t.TempDir()}
	w.instance = filepath.Join(w.root, "demo-ws")
	if err := os.MkdirAll(filepath.Join(w.instance, "default", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.applier = workspace.NewApplier(&stubRepoLister{repos: map[string][]github.Repo{
		"testorg": {{Name: "app", SSHURL: "git@github.com:testorg/app.git"}},
	}})
	w.applier.Reporter = workspace.NewReporterWithTTY(io.Discard, false)
	w.applier.Cloner = &workspace.Cloner{}
	w.applier.DeveloperHome = t.TempDir()
	w.applier.PrewarmDeclaredPlugins = provision.PrewarmDeclaredPluginsWith
	return w
}

// config writes and loads the workspace configuration with the plugin pinned
// to version.
func (w *settingsRecordWorkspace) config(t *testing.T, version string) *config.WorkspaceConfig {
	t.Helper()
	path := filepath.Join(w.root, config.ConfigDir, config.ConfigFile)
	writeTestFile(t, path, `[workspace]
name = "demo-ws"

[[sources]]
org = "testorg"

[groups.default]
repos = ["app"]

[claude]
plugins = ["demo@demo"]

[[claude.marketplaces]]
source = "testorg/demo"
track = "`+version+`"
`)
	result, err := config.Load(path)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	return result.Config
}

// outsideEvidence asks the removal rule about the instance and returns what
// its outside check keeps it on, or "" when that check passes.
func (w *settingsRecordWorkspace) outsideEvidence(t *testing.T) string {
	t.Helper()
	v := removal.EvaluateHand(context.Background(), removal.Unit{InstancePath: w.instance}, removal.Policy{})
	var lines []string
	for _, c := range v.Checks {
		if c.Name == removal.CheckOutside {
			lines = append(lines, c.Evidence)
		}
	}
	return strings.Join(lines, "\n")
}

// pluginCmdWritingLocalSettings stands in for `claude plugin ... --scope
// local`. Like the real command, it merges what it declares into the
// settings.local.json of dir and writes the whole file again.
func pluginCmdWritingLocalSettings(_ context.Context, dir string, args ...string) error {
	path := filepath.Join(dir, ".claude", "settings.local.json")
	doc := map[string]any{}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &doc)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	child := func(key string) map[string]any {
		m, _ := doc[key].(map[string]any)
		if m == nil {
			m = map[string]any{}
			doc[key] = m
		}
		return m
	}
	switch args[0] {
	case "marketplace":
		repo, ref, _ := strings.Cut(args[2], "#")
		source := map[string]any{"source": "github", "repo": repo}
		if ref != "" {
			source["ref"] = ref
		}
		child("extraKnownMarketplaces")[filepath.Base(repo)] = map[string]any{"source": source}
	case "install":
		child("enabledPlugins")[args[1]] = true
	default:
		return nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

// TestApply_ANewPluginVersionLeavesTheInstanceRemovable: an instance holding
// nothing of anyone's passes the outside check after it is created, and
// still does after an apply that moved its plugin to a new version.
func TestApply_ANewPluginVersionLeavesTheInstanceRemovable(t *testing.T) {
	w := newSettingsRecordWorkspace(t)
	configDir := filepath.Join(w.root, config.ConfigDir)
	if _, err := w.applier.Create(context.Background(), w.config(t, "v1.0.0"), configDir, w.root, "demo-ws"); err != nil {
		t.Fatalf("create: %v", err)
	}
	settings := filepath.Join(w.instance, ".claude", "settings.local.json")
	before := hashOf(t, settings)
	if got := w.outsideEvidence(t); got != "" {
		t.Fatalf("the new instance is already kept, so this test proves nothing: %s", got)
	}

	if err := w.applier.Apply(context.Background(), w.config(t, "v1.1.0"), configDir, w.instance); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if hashOf(t, settings) == before {
		t.Fatal("the apply's pre-warm didn't change the settings file, so this test proves nothing")
	}
	if got := w.outsideEvidence(t); got != "" {
		t.Errorf("after an apply that changed the plugin's version, the rule keeps the instance: %s", got)
	}

	// An edit after the apply is somebody's, and keeps the instance.
	writeTestFile(t, settings, "{}\n")
	if got := w.outsideEvidence(t); !strings.Contains(got, ".claude/settings.local.json") {
		t.Errorf("the rule doesn't keep an instance whose settings file was edited after the apply: %q", got)
	}
}

func hashOf(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return workspace.HashBytes(data)
}
