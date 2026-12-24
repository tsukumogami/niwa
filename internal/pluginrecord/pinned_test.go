package pluginrecord

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/pinnedplugin"
)

func demoMarketplace() PinnedMarketplace {
	return PinnedMarketplace{
		Name: pinnedplugin.Marketplace, Repo: pinnedplugin.Repo, Ref: pinnedplugin.Ref,
		Plugins: []string{pinnedplugin.Plugin},
	}
}

func TestCheckPinnedInstall_Proven(t *testing.T) {
	cases := map[string]func(t *testing.T, f *pinnedplugin.Fixture){
		"as installed": func(*testing.T, *pinnedplugin.Fixture) {},
		"records of other instances": func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Replace(t, f.Installed, `[{`, `[`+f.Record("local", f.Instance+"-2", "0000")+`, {`)
		},
		"an installed plugin that is no longer enabled": func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Replace(t, f.Installed, `"plugins": {`,
				`"plugins": {"old@demo": [`+f.Record("local", f.Instance, "0000")+`], `)
			pinnedplugin.Replace(t, f.LocalSettings, `"demo@demo": true`, `"demo@demo": true, "old@demo": true`)
		},
		"a loose tag": func(t *testing.T, f *pinnedplugin.Fixture) {
			f.Git(t, "tag", "-d", pinnedplugin.Ref)
			f.Git(t, "tag", pinnedplugin.Ref)
		},
		"packed refs": func(t *testing.T, f *pinnedplugin.Fixture) {
			f.Git(t, "pack-refs", "--all")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := pinnedplugin.New(t)
			change(t, f)
			if err := CheckPinnedInstall(context.Background(), f.Instance, demoMarketplace(), WithBaseDir(f.Home)); err != nil {
				t.Errorf("not proven: %v", err)
			}
		})
	}
}

// Claude Code records an instance under its path with links resolved.
func TestCheckPinnedInstall_InstanceReachedThroughALink(t *testing.T) {
	f := pinnedplugin.New(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.Instance, link); err != nil {
		t.Fatal(err)
	}
	if err := CheckPinnedInstall(context.Background(), link, demoMarketplace(), WithBaseDir(f.Home)); err != nil {
		t.Errorf("not proven: %v", err)
	}
}

// Each case breaks one condition, and the message has to name that one, so no
// case passes for another's reason.
func TestCheckPinnedInstall_NotProven(t *testing.T) {
	replace := pinnedplugin.Replace
	cases := []struct {
		name  string
		spoil func(t *testing.T, f *pinnedplugin.Fixture, m *PinnedMarketplace)
		want  string
	}{
		{"no ref", func(_ *testing.T, _ *pinnedplugin.Fixture, m *PinnedMarketplace) {
			m.Ref = ""
		}, "isn't pinned"},
		{"no local settings", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			if err := os.Remove(f.LocalSettings); err != nil {
				t.Fatal(err)
			}
		}, "settings.local.json"},
		{"local settings at another pin", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.LocalSettings, pinnedplugin.Ref, "v0.9.0")
		}, "settings.local.json doesn't declare"},
		{"plugin disabled in local settings", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.LocalSettings, `"demo@demo": true`, `"demo@demo": false`)
		}, "doesn't enable"},
		{"marketplace not registered", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, f.Registry, `{}`)
		}, "isn't registered at"},
		{"registered at another pin", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Registry, pinnedplugin.Ref, "v0.9.0")
		}, "isn't registered at"},
		{"registry not JSON", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, f.Registry, `{not json`)
		}, "known_marketplaces.json"},
		{"no clone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			if err := os.RemoveAll(f.Clone); err != nil {
				t.Fatal(err)
			}
		}, "reading tag"},
		{"clone moved off the tag", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			f.Git(t, "commit", "-q", "--allow-empty", "-m", "later")
		}, "isn't checked out at tag"},
		{"branch checked out at the tag's commit", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			f.Git(t, "checkout", "-q", "main")
		}, "isn't checked out at tag"},
		{"pin is a commit", func(t *testing.T, f *pinnedplugin.Fixture, m *PinnedMarketplace) {
			for _, path := range []string{f.LocalSettings, f.Registry} {
				replace(t, path, pinnedplugin.Ref, f.Commit)
			}
			m.Ref = f.Commit
		}, "reading tag"},
		{"no record", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, f.Installed, `{"version": 2, "plugins": {}}`)
		}, "not installed for this instance"},
		{"another instance's record only", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Installed, f.Instance, f.Instance+"-2")
		}, "not installed for this instance"},
		{"project scope only", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Installed, `"local"`, `"project"`)
		}, "not installed for this instance"},
		{"a second record at another commit", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Installed, `}]`, `}, `+f.Record("project", f.Instance, "0000")+`]`)
		}, "not the pinned"},
		{"record without a commit", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Installed, `"gitCommitSha"`, `"other"`)
		}, "not the pinned"},
		{"installed copy gone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			if err := os.RemoveAll(f.Copy); err != nil {
				t.Fatal(err)
			}
		}, "plugin.json"},
		{"installed copy at another version", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, filepath.Join(f.Copy, ".claude-plugin", "plugin.json"), pinnedplugin.Version, "0.9.0")
		}, "recorded as"},
		{"records absent", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			if err := os.Remove(f.Installed); err != nil {
				t.Fatal(err)
			}
		}, "installed_plugins.json"},
		{"records not JSON", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, f.Installed, `{not json`)
		}, "installed_plugins.json"},
		{"records of another shape", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, f.Installed, `{"version": 2, "plugins": {"demo@demo": {"scope": "local"}}}`)
		}, "installed_plugins.json"},
		{"records of an unknown version", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Installed, `"version": 2`, `"version": 3`)
		}, "unknown version 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := pinnedplugin.New(t)
			m := demoMarketplace()
			tc.spoil(t, f, &m)
			err := CheckPinnedInstall(context.Background(), f.Instance, m, WithBaseDir(f.Home))
			if err == nil {
				t.Fatal("proven, want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q doesn't contain %q", err, tc.want)
			}
		})
	}
}
