package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover dispatch checking a declared plugin's copy by the rules
// a staged document session's copy is checked by: every link resolved, a
// copy that resolves into the worker's own instance refused, and the launch
// naming the resolved directory.

// linkedDeclaredCopy places a "demo" plugin under dir and links
// <inst>/.niwa/marketplaces/demo-market to it, the way apply links a shared
// marketplace into an instance. It returns the listed path, through the link,
// and the directory it resolves to.
func linkedDeclaredCopy(t *testing.T, inst, dir string) (listed, resolved string) {
	t.Helper()
	resolved = envTestPluginDir(t, dir, filepath.Join("plugins", "demo"), "demo")
	if err := os.MkdirAll(filepath.Join(inst, ".niwa", "marketplaces"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(inst, ".niwa", "marketplaces", "demo-market")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(link, "plugins", "demo"), resolved
}

// TestMergeDeclaredPlugins_RefusesACopyTheWorkerCanWrite checks a declared
// copy whose resolved path lies inside the worker's instance is refused,
// whether it is a real directory there or reached through a link the worker
// could replace.
func TestMergeDeclaredPlugins_RefusesACopyTheWorkerCanWrite(t *testing.T) {
	cases := []struct {
		name string
		// copyPath prepares and returns the listed path of "demo".
		copyPath func(t *testing.T, inst string) string
		plugin   string
	}{
		{
			name:   "a single-instance repo: marketplace, the instance's own clone",
			plugin: "demo",
			copyPath: func(t *testing.T, inst string) string {
				return envTestPluginDir(t, inst, filepath.Join("tools", "mkt", "plugins", "demo"), "demo")
			},
		},
		{
			name:   "a github marketplace fetched into the instance",
			plugin: "demo",
			copyPath: func(t *testing.T, inst string) string {
				return envTestPluginDir(t, inst, filepath.Join(".niwa", "marketplaces", "demo-market", "plugins", "demo"), "demo")
			},
		},
		{
			name:   "an in-instance link to another place in the instance",
			plugin: "demo",
			copyPath: func(t *testing.T, inst string) string {
				listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(inst, "elsewhere"))
				return listed
			},
		},
		{
			name:   "a declared plugin named niwa that replaces niwa's own",
			plugin: "niwa",
			copyPath: func(t *testing.T, inst string) string {
				return envTestPluginDir(t, inst, filepath.Join("tools", "mkt", "plugins", "niwa"), "niwa")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := os.MkdirAll(filepath.Join(inst, workspace.StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			listed := tc.copyPath(t, inst)
			plugins := []workspace.LaunchPlugin{{Name: tc.plugin, Root: listed}}
			if tc.plugin != "niwa" {
				niwa := envTestPluginDir(t, inst, filepath.Join(".niwa", "plugin", "niwa"), "niwa")
				plugins = append(plugins, workspace.LaunchPlugin{Name: "niwa", Root: niwa})
			}
			writeDeclaredTestList(t, inst, plugins, nil)

			got, err := mergeDeclaredPlugins(nil, inst, nil)
			if err == nil {
				t.Fatalf("mergeDeclaredPlugins accepted %s and launched %q: dispatch launched a worker with a plugin copy inside its own instance", listed, got.PluginDirs)
			}
			for _, want := range []string{
				declaredPluginsErrorPrefix,
				`plugin "` + tc.plugin + `": its copy`,
				"inside the instance, where the worker can write it",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestMergeDeclaredPlugins_LaunchesTheResolvedPath checks a copy reached
// through an in-instance link to the host plugin store is accepted and
// launched by the directory it resolves to, so replacing the link after the
// check changes nothing.
func TestMergeDeclaredPlugins_LaunchesTheResolvedPath(t *testing.T) {
	inst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(inst, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	niwa := envTestPluginDir(t, inst, filepath.Join(".niwa", "plugin", "niwa"), "niwa")
	listed, resolved := linkedDeclaredCopy(t, inst, filepath.Join(canonicalTempDir(t), "release"))
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: listed}, {Name: "niwa", Root: niwa}}, nil)

	got, err := mergeDeclaredPlugins(nil, inst, nil)
	if err != nil {
		t.Fatalf("mergeDeclaredPlugins: %v", err)
	}
	if len(got.PluginDirs) != 2 || got.PluginDirs[0] != resolved {
		t.Fatalf("plugin dirs = %q, want the resolved copy %q first: dispatch launched a worker through a link inside its own instance", got.PluginDirs, resolved)
	}

	// The worker swaps the link for a directory of its own after the check:
	// the launch still names the copy outside the instance.
	link := filepath.Join(inst, ".niwa", "marketplaces", "demo-market")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	envTestPluginDir(t, link, filepath.Join("plugins", "demo"), "demo")
	if got.PluginDirs[0] != resolved {
		t.Errorf("plugin dir = %q after the swap, want %q", got.PluginDirs[0], resolved)
	}
}

// TestMergeDeclaredPlugins_NiwaOwnTree checks niwa's own tree, which apply
// extracts into the instance at .niwa/plugin/niwa, is still launched from
// there, and that the exemption covers that path only: the same tree reached
// through a link to elsewhere in the instance is refused.
func TestMergeDeclaredPlugins_NiwaOwnTree(t *testing.T) {
	t.Run("at the path apply extracts it to", func(t *testing.T) {
		inst := t.TempDir()
		niwa := envTestPluginDir(t, inst, filepath.Join(".niwa", "plugin", "niwa"), "niwa")
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)

		got, err := mergeDeclaredPlugins(nil, inst, nil)
		if err != nil {
			t.Fatalf("mergeDeclaredPlugins: %v", err)
		}
		want, err := filepath.EvalSymlinks(niwa)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.PluginDirs, []string{want}) {
			t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, []string{want})
		}
	})
	t.Run("linked to elsewhere in the instance", func(t *testing.T) {
		inst := t.TempDir()
		if err := os.MkdirAll(filepath.Join(inst, ".niwa", "plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		other := envTestPluginDir(t, inst, filepath.Join("work", "niwa"), "niwa")
		niwa := filepath.Join(inst, ".niwa", "plugin", "niwa")
		if err := os.Symlink(other, niwa); err != nil {
			t.Fatal(err)
		}
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)

		got, err := mergeDeclaredPlugins(nil, inst, nil)
		if err == nil {
			t.Fatalf("mergeDeclaredPlugins accepted a linked niwa tree and launched %q: dispatch launched a worker with a plugin copy inside its own instance", got.PluginDirs)
		}
		if !strings.Contains(err.Error(), "where the worker can write it") {
			t.Errorf("error %q, want the worker-can-write refusal", err)
		}
	})
}
