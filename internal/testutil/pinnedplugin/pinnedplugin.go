// Package pinnedplugin lays out, for tests, the files a Claude Code home and an
// instance hold once a pinned marketplace's plugin is installed.
package pinnedplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/gitquiet"
)

// The marketplace a Fixture pins and the plugin it enables from it.
const (
	Marketplace = "demo"
	Repo        = "testorg/demo"
	Ref         = "v1.0.0"
	Version     = "1.0.0"
	Plugin      = "demo@demo"
)

const source = `{"source": "github", "repo": "` + Repo + `", "ref": "` + Ref + `"}`

// files are the plugin's files, by their path in its directory.
var files = map[string]string{
	".claude-plugin/plugin.json": `{"name": "demo", "version": "` + Version + `"}`,
	"skills/demo/SKILL.md":       "# Demo\n",
}

// Link is a symlink among the plugin's files, by its path in the plugin's
// directory, and linkTarget what it points to. Released plugins hold links.
const (
	Link       = "skills/demo/alias.md"
	linkTarget = "SKILL.md"
)

// Fixture is a home and an instance with Plugin installed at Ref. Its files
// can be edited to break one condition at a time.
type Fixture struct {
	Home     string
	Instance string
	// Clone is the marketplace clone, detached at Commit, which tag Ref names.
	Clone  string
	Commit string
	// Source is the plugin's directory in the clone, and Copy its installed
	// copy.
	Source, Copy string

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
	f := Install(t, home, instance)
	settings := `{"enabledPlugins": {"` + Plugin + `": true},
  "extraKnownMarketplaces": {"` + Marketplace + `": {"source": ` + source + `}}}`
	Write(t, f.Settings, settings)
	Write(t, f.LocalSettings, settings)
	return f
}

// Install writes what home holds once Plugin is installed for instance, a path
// with its links resolved, and leaves the instance's own files alone. It clears
// the variables that move Claude Code's folders for the rest of the test.
func Install(t testing.TB, home, instance string) *Fixture {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_PLUGIN_CACHE_DIR", "")
	t.Setenv("CLAUDE_CODE_USE_COWORK_PLUGINS", "")
	plugins := filepath.Join(home, ".claude", "plugins")
	clone := filepath.Join(plugins, "marketplaces", Marketplace)
	f := &Fixture{
		Home:          home,
		Instance:      instance,
		Clone:         clone,
		Source:        filepath.Join(clone, "plugins", "demo"),
		Copy:          filepath.Join(plugins, "cache", Marketplace, "demo", Version),
		Settings:      filepath.Join(instance, ".claude", "settings.json"),
		LocalSettings: filepath.Join(instance, ".claude", "settings.local.json"),
		Registry:      filepath.Join(plugins, "known_marketplaces.json"),
		Installed:     filepath.Join(plugins, "installed_plugins.json"),
	}
	Write(t, filepath.Join(clone, ".claude-plugin", "marketplace.json"),
		`{"name": "`+Marketplace+`", "plugins": [{"name": "demo", "source": "./plugins/demo"}]}`)
	for name, body := range files {
		Write(t, filepath.Join(f.Source, filepath.FromSlash(name)), body)
		Write(t, filepath.Join(f.Copy, filepath.FromSlash(name)), body)
	}
	for _, dir := range []string{f.Source, f.Copy} {
		if err := os.Symlink(linkTarget, filepath.Join(dir, filepath.FromSlash(Link))); err != nil {
			t.Fatal(err)
		}
	}
	f.Git(t, "init", "-q", "-b", "main")
	f.Git(t, "add", "-A")
	f.Git(t, "commit", "-q", "-m", "release")
	f.Git(t, "tag", "-a", Ref, "-m", Ref)
	f.Git(t, "checkout", "-q", "--detach", Ref)
	f.Commit = f.Git(t, "rev-parse", "HEAD")

	Write(t, f.Registry, `{"`+Marketplace+`": {"source": `+source+`, "installLocation": "`+clone+`"}}`)
	Write(t, f.Installed, `{"version": 2, "plugins": {"`+Plugin+`": [`+f.Record("local", instance, f.Commit)+`]}}`)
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
	cmd.Env = append(gitquiet.Env(),
		"PATH="+os.Getenv("PATH"), "HOME="+f.Home,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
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

// Remove deletes path, which must exist, and all under it.
func Remove(t testing.TB, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(path); err != nil {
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
