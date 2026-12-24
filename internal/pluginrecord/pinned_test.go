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

// rerelease edits the marketplace manifest and moves the tag, the clone and the
// install record to a commit that has the edit.
func rerelease(t *testing.T, f *pinnedplugin.Fixture, old, new string) {
	t.Helper()
	pinnedplugin.Replace(t, filepath.Join(f.Clone, ".claude-plugin", "marketplace.json"), old, new)
	f.Git(t, "commit", "-q", "-a", "-m", "again")
	f.Git(t, "tag", "-f", pinnedplugin.Ref)
	pinnedplugin.Replace(t, f.Installed, f.Commit, f.Git(t, "rev-parse", "HEAD"))
}

// The caller's GIT_* variables, as under a git hook, don't redirect the reads.
func TestCheckPinnedInstall_IgnoresTheCallersGitVariables(t *testing.T) {
	f := pinnedplugin.New(t)
	for _, name := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		t.Setenv(name, t.TempDir())
	}
	if err := CheckPinnedInstall(context.Background(), f.Instance, demoMarketplace(), WithBaseDir(f.Home)); err != nil {
		t.Errorf("not proven: %v", err)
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
		"a file Claude Code added to the installed copy": func(t *testing.T, f *pinnedplugin.Fixture) {
			pinnedplugin.Write(t, filepath.Join(f.Copy, ".in_use", "1"), "")
		},
		"a plugin that is the whole repository": func(t *testing.T, f *pinnedplugin.Fixture) {
			f.Git(t, "mv", "plugins/demo/skills", "skills")
			f.Git(t, "mv", "plugins/demo/.claude-plugin/plugin.json", ".claude-plugin/plugin.json")
			rerelease(t, f, `./plugins/demo`, `./`)
			manifest, err := os.ReadFile(filepath.Join(f.Clone, ".claude-plugin", "marketplace.json"))
			if err != nil {
				t.Fatal(err)
			}
			pinnedplugin.Write(t, filepath.Join(f.Copy, ".claude-plugin", "marketplace.json"), string(manifest))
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

// A record under the path of a link to the instance isn't this instance's.
func TestCheckPinnedInstall_RecordUnderALinksPath(t *testing.T) {
	f := pinnedplugin.New(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.Instance, link); err != nil {
		t.Fatal(err)
	}
	pinnedplugin.Replace(t, f.Installed, f.Instance, link)
	err := CheckPinnedInstall(context.Background(), link, demoMarketplace(), WithBaseDir(f.Home))
	if err == nil || !strings.Contains(err.Error(), "not installed for this instance") {
		t.Errorf("got %v, want the record passed over", err)
	}
}

// Each case breaks one condition, and the message has to name that one, so no
// case passes for another's reason.
func TestCheckPinnedInstall_NotProven(t *testing.T) {
	replace := pinnedplugin.Replace
	skill := filepath.Join("skills", "demo", "SKILL.md")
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
		{"local settings with another repository", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.LocalSettings, pinnedplugin.Repo, "testorg/other")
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
		{"registered from another repository", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, f.Registry, pinnedplugin.Repo, "testorg/other")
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
		{"plugin cache moved by its variable", func(t *testing.T, _ *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			t.Setenv("CLAUDE_CODE_PLUGIN_CACHE_DIR", t.TempDir())
		}, "plugin folder"},
		{"plugin folder moved by its variable", func(t *testing.T, _ *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			t.Setenv("CLAUDE_CODE_USE_COWORK_PLUGINS", "1")
		}, "plugin folder"},
		{"relative configuration directory", func(t *testing.T, _ *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			t.Setenv("CLAUDE_CONFIG_DIR", "elsewhere")
		}, "plugin folder"},
		{"a file deleted from the clone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Remove(t, filepath.Join(f.Source, skill))
		}, "SKILL.md"},
		{"a file changed in the clone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, filepath.Join(f.Source, skill), "# Edited by hand\n")
		}, "isn't as released"},
		{"marketplace manifest deleted from the clone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Remove(t, filepath.Join(f.Clone, ".claude-plugin", "marketplace.json"))
		}, "marketplace.json"},
		{"marketplace manifest cut short in the clone", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, filepath.Join(f.Clone, ".claude-plugin", "marketplace.json"), "{")
		}, "marketplace.json"},
		{"installed copy missing a link", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Remove(t, filepath.Join(f.Copy, pinnedplugin.Link))
		}, "alias.md"},
		{"installed copy with a file in place of a link", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			// As long as the link's target, so only its type differs.
			pinnedplugin.Remove(t, filepath.Join(f.Copy, pinnedplugin.Link))
			pinnedplugin.Write(t, filepath.Join(f.Copy, pinnedplugin.Link), "SKILL.md")
		}, "isn't as released"},
		{"installed copy missing a file", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Remove(t, filepath.Join(f.Copy, "skills"))
		}, "SKILL.md"},
		{"installed copy with a file cut short", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			pinnedplugin.Write(t, filepath.Join(f.Copy, skill), "#")
		}, "isn't as released"},
		{"plugin with dependencies", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			replace(t, filepath.Join(f.Copy, ".claude-plugin", "plugin.json"), `"name": "demo"`, `"name": "demo", "dependencies": ["other"]`)
		}, "it declares dependencies"},
		{"marketplace entry with dependencies", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			rerelease(t, f, `[{"name": "demo"`, `[{"name": "demo", "dependencies": ["other"]`)
		}, "marketplace entry declares dependencies"},
		{"plugin from another repository", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			rerelease(t, f, `"./plugins/demo"`, `{"source": "github", "repo": "org/other"}`)
		}, "marketplace's own files"},
		{"plugin directory outside the marketplace", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			rerelease(t, f, `./plugins/demo`, `./../demo`)
		}, "names no directory"},
		{"plugin not in the marketplace", func(t *testing.T, f *pinnedplugin.Fixture, _ *PinnedMarketplace) {
			rerelease(t, f, `[{"name": "demo"`, `[{"name": "other"`)
		}, "names no directory"},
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
