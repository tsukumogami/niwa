package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/pinnedplugin"
)

// pinnedInstance is an instance with everything installed at its pin, under a
// HOME that says so. Plugin commands are recorded, never run.
func pinnedInstance(t *testing.T) (*pinnedplugin.Fixture, *[][]string) {
	t.Helper()
	f := pinnedplugin.New(t)
	t.Setenv("HOME", f.Home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return f, recordPluginCalls(t, nil)
}

// pinnedCommands is what the pre-warm runs for the fixture's marketplace at
// ref.
func pinnedCommands(f *pinnedplugin.Fixture, ref string) [][]string {
	return [][]string{
		{f.Instance, "marketplace", "add", pinnedplugin.Repo + "#" + ref, "--scope", "local"},
		{f.Instance, "install", pinnedplugin.Plugin, "--scope", "local"},
		{f.Instance, "update", pinnedplugin.Plugin, "--scope", "local"},
	}
}

func TestPrewarm_RunsNothingWhenEverythingIsInstalledAtItsPin(t *testing.T) {
	f, calls := pinnedInstance(t)
	before, err := os.ReadFile(f.LocalSettings)
	if err != nil {
		t.Fatal(err)
	}

	prewarmDeclaredPlugins(f.Instance, nil, false)

	if len(*calls) != 0 {
		t.Errorf("ran %v, want no command", *calls)
	}
	after, err := os.ReadFile(f.LocalSettings)
	if err != nil || string(after) != string(before) {
		t.Errorf("settings.local.json changed by a skipped pre-warm (read error %v)", err)
	}
}

// Every case breaks one thing the skip rests on, and the full set of commands
// has to run.
func TestPrewarm_RunsTheCommandsWithoutProof(t *testing.T) {
	replace := pinnedplugin.Replace
	cases := []struct {
		name  string
		spoil func(t *testing.T, f *pinnedplugin.Fixture)
		ref   string
	}{
		{name: "enabled but never installed", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Write(t, f.Installed, `{"version": 2, "plugins": {}}`)
		}},
		{name: "installed for another instance only", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			replace(t, f.Installed, f.Instance, f.Instance+"-2")
		}},
		{name: "installed at another commit", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			replace(t, f.Installed, f.Commit, strings.Repeat("0", 40))
		}},
		{name: "installed copy gone", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			if err := os.RemoveAll(f.Copy); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "changed pin", ref: "v2.0.0", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			replace(t, f.Settings, pinnedplugin.Ref, "v2.0.0")
		}},
		{name: "pin names a branch", ref: "main", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			for _, path := range []string{f.Settings, f.LocalSettings, f.Registry} {
				replace(t, path, pinnedplugin.Ref, "main")
			}
			f.Git(t, "checkout", "-q", "main")
		}},
		{name: "installed plugins file absent", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			if err := os.Remove(f.Installed); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "installed plugins file unreadable", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Write(t, f.Installed, `{not json`)
		}},
		{name: "installed plugins file in an unknown format", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			replace(t, f.Installed, `"version": 2`, `"version": 3`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, calls := pinnedInstance(t)
			tc.spoil(t, f)
			ref := tc.ref
			if ref == "" {
				ref = pinnedplugin.Ref
			}

			prewarmDeclaredPlugins(f.Instance, nil, false)

			if want := pinnedCommands(f, ref); !reflect.DeepEqual(*calls, want) {
				t.Errorf("ran %v, want %v", *calls, want)
			}
		})
	}
}

// One plugin of a marketplace that isn't installed brings back the commands
// for all of them.
func TestPrewarm_OneMissingPluginRunsItsMarketplacesCommands(t *testing.T) {
	f, calls := pinnedInstance(t)
	for _, path := range []string{f.Settings, f.LocalSettings} {
		pinnedplugin.Replace(t, path, `"demo@demo": true`, `"demo@demo": true, "extra@demo": true`)
	}

	prewarmDeclaredPlugins(f.Instance, nil, false)

	want := append(pinnedCommands(f, pinnedplugin.Ref),
		[]string{f.Instance, "install", "extra@demo", "--scope", "local"},
		[]string{f.Instance, "update", "extra@demo", "--scope", "local"})
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("ran %v, want %v", *calls, want)
	}
}

// Marketplaces that follow a branch or sit in a directory run what they always
// did, beside a pinned one that is skipped.
func TestPrewarm_UnpinnedMarketplacesKeepTheirCommands(t *testing.T) {
	f, calls := pinnedInstance(t)
	dir := filepath.Join(f.Home, "tools")
	pinnedplugin.Write(t, f.Settings, `{
	  "enabledPlugins": {"demo@demo": true, "branch@branch": true, "tools@tools": true},
	  "extraKnownMarketplaces": {
	    "branch": {"source": {"source": "github", "repo": "org/branch"}},
	    "demo": {"source": {"source": "github", "repo": "org/demo", "ref": "v1.0.0"}},
	    "tools": {"source": {"source": "directory", "path": "`+dir+`"}}
	  }
	}`)

	prewarmDeclaredPlugins(f.Instance, nil, false)

	want := [][]string{
		{f.Instance, "marketplace", "add", "org/branch", "--scope", "local"},
		{f.Instance, "marketplace", "add", dir, "--scope", "local"},
		{f.Instance, "install", "branch@branch", "--scope", "local"},
		{f.Instance, "install", "tools@tools", "--scope", "local"},
	}
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("ran %v, want %v", *calls, want)
	}
}
