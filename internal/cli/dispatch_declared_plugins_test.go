package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover the merge of a leave_user_config instance's plugin list
// into a Claude Code worker's launch environment.

// declaredTestInstance makes an instance directory holding niwa's own copy
// and a link to a declared plugin "demo" in the host plugin store, and
// returns the instance path and the two copies' listed paths.
func declaredTestInstance(t *testing.T) (inst, demo, niwa string) {
	t.Helper()
	inst = copyTestInstance(t)
	demo, _ = linkedDeclaredCopy(t, inst, hostStoreRelease(t, inst))
	niwa = niwaOwnTestTree(t, inst)
	return inst, demo, niwa
}

// writeDeclaredTestList writes the plugin list into inst at mode 0600.
func writeDeclaredTestList(t *testing.T, inst string, plugins []workspace.LaunchPlugin, unresolved []string) {
	t.Helper()
	if unresolved == nil {
		unresolved = []string{}
	}
	data, err := json.Marshal(workspace.LaunchPlugins{
		Schema:     workspace.LaunchPluginsSchema,
		Plugins:    plugins,
		Unresolved: unresolved,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := workspace.LaunchPluginsPath(inst)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMergeDeclaredPlugins_AfterTheCallers(t *testing.T) {
	inst, demo, niwa := declaredTestInstance(t)
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)

	callerPlugin := envTestPluginDir(t, t.TempDir(), "mine", "mine")
	callerPath := envTestDir(t, t.TempDir(), "bin")
	caller := &launchplan.Environment{PathDirs: []string{callerPath}, PluginDirs: []string{callerPlugin}, PluginNames: []string{"mine"}}

	got, err := launchplan.MergeDeclaredPlugins(caller, inst, nil)
	if err != nil {
		t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
	}
	if want := []string{callerPlugin, demo, niwa}; !slices.Equal(got.PluginDirs, want) {
		t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, want)
	}
	if want := []string{"mine", "demo", "niwa"}; !slices.Equal(got.PluginNames, want) {
		t.Errorf("plugin names = %q, want %q", got.PluginNames, want)
	}
	if !slices.Equal(got.PathDirs, []string{callerPath}) {
		t.Errorf("path dirs = %q, want the caller's", got.PathDirs)
	}
	if !slices.Equal(caller.PluginDirs, []string{callerPlugin}) {
		t.Errorf("the caller's environment was changed: %q", caller.PluginDirs)
	}
}

func TestMergeDeclaredPlugins_WithoutACallerEnvironment(t *testing.T) {
	inst, demo, niwa := declaredTestInstance(t)
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)

	got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
	if err != nil {
		t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
	}
	if got == nil {
		t.Fatal("got no environment, want the declared plugins")
	}
	if want := []string{demo, niwa}; !slices.Equal(got.PluginDirs, want) {
		t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, want)
	}
	if len(got.PathDirs) != 0 {
		t.Errorf("path dirs = %q, want none", got.PathDirs)
	}
}

// TestMergeDeclaredPlugins_CallersNameWins checks a listed plugin whose name
// the caller already supplied is dropped, niwa's own included, and that the
// caller's copy isn't checked against the list's.
func TestMergeDeclaredPlugins_CallersNameWins(t *testing.T) {
	inst, demo, niwa := declaredTestInstance(t)
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)

	callerDemo := envTestPluginDir(t, t.TempDir(), "demo", "demo")
	callerNiwa := envTestPluginDir(t, t.TempDir(), "niwa", "niwa")
	caller := &launchplan.Environment{PluginDirs: []string{callerDemo, callerNiwa}, PluginNames: []string{"demo", "niwa"}}

	got, err := launchplan.MergeDeclaredPlugins(caller, inst, nil)
	if err != nil {
		t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
	}
	if want := []string{callerDemo, callerNiwa}; !slices.Equal(got.PluginDirs, want) {
		t.Errorf("plugin dirs = %q, want only the caller's %q", got.PluginDirs, want)
	}
}

