// Package pinnedplugin lays out, for tests, the files a Claude Code home and an
// instance hold once a pinned marketplace's plugin is installed.
package pinnedplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The marketplace a Fixture pins and the plugin it enables from it.
const (
	Marketplace = "demo"
	Repo        = "org/demo"
	Ref         = "v1.0.0"
	Version     = "1.0.0"
	Plugin      = "demo@demo"
)

// Fixture is a home and an instance with Plugin installed at Ref. Its files
// can be edited to break one condition at a time.
type Fixture struct {
	Home     string
	Instance string
	// Clone is the marketplace clone, detached at Commit, which tag Ref names.
	Clone  string
	Commit string
	// Copy is the installed copy of the plugin.
	Copy string

	Settings, LocalSettings, Registry, Installed string
}

// New builds a Fixture in temporary directories.
func New(t testing.TB) *Fixture {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	instance, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plugins := filepath.Join(home, ".claude", "plugins")
	f := &Fixture{
		Home:          home,
		Instance:      instance,
		Clone:         filepath.Join(plugins, "marketplaces", Marketplace),
		Copy:          filepath.Join(plugins, "cache", Marketplace, "demo", Version),
		Settings:      filepath.Join(instance, ".claude", "settings.json"),
		LocalSettings: filepath.Join(instance, ".claude", "settings.local.json"),
		Registry:      filepath.Join(plugins, "known_marketplaces.json"),
		Installed:     filepath.Join(plugins, "installed_plugins.json"),
	}
	if err := os.MkdirAll(f.Clone, 0o755); err != nil {
		t.Fatal(err)
	}
	f.Git(t, "init", "-q", "-b", "main")
	f.Git(t, "commit", "-q", "--allow-empty", "-m", "release")
	f.Git(t, "tag", "-a", Ref, "-m", Ref)
	f.Git(t, "checkout", "-q", "--detach", Ref)
	f.Commit = f.Git(t, "rev-parse", "HEAD")

	source := `{"source": {"source": "github", "repo": "` + Repo + `", "ref": "` + Ref + `"}`
	settings := `{"enabledPlugins": {"` + Plugin + `": true},
  "extraKnownMarketplaces": {"` + Marketplace + `": ` + source + `}}}`
	Write(t, f.Settings, settings)
	Write(t, f.LocalSettings, settings)
	Write(t, f.Registry, `{"`+Marketplace+`": `+source+`, "installLocation": "`+f.Clone+`"}}`)
	Write(t, f.Installed, `{"version": 2, "plugins": {"`+Plugin+`": [`+f.Record("local", instance, f.Commit)+`]}}`)
	Write(t, filepath.Join(f.Copy, ".claude-plugin", "plugin.json"), `{"name": "demo", "version": "`+Version+`"}`)
	return f
}

// Record is one installed_plugins.json record of the plugin.
func (f *Fixture) Record(scope, project, commit string) string {
	return `{"scope": "` + scope + `", "projectPath": "` + project + `", "installPath": "` + f.Copy +
		`", "version": "` + Version + `", "gitCommitSha": "` + commit + `"}`
}

// Git runs git in the clone, away from the caller's git configuration, and
// returns its trimmed output.
func (f *Fixture) Git(t testing.TB, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = f.Clone
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + f.Home,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Write replaces the file at path, making its directory.
func Write(t testing.TB, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Replace rewrites old to new in the file at path, which must hold it.
func Replace(t testing.TB, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s doesn't hold %q", path, old)
	}
	Write(t, path, strings.ReplaceAll(string(data), old, new))
}
