package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/testutil/pinnedplugin"
	"github.com/tsukumogami/niwa/internal/workspace"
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

	provision.PrewarmDeclaredPluginsWith(context.Background(), f.Instance, nil, false)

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
		{name: "installed copy incomplete", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Remove(t, filepath.Join(f.Copy, "skills"))
		}},
		{name: "instance removed and made again at the same path", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
			// The record outlives the instance; what the commands wrote in it
			// doesn't.
			pinnedplugin.Remove(t, f.LocalSettings)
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
			// Reading a directory fails for every user, root included.
			pinnedplugin.Remove(t, f.Installed)
			if err := os.Mkdir(f.Installed, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "installed plugins file not JSON", spoil: func(t *testing.T, f *pinnedplugin.Fixture) {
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

			provision.PrewarmDeclaredPluginsWith(context.Background(), f.Instance, nil, false)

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

	provision.PrewarmDeclaredPluginsWith(context.Background(), f.Instance, nil, false)

	want := append(pinnedCommands(f, pinnedplugin.Ref),
		[]string{f.Instance, "install", "extra@demo", "--scope", "local"},
		[]string{f.Instance, "update", "extra@demo", "--scope", "local"})
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("ran %v, want %v", *calls, want)
	}
}

// A skipped marketplace leaves settings.local.json and niwa's record of it as
// they were, so the removal rule, which `niwa cleanup` follows, still takes the
// file as niwa's own.
func TestApply_ASkippedMarketplaceKeepsTheSettingsRecord(t *testing.T) {
	w := newSettingsRecordWorkspace(t)
	configDir := filepath.Join(w.root, config.ConfigDir)
	cfg := w.config(t, pinnedplugin.Ref)
	if _, err := w.applier.Create(context.Background(), cfg, configDir, w.root, "demo-ws"); err != nil {
		t.Fatalf("create: %v", err)
	}
	instance, err := filepath.EvalSymlinks(w.instance)
	if err != nil {
		t.Fatal(err)
	}
	pinnedplugin.Install(t, os.Getenv("HOME"), instance)
	calls := recordPluginCalls(t, nil)
	settings := filepath.Join(w.instance, ".claude", "settings.local.json")
	before := hashOf(t, settings)
	if got := settingsRecordHash(t, w.instance); got != before {
		t.Fatalf("the new instance's record is %q for a file hashing to %q, so this test proves nothing", got, before)
	}

	if err := w.applier.Apply(context.Background(), cfg, configDir, w.instance); err != nil {
		t.Fatalf("apply: %v", err)
	}

	if len(*calls) != 0 {
		t.Errorf("ran %v, want no command", *calls)
	}
	if hashOf(t, settings) != before {
		t.Error("the apply changed settings.local.json")
	}
	if got := settingsRecordHash(t, w.instance); got != before {
		t.Errorf("the record's hash is %q, want %q", got, before)
	}
	if got := w.outsideEvidence(t); got != "" {
		t.Errorf("the removal rule keeps the instance: %s", got)
	}
}

// settingsRecordHash is the content hash niwa's state records for the
// instance's settings.local.json, or "" with no record.
func settingsRecordHash(t *testing.T, instance string) string {
	t.Helper()
	state, err := workspace.LoadState(instance)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(instance, filepath.FromSlash(workspace.ProvisionedLocalSettingsRel))
	for _, mf := range state.ManagedFiles {
		if filepath.Clean(mf.Path) == want {
			return mf.ContentHash
		}
	}
	return ""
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
	    "demo": {"source": {"source": "github", "repo": "testorg/demo", "ref": "v1.0.0"}},
	    "tools": {"source": {"source": "directory", "path": "`+dir+`"}}
	  }
	}`)

	provision.PrewarmDeclaredPluginsWith(context.Background(), f.Instance, nil, false)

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