// TestMergeDeclaredPlugins_CallerSuppliesAnUnresolvedPlugin checks a plugin
// apply couldn't find a copy of doesn't refuse the dispatch when the caller
// supplies it, while one the caller doesn't supply still does.
func TestMergeDeclaredPlugins_CallerSuppliesAnUnresolvedPlugin(t *testing.T) {
	inst, _, niwa := declaredTestInstance(t)
	writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, []string{"demo"})

	callerDemo := envTestPluginDir(t, t.TempDir(), "demo", "demo")
	caller := &launchplan.Environment{PluginDirs: []string{callerDemo}, PluginNames: []string{"demo"}}
	got, err := launchplan.MergeDeclaredPlugins(caller, inst, nil)
	if err != nil {
		t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
	}
	if want := []string{callerDemo, niwa}; !slices.Equal(got.PluginDirs, want) {
		t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, want)
	}

	other := &launchplan.Environment{PluginDirs: []string{envTestPluginDir(t, t.TempDir(), "mine", "mine")}, PluginNames: []string{"mine"}}
	if _, err := launchplan.MergeDeclaredPlugins(other, inst, nil); err == nil || !strings.Contains(err.Error(), `no copy of the plugin "demo"`) {
		t.Errorf("launchplan.MergeDeclaredPlugins with demo not supplied = %v, want the unresolved refusal", err)
	}
}

