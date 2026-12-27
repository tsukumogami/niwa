package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover dispatch checking a declared plugin's copy by the rules
// a staged document session's copy is checked by, narrowed to copies reached
// through a link: every link resolved, a copy reached through a link inside
// the worker's instance refused unless it leads into the host plugin store,
// and the launch naming the path apply listed.

// hostStoreRelease sets HOME to a fresh directory and returns a release
// directory inside the workspace's host plugin store for inst, where apply
// holds a shared marketplace and links each instance to it.
func hostStoreRelease(t *testing.T, inst string) string {
	t.Helper()
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	return filepath.Join(pluginstore.Dir(home, filepath.Dir(inst)), "release")
}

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

// copyTestInstance makes an instance directory with its state directory.
func copyTestInstance(t *testing.T) string {
	t.Helper()
	inst := canonicalTempDir(t)
	if err := os.MkdirAll(filepath.Join(inst, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return inst
}

// TestMergeDeclaredPlugins_RefusesALinkedCopy checks a declared copy reached
// through a link the worker could replace is refused when the link leads
// anywhere but the host plugin store, and that a copy named niwa inside the
// instance is refused anywhere but niwa's own unlinked tree.
func TestMergeDeclaredPlugins_RefusesALinkedCopy(t *testing.T) {
	cases := []struct {
		name string
		// copyPath prepares and returns the listed path of the plugin.
		copyPath func(t *testing.T, inst string) string
		plugin   string
		want     string
	}{
		{
			name:   "an in-instance link to another place in the instance",
			plugin: "demo",
			copyPath: func(t *testing.T, inst string) string {
				hostStoreRelease(t, inst)
				listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(inst, "elsewhere"))
				return listed
			},
			want: "inside the instance, where the worker can write it",
		},
		{
			name:   "an in-instance link out of the host plugin store",
			plugin: "demo",
			copyPath: func(t *testing.T, inst string) string {
				hostStoreRelease(t, inst)
				listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(canonicalTempDir(t), "release"))
				return listed
			},
			want: "outside the workspace's host plugin store",
		},
		{
			name:   "a declared plugin named niwa elsewhere in the instance",
			plugin: "niwa",
			copyPath: func(t *testing.T, inst string) string {
				return envTestPluginDir(t, inst, filepath.Join("tools", "mkt", "plugins", "niwa"), "niwa")
			},
			want: "inside the instance, where the worker can write it",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := copyTestInstance(t)
			listed := tc.copyPath(t, inst)
			plugins := []workspace.LaunchPlugin{{Name: tc.plugin, Root: listed}}
			if tc.plugin != "niwa" {
				niwa := niwaOwnTestTree(t, inst)
				plugins = append(plugins, workspace.LaunchPlugin{Name: "niwa", Root: niwa})
			}
			writeDeclaredTestList(t, inst, plugins, nil)

			got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
			if err == nil {
				t.Fatalf("launchplan.MergeDeclaredPlugins accepted %s and launched %q", listed, got.PluginDirs)
			}
			for _, want := range []string{
				launchplan.DeclaredPluginsErrorPrefix,
				`plugin "` + tc.plugin + `": its copy`,
				tc.want,
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// TestMergeDeclaredPlugins_RealDirectoryInTheInstance pins the layouts with
// no link involved that dispatched before resolving links was part of the
// check: a real directory inside the instance at the path apply listed
// still dispatches, and the launch names that path.
func TestMergeDeclaredPlugins_RealDirectoryInTheInstance(t *testing.T) {
	cases := []struct {
		name string
		// rel is the listed copy's path under the instance.
		rel string
		// workspaceRoot makes the instance's parent a workspace root, as in a
		// workspace of several instances.
		workspaceRoot bool
	}{
		{
			name: "a single-instance repo: marketplace, the instance's own clone",
			rel:  filepath.Join("tools", "mkt", "plugins", "demo"),
		},
		{
			name:          "a managed copy never fetched, so apply listed the instance's clone",
			rel:           filepath.Join("tools", "mkt", "plugins", "demo"),
			workspaceRoot: true,
		},
		{
			name: "a github marketplace fetched into the instance as a real directory",
			rel:  filepath.Join(".niwa", "marketplaces", "demo-market", "plugins", "demo"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := canonicalTempDir(t)
			if tc.workspaceRoot {
				if err := os.MkdirAll(filepath.Join(parent, workspace.StateDir), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(parent, workspace.StateDir, workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"w\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			inst := filepath.Join(parent, "inst")
			if err := os.MkdirAll(filepath.Join(inst, workspace.StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			hostStoreRelease(t, inst)
			demo := envTestPluginDir(t, inst, tc.rel, "demo")
			niwa := niwaOwnTestTree(t, inst)
			writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)

			got, err := launchplan.MergeDeclaredPlugins(nil, inst, map[string]bool{"mkt": true})
			if err != nil {
				t.Fatalf("launchplan.MergeDeclaredPlugins refused a real directory at the listed path, which dispatched before: %v", err)
			}
			if want := []string{demo, niwa}; !slices.Equal(got.PluginDirs, want) {
				t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, want)
			}
		})
	}
}

// TestMergeDeclaredPlugins_LaunchesTheListedPath checks a copy reached
// through an in-instance link into the host plugin store is accepted and
// launched by the path apply listed, so the record keeps the configured path
// and resume and retask check it again as it stands then.
func TestMergeDeclaredPlugins_LaunchesTheListedPath(t *testing.T) {
	inst := copyTestInstance(t)
	niwa := niwaOwnTestTree(t, inst)
	listed, _ := linkedDeclaredCopy(t, inst, hostStoreRelease(t, inst))
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: listed}, {Name: "niwa", Root: niwa}}, nil)

	got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
	if err != nil {
		t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
	}
	if want := []string{listed, niwa}; !slices.Equal(got.PluginDirs, want) {
		t.Fatalf("plugin dirs = %q, want the listed paths %q", got.PluginDirs, want)
	}
}

// seamHomeStore points the enginebase.HomeDir seam at a fresh home and HOME at a
// different fresh directory, so a lookup that skipped the seam would find the
// other one. It returns both homes. Nothing here reaches the developer's own
// home: both are temporary directories.
func seamHomeStore(t *testing.T) (seamHome, envHome string) {
	t.Helper()
	seamHome = canonicalTempDir(t)
	envHome = canonicalTempDir(t)
	t.Setenv("HOME", envHome)
	prev := enginebase.HomeDir
	enginebase.HomeDir = func() string { return seamHome }
	t.Cleanup(func() { enginebase.HomeDir = prev })
	return seamHome, envHome
}

// TestMergeDeclaredPlugins_HostPluginStoreFromTheHomeSeam checks the host
// plugin store a link inside the instance may lead into is found through the
// enginebase.HomeDir seam, so the rule can be tested entirely under a fixture home:
// a link into the store under the seam's home is launched, and a link into
// the same layout under HOME, when HOME names another directory, is refused
// as outside the store. With no home from the seam there is no store, and
// the link is refused.
func TestMergeDeclaredPlugins_HostPluginStoreFromTheHomeSeam(t *testing.T) {
	t.Run("the store under the seam's home", func(t *testing.T) {
		seamHome, _ := seamHomeStore(t)
		inst := copyTestInstance(t)
		store := pluginstore.Dir(seamHome, filepath.Dir(inst))
		if got := launchplan.HostPluginStoreDir(inst); got != store {
			t.Fatalf("launchplan.HostPluginStoreDir = %q, want the store under the seam's home %q", got, store)
		}
		niwa := niwaOwnTestTree(t, inst)
		listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(store, "release"))
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: listed}, {Name: "niwa", Root: niwa}}, nil)

		got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
		if err != nil {
			t.Fatalf("launchplan.MergeDeclaredPlugins refused a link into the store under the seam's home: %v", err)
		}
		if want := []string{listed, niwa}; !slices.Equal(got.PluginDirs, want) {
			t.Fatalf("plugin dirs = %q, want the listed paths %q", got.PluginDirs, want)
		}
	})

	t.Run("the same layout under HOME", func(t *testing.T) {
		_, envHome := seamHomeStore(t)
		inst := copyTestInstance(t)
		niwa := niwaOwnTestTree(t, inst)
		listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(pluginstore.Dir(envHome, filepath.Dir(inst)), "release"))
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: listed}, {Name: "niwa", Root: niwa}}, nil)

		got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
		if err == nil {
			t.Fatalf("launchplan.MergeDeclaredPlugins accepted a link into a store under HOME rather than the seam's home and launched %q", got.PluginDirs)
		}
		if want := "outside the workspace's host plugin store"; !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	})

	t.Run("no home from the seam", func(t *testing.T) {
		_, envHome := seamHomeStore(t)
		enginebase.HomeDir = func() string { return "" }
		inst := copyTestInstance(t)
		if got := launchplan.HostPluginStoreDir(inst); got != "" {
			t.Fatalf("launchplan.HostPluginStoreDir = %q with no home from the seam, want none", got)
		}
		niwa := niwaOwnTestTree(t, inst)
		listed, _ := linkedDeclaredCopy(t, inst, filepath.Join(pluginstore.Dir(envHome, filepath.Dir(inst)), "release"))
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: listed}, {Name: "niwa", Root: niwa}}, nil)

		if got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil); err == nil {
			t.Fatalf("launchplan.MergeDeclaredPlugins accepted a linked copy with no host plugin store and launched %q", got.PluginDirs)
		}
	})
}

