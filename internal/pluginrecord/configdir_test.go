package pluginrecord

import (
	"os"
	"path/filepath"
	"testing"
)

// Both registries sit in Claude Code's config directory: under
// CLAUDE_CONFIG_DIR when it is an absolute path, and under the home's
// .claude when it is unset or relative.
func TestRegistriesFollowClaudeConfigDir(t *testing.T) {
	locators := map[string]struct {
		locate func(...Option) (string, error)
		file   string
	}{
		"installed_plugins":  {Locate, "installed_plugins.json"},
		"known_marketplaces": {LocateMarketplaces, "known_marketplaces.json"},
	}
	for name, l := range locators {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			config := t.TempDir()
			cases := []struct {
				name, value, wantDir string
			}{
				{"unset", "", filepath.Join(home, ".claude")},
				{"set", config, config},
				{"relative", "relative/config", filepath.Join(home, ".claude")},
			}
			for _, c := range cases {
				t.Setenv("CLAUDE_CONFIG_DIR", c.value)
				got, err := l.locate(WithBaseDir(home))
				if err != nil {
					t.Fatalf("%s: locate: %v", c.name, err)
				}
				if want := filepath.Join(c.wantDir, "plugins", l.file); got != want {
					t.Errorf("%s: path = %q, want %q", c.name, got, want)
				}
			}
		})
	}
}

// A reconcile with CLAUDE_CONFIG_DIR set edits the marketplace registry in
// the config directory and leaves the one under the home's .claude alone;
// unset, it edits the home's.
func TestReconcileMarketplacesEditsTheConfigDirRegistry(t *testing.T) {
	const before = `{"present": {"autoUpdate": true}}`
	seed := func(t *testing.T, dir string) string {
		t.Helper()
		path := filepath.Join(dir, "plugins", "known_marketplaces.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(t *testing.T, path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	want := map[string]MarketplaceWant{"present": {AutoUpdate: false}}

	t.Run("set", func(t *testing.T) {
		home, config := t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", config)
		inConfig := seed(t, config)
		inHome := seed(t, filepath.Join(home, ".claude"))
		if _, err := ReconcileMarketplaces(want, WithBaseDir(home)); err != nil {
			t.Fatalf("ReconcileMarketplaces: %v", err)
		}
		if read(t, inConfig) == before {
			t.Error("the registry in CLAUDE_CONFIG_DIR was not edited")
		}
		if read(t, inHome) != before {
			t.Error("the registry under home's .claude was edited with CLAUDE_CONFIG_DIR set")
		}
	})
	t.Run("unset", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		inHome := seed(t, filepath.Join(home, ".claude"))
		if _, err := ReconcileMarketplaces(want, WithBaseDir(home)); err != nil {
			t.Fatalf("ReconcileMarketplaces: %v", err)
		}
		if read(t, inHome) == before {
			t.Error("the registry under home's .claude was not edited")
		}
	})
}
