package provision

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/vault/fake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A run with Collect whose clone fails says nothing on Output, returns an error
// without git's words and leaves no folder; the words are in the failure.
func TestInstance_Collect(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	// The token's lookup runs nothing when the environment has one.
	t.Setenv("GITHUB_TOKEN", "not-a-token")
	t.Setenv("GH_TOKEN", "not-a-token")
	orig := LookClaude
	LookClaude = func() (string, error) { return "", errors.New("no claude") }
	t.Cleanup(func() { LookClaude = orig })

	root := t.TempDir()
	config := `[workspace]
name = "w"

[groups.g]
repos = ["a"]

[repos.a]
url = "file://` + filepath.Join(root, "missing") + `"
group = "g"
`
	if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	res, err := Instance(t.Context(), Options{
		WorkspaceRoot: root, Dir: root, TakeLock: true, Output: &out, Collect: true,
		InstanceName: func(name string) (string, bool, error) { return name + "+1", false, nil },
		Create:       workspace.CreateOptions{RemoveOnFailure: true},
	})
	var f *childoutput.Failure
	if !errors.As(err, &f) {
		t.Fatalf("Instance = %+v, %v; want a clone that failed", res, err)
	}
	if strings.Contains(err.Error(), "fatal:") || !strings.Contains(err.Error(), f.Message()) {
		t.Errorf("the error is %q", err)
	}
	if !strings.Contains(f.Output(), "fatal:") {
		t.Errorf("the output is %q", f.Output())
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "fatal:") {
			t.Errorf("a warning has git's words: %q", w)
		}
	}
	if out.Len() != 0 {
		t.Errorf("Output got %q", out.String())
	}
	if _, err := os.Lstat(filepath.Join(root, "w+1")); !os.IsNotExist(err) {
		t.Errorf("looking for the folder gave %v", err)
	}
}

// pluginThatPrintsASecret writes a workspace whose create resolves a secret and
// then runs a plugin install that prints it and fails. It returns the root.
func pluginThatPrintsASecret(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GITHUB_TOKEN", "not-a-token")
	t.Setenv("GH_TOKEN", "not-a-token")
	factory := fake.NewFactory()
	if err := vault.DefaultRegistry.Register(factory); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.DefaultRegistry.Unregister(factory.Kind()) })
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho planted-output resolved-secret-value\nexit 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := LookClaude
	LookClaude = func() (string, error) { return script, nil }
	t.Cleanup(func() { LookClaude = orig })

	root := t.TempDir()
	config := `[workspace]
name = "w"

[claude]
plugins = ["demo@demo"]

[vault.provider]
kind = "fake"

[vault.provider.values]
TOKEN = "resolved-secret-value"

[env.secrets]
TOKEN = "vault://TOKEN"
`
	if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// A marked create whose context has no redactor gives the plugin installs one
// that knows what the create resolved.
func TestCreateWith_ScrubsPluginOutput(t *testing.T) {
	root := pluginThatPrintsASecret(t)
	configDir := filepath.Join(root, ".niwa")
	loaded, err := config.Load(filepath.Join(configDir, "workspace.toml"))
	if err != nil {
		t.Fatal(err)
	}
	gh, err := githubclient.New(GitHubToken)
	if err != nil {
		t.Fatal(err)
	}
	reporter := workspace.NewCollectingReporter()
	applier := newApplier(gh, reporter)
	ConfigurePluginInstall(applier, false)
	if _, err := applier.CreateWith(childoutput.Apart(t.Context()), loaded.Config, configDir, root, "w+1", workspace.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	kept := reporter.Collected()
	if len(kept.Failures) != 1 {
		t.Fatalf("failures = %v, warnings = %q; want the plugin install", kept.Failures, kept.Warnings)
	}
	if out := kept.Failures[0].Output(); out != "planted-output ***\n" {
		t.Errorf("the output is %q", out)
	}
}

// A plugin install that fails in a collecting run is in the result, and its
// output holds no secret the run resolved.
func TestInstance_CollectScrubsPluginOutput(t *testing.T) {
	root := pluginThatPrintsASecret(t)
	res, err := Instance(t.Context(), Options{
		WorkspaceRoot: root, Dir: root, TakeLock: true, Collect: true,
		InstanceName: func(name string) (string, bool, error) { return name + "+1", false, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.StepFailures) != 1 {
		t.Fatalf("failures = %v, warnings = %q; want the plugin install", res.StepFailures, res.Warnings)
	}
	if out := res.StepFailures[0].Output(); out != "planted-output ***\n" {
		t.Errorf("the output is %q", out)
	}
	if said := strings.Join(res.Warnings, "\n"); !strings.Contains(said, "claude exited with status 5") || strings.Contains(said, "planted-output") {
		t.Errorf("the warnings are %q", said)
	}
}