// TestMergeDeclaredPlugins_ManagedMarketplaceCopy checks the one place
// outside the instance a declared copy may be: the workspace root's managed
// copy of one of the instance's repos, at
// <root>/.niwa/marketplaces/<repo>/current, resolving into that repo's own
// checkouts. Every other path is refused, whether it differs as written or
// only once its links are resolved.
func TestMergeDeclaredPlugins_ManagedMarketplaceCopy(t *testing.T) {
	mkt := map[string]bool{"mkt": true}
	cases := []struct {
		name string
		// notRoot leaves the workspace config out of the instance's parent.
		notRoot bool
		repos   map[string]bool
		// copyPath prepares and returns the path the list names, given the
		// workspace root and the managed copy of "mkt".
		copyPath    func(t *testing.T, root, market string) string
		wantRefusal bool
	}{
		{
			name:  "the managed copy of an instance repo",
			repos: mkt,
			copyPath: func(t *testing.T, _, market string) string {
				return filepath.Join(market, "current", "plugins", "demo")
			},
		},
		{
			name:    "parent isn't a workspace root",
			notRoot: true,
			repos:   mkt,
			copyPath: func(t *testing.T, _, market string) string {
				return filepath.Join(market, "current", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "repo the instance doesn't have",
			repos: map[string]bool{"other": true},
			copyPath: func(t *testing.T, _, market string) string {
				return filepath.Join(market, "current", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "instance state unreadable",
			repos: nil,
			copyPath: func(t *testing.T, _, market string) string {
				return filepath.Join(market, "current", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "sibling instance under the workspace root",
			repos: mkt,
			copyPath: func(t *testing.T, root, _ string) string {
				return envTestPluginDir(t, root, filepath.Join("other-inst", "tools", "mkt", "plugins", "demo"), "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "elsewhere in the workspace root's .niwa",
			repos: mkt,
			copyPath: func(t *testing.T, root, _ string) string {
				return envTestPluginDir(t, root, filepath.Join(".niwa", "plugins", "demo"), "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "dot-dot out of the managed copy",
			repos: mkt,
			copyPath: func(t *testing.T, root, market string) string {
				envTestPluginDir(t, root, filepath.Join(".niwa", "marketplaces", "other", "plugins", "demo"), "demo")
				return market + string(filepath.Separator) + filepath.Join("current", "..", "..", "other", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "a dot element before current",
			repos: mkt,
			copyPath: func(t *testing.T, _, market string) string {
				return market + string(filepath.Separator) + "." + string(filepath.Separator) + filepath.Join("current", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "a checkout named directly, not through current",
			repos: mkt,
			copyPath: func(t *testing.T, _, market string) string {
				return filepath.Join(market, "checkouts", "abc123", "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "current linked outside the checkouts",
			repos: mkt,
			copyPath: func(t *testing.T, _, market string) string {
				elsewhere := t.TempDir()
				envTestPluginDir(t, elsewhere, filepath.Join("plugins", "demo"), "demo")
				current := filepath.Join(market, "current")
				if err := os.Remove(current); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(elsewhere, current); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(current, "plugins", "demo")
			},
			wantRefusal: true,
		},
		{
			name:  "plugin directory linked outside the checkouts",
			repos: mkt,
			copyPath: func(t *testing.T, _, market string) string {
				outside := envTestPluginDir(t, t.TempDir(), "demo", "demo")
				if err := os.Symlink(outside, filepath.Join(market, "checkouts", "abc123", "plugins", "linked")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(market, "current", "plugins", "linked")
			},
			wantRefusal: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			if !tc.notRoot {
				if err := os.WriteFile(filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"w\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			market := filepath.Join(root, workspace.StateDir, "marketplaces", "mkt")
			envTestPluginDir(t, market, filepath.Join("checkouts", "abc123", "plugins", "demo"), "demo")
			if err := os.Symlink(filepath.Join(market, "checkouts", "abc123"), filepath.Join(market, "current")); err != nil {
				t.Fatal(err)
			}
			demo := tc.copyPath(t, root, market)

			inst := filepath.Join(root, "inst")
			if err := os.MkdirAll(filepath.Join(inst, workspace.StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			niwa := niwaOwnTestTree(t, inst)
			writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)

			got, err := launchplan.MergeDeclaredPlugins(nil, inst, tc.repos)
			if tc.wantRefusal {
				if err == nil || !strings.Contains(err.Error(), "is outside the instance") {
					t.Fatalf("launchplan.MergeDeclaredPlugins = %+v, %v; want the outside-the-instance refusal", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("launchplan.MergeDeclaredPlugins: %v", err)
			}
			if want := []string{demo, niwa}; !slices.Equal(got.PluginDirs, want) {
				t.Errorf("plugin dirs = %q, want %q", got.PluginDirs, want)
			}
		})
	}
}

func TestMergeDeclaredPlugins_Refusals(t *testing.T) {
	cases := []struct {
		name string
		// setup prepares inst after the default list is written and may
		// replace the list.
		setup func(t *testing.T, inst, demo, niwa string)
		want  string
	}{
		{
			name: "missing list",
			setup: func(t *testing.T, inst, _, _ string) {
				if err := os.Remove(workspace.LaunchPluginsPath(inst)); err != nil {
					t.Fatal(err)
				}
			},
			want: "the launch plugin list is missing",
		},
		{
			name: "unresolved plugin",
			setup: func(t *testing.T, inst, _, niwa string) {
				writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, []string{"demo"})
			},
			want: `no copy of the plugin "demo"`,
		},
		{
			name: "copy gone",
			setup: func(t *testing.T, _, demo, _ string) {
				if err := os.RemoveAll(demo); err != nil {
					t.Fatal(err)
				}
			},
			want: `plugin "demo": its copy`,
		},
		{
			name: "manifest names another plugin",
			setup: func(t *testing.T, _, demo, _ string) {
				if err := os.WriteFile(filepath.Join(demo, ".claude-plugin", "plugin.json"), []byte(`{"name":"other"}`), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: `names the plugin "other"`,
		},
		{
			name: "list others can write",
			setup: func(t *testing.T, inst, _, _ string) {
				if err := os.Chmod(workspace.LaunchPluginsPath(inst), 0o666); err != nil {
					t.Fatal(err)
				}
			},
			want: "mode is 0666",
		},
		{
			name: "list not a regular file",
			setup: func(t *testing.T, inst, _, _ string) {
				path := workspace.LaunchPluginsPath(inst)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			want: "not a regular file",
		},
		{
			name: "copy outside the instance",
			setup: func(t *testing.T, inst, _, niwa string) {
				outside := envTestPluginDir(t, t.TempDir(), "demo", "demo")
				writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: outside}, {Name: "niwa", Root: niwa}}, nil)
			},
			want: "is outside the instance",
		},
		{
			name: "copy in the instance written with a dot element",
			setup: func(t *testing.T, inst, demo, niwa string) {
				unclean := filepath.Dir(demo) + string(filepath.Separator) + "." + string(filepath.Separator) + filepath.Base(demo)
				writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: unclean}, {Name: "niwa", Root: niwa}}, nil)
			},
			want: "is outside the instance",
		},
		{
			name: "copy writable by everyone",
			setup: func(t *testing.T, _, demo, _ string) {
				if err := os.Chmod(demo, 0o777); err != nil {
					t.Fatal(err)
				}
			},
			want: "is writable by everyone",
		},
		{
			name: "relative root",
			setup: func(t *testing.T, inst, _, niwa string) {
				writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: "tools/demo"}, {Name: "niwa", Root: niwa}}, nil)
			},
			want: "must be an absolute path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst, demo, niwa := declaredTestInstance(t)
			writeDeclaredTestList(t, inst, []workspace.LaunchPlugin{{Name: "demo", Root: demo}, {Name: "niwa", Root: niwa}}, nil)
			tc.setup(t, inst, demo, niwa)

			got, err := launchplan.MergeDeclaredPlugins(nil, inst, nil)
			if err == nil {
				t.Fatalf("launchplan.MergeDeclaredPlugins = %+v, want a refusal", got)
			}
			var unusable *launchplan.UnusableError
			if !errors.As(err, &unusable) {
				t.Fatalf("error %T (%v), want *launchplan.UnusableError", err, err)
			}
			if unusable.RefusalReason() != clidoc.ReasonEnvironmentUnusable {
				t.Errorf("reason = %q, want %q", unusable.RefusalReason(), clidoc.ReasonEnvironmentUnusable)
			}
			if !strings.HasPrefix(err.Error(), launchplan.DeclaredPluginsErrorPrefix) {
				t.Errorf("error %q does not start with %q", err, launchplan.DeclaredPluginsErrorPrefix)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestDispatch_PluginListFollowsTheInstancesSetting checks a dispatch takes
// [claude] leave_user_config from the new instance's state, whatever the
// workspace configuration it read at the start says. With a state it can't
// read, the setting counts as on when that configuration has it on or the list
// is there. A list that is missing with the setting on refuses the launch.
func TestDispatch_PluginListFollowsTheInstancesSetting(t *testing.T) {
	const on, off, unreadable, missing = "on", "off", "unreadable", "missing"
	for _, tc := range []struct {
		name   string
		state  string
		config bool
		list   bool
		// refused: the launch is refused for the missing list. plugins: the
		// worker is given niwa's own plugin from the list.
		refused, plugins bool
	}{
		{name: "on, and the configuration agrees", state: on, config: true, list: true, plugins: true},
		{name: "on, the configuration read before had it off", state: on, list: true, plugins: true},
		{name: "on, the list missing", state: on, config: true, refused: true},
		{name: "on, the configuration read before had it off, the list missing", state: on, refused: true},
		{name: "off, and the configuration agrees", state: off},
		{name: "off, the configuration read before had it on", state: off, config: true},
		{name: "off, a list there", state: off, config: true, list: true},
		{name: "unreadable state, the configuration on", state: unreadable, config: true, list: true, plugins: true},
		{name: "unreadable state, the configuration on, the list missing", state: unreadable, config: true, refused: true},
		{name: "unreadable state, the configuration off, a list there", state: unreadable, list: true, plugins: true},
		{name: "unreadable state, the configuration off, no list", state: unreadable},
		{name: "no state file, the configuration on", state: missing, config: true, list: true, plugins: true},
		{name: "no state file, the configuration on, the list missing", state: missing, config: true, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, f := newDispatchGoldenFixture(t, false)
			if tc.config {
				writeClaudeTable(t, root, "leave_user_config = true")
			}
			var niwa string
			provisionFake := provisionInstanceFunc
			provisionInstanceFunc = func(ctx context.Context, root, config, prefix, sep string, n int) (provisionResult, error) {
				res, err := provisionFake(ctx, root, config, prefix, sep, n)
				if err != nil {
					return res, err
				}
				if tc.list {
					niwa = niwaOwnTestTree(t, res.Path)
					writeDeclaredTestList(t, res.Path, []workspace.LaunchPlugin{{Name: "niwa", Root: niwa}}, nil)
				}
				switch tc.state {
				case on:
					setLeaveUserConfig(t, res.Path)
				case unreadable:
					if err := os.WriteFile(filepath.Join(res.Path, workspace.StateDir, workspace.StateFile), []byte("{"), 0o644); err != nil {
						t.Fatal(err)
					}
				case missing:
					if err := os.Remove(filepath.Join(res.Path, workspace.StateDir, workspace.StateFile)); err != nil {
						t.Fatal(err)
					}
				}
				return res, nil
			}
			var argv []string
			launchFake := dispatchLaunch
			dispatchLaunch = func(ctx context.Context, req launchRequest) error {
				argv = req.Passthrough
				return launchFake(ctx, req)
			}

			_, stderr, _, err := runDispatchCommandLine(t, []string{"--detach", "do a thing"})
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "the launch plugin list is missing") {
					t.Fatalf("err = %v, want the missing-list refusal; stderr:\n%s", err, stderr)
				}
				if f.launchCalled != 0 || f.destroyCalled != 1 {
					t.Errorf("launched %d times and removed %d instances, want 0 and 1", f.launchCalled, f.destroyCalled)
				}
				return
			}
			if err != nil || f.launchCalled != 1 {
				t.Fatalf("err %v, launched %d times; want the dispatch to go on; stderr:\n%s", err, f.launchCalled, stderr)
			}
			var got, want []string
			for i, el := range argv {
				if el == "--plugin-dir" && i+1 < len(argv) {
					got = append(got, argv[i+1])
				}
			}
			if tc.plugins {
				want = []string{niwa}
			}
			if !slices.Equal(got, want) {
				t.Errorf("plugin dirs = %q, want %q", got, want)
			}
		})
	}
}