// TestMergeDeclaredPlugins_NiwaOwnTree checks niwa's own tree, which apply
// extracts into the instance at .niwa/plugin/niwa, is still launched from
// there while it holds the tree this niwa embeds, and that the exemption
// covers that path only: the same tree reached through a link to elsewhere in
// the instance is refused, and so is the tree at its own path once anything
// in it differs from the embed.
func TestMergeDeclaredPlugins_NiwaOwnTree(t *testing.T) {
	t.Run("at the path apply extracts it to", func(t *testing.T) {
		inst := copyTestInstance(t)
		niwa := niwaOwnTestTree(t, inst)
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)

		got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
		if err != nil {
			t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
		}
		if !slices.Equal(got.PluginDirs, []string{niwa}) {
			t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, []string{niwa})
		}
	})
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, niwa string)
		want  string
	}{
		{"with a skill edited", func(t *testing.T, niwa string) {
			if err := os.WriteFile(filepath.Join(niwa, niwaOwnTestSkill), []byte("planted\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, filepath.ToSlash(niwaOwnTestSkill) + " was changed"},
		{"with a hooks file added", func(t *testing.T, niwa string) {
			if err := os.MkdirAll(filepath.Join(niwa, "hooks"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(niwa, "hooks", "hooks.json"), []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "hooks is not part of niwa's own plugin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := copyTestInstance(t)
			niwa := niwaOwnTestTree(t, inst)
			tc.spoil(t, niwa)
			writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)

			got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
			if err == nil {
				t.Fatalf("launchplan.MergeDeclaredPlugins launched a changed copy of niwa's own plugin: %q", got.PluginDirs)
			}
			for _, want := range []string{launchplan.DeclaredPluginsErrorPrefix, `plugin "niwa"`, tc.want, "niwa apply"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
	t.Run("linked to elsewhere in the instance", func(t *testing.T) {
		inst := copyTestInstance(t)
		if err := os.MkdirAll(filepath.Join(inst, ".niwa", "plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		other := envTestPluginDir(t, inst, filepath.Join("work", "niwa"), "niwa")
		niwa := filepath.Join(inst, ".niwa", "plugin", "niwa")
		if err := os.Symlink(other, niwa); err != nil {
			t.Fatal(err)
		}
		writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)

		got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
		if err == nil {
			t.Fatalf("launchplan.MergeDeclaredPlugins accepted a linked niwa tree and launched %q", got.PluginDirs)
		}
		if !strings.Contains(err.Error(), "where the worker can write it") {
			t.Errorf("error %q, want the worker-can-write refusal", err)
		}
	})
}
