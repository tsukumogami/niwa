package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// TestBuildLaunchPlugins_ConfigOrder checks the list follows the config's
// order rather than the name order ResolvePluginTrees returns, lists a name
// once, puts niwa's own last, and collects what didn't resolve.
func TestBuildLaunchPlugins_ConfigOrder(t *testing.T) {
	entries := []string{"zeta@m", "alpha", "missing@m", "alpha@other"}
	trees := []agentplan.PluginTree{{Name: "alpha", Root: "/i/a"}, {Name: "zeta", Root: "/i/z"}}

	got := buildLaunchPlugins(entries, trees, "/i/.niwa/plugin/niwa")
	want := LaunchPlugins{
		Schema: LaunchPluginsSchema,
		Plugins: []LaunchPlugin{
			{Name: "zeta", Root: "/i/z"},
			{Name: "alpha", Root: "/i/a"},
			{Name: "niwa", Root: "/i/.niwa/plugin/niwa"},
		},
		Unresolved: []string{"missing"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("buildLaunchPlugins =\n%+v\nwant\n%+v", got, want)
	}
}

func TestBuildLaunchPlugins_NoNiwaTree(t *testing.T) {
	got := buildLaunchPlugins(nil, nil, "")
	if len(got.Plugins) != 0 {
		t.Errorf("plugins = %+v, want none", got.Plugins)
	}
	if !reflect.DeepEqual(got.Unresolved, []string{"niwa"}) {
		t.Errorf("unresolved = %q, want niwa's own", got.Unresolved)
	}
}

// TestBuildLaunchPlugins_DeclaredNiwa checks a declared plugin named niwa
// takes the place of niwa's own rather than appearing twice.
func TestBuildLaunchPlugins_DeclaredNiwa(t *testing.T) {
	trees := []agentplan.PluginTree{{Name: "niwa", Root: "/i/mkt/niwa"}}
	got := buildLaunchPlugins([]string{"niwa@mkt"}, trees, "/i/.niwa/plugin/niwa")
	want := []LaunchPlugin{{Name: "niwa", Root: "/i/mkt/niwa"}}
	if !reflect.DeepEqual(got.Plugins, want) {
		t.Errorf("plugins = %+v, want %+v", got.Plugins, want)
	}
}

func TestLaunchPlugins_WriteRead(t *testing.T) {
	inst := t.TempDir()
	lp := buildLaunchPlugins([]string{"demo"}, []agentplan.PluginTree{{Name: "demo", Root: filepath.Join(inst, "demo")}}, filepath.Join(inst, ".niwa", "plugin", "niwa"))
	if err := writeLaunchPlugins(inst, lp); err != nil {
		t.Fatalf("writeLaunchPlugins: %v", err)
	}
	info, err := os.Stat(LaunchPluginsPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %04o, want 0600", got)
	}
	got, err := ReadLaunchPlugins(inst)
	if err != nil {
		t.Fatalf("ReadLaunchPlugins: %v", err)
	}
	if !reflect.DeepEqual(got, lp) {
		t.Errorf("read back %+v, want %+v", got, lp)
	}
	entries, err := os.ReadDir(filepath.Join(inst, StateDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temporary file %s left behind", e.Name())
		}
	}

	if err := removeLaunchPlugins(inst); err != nil {
		t.Fatalf("removeLaunchPlugins: %v", err)
	}
	if _, err := os.Stat(LaunchPluginsPath(inst)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("list still there after remove: %v", err)
	}
	if err := removeLaunchPlugins(inst); err != nil {
		t.Errorf("removing a list that isn't there: %v", err)
	}
}

func TestReadLaunchPlugins_Refusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, path string)
		want  string
	}{
		{
			name:  "missing",
			setup: func(t *testing.T, path string) { removeOrFail(t, path) },
			want:  "missing",
		},
		{
			name: "others can write",
			setup: func(t *testing.T, path string) {
				if err := os.Chmod(path, 0o666); err != nil {
					t.Fatal(err)
				}
			},
			want: "mode is 0666",
		},
		{
			name: "symlink",
			setup: func(t *testing.T, path string) {
				target := path + ".real"
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			},
			want: "can't be opened",
		},
		{
			name: "directory",
			setup: func(t *testing.T, path string) {
				removeOrFail(t, path)
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			want: "not a regular file",
		},
		{
			name: "unknown member",
			setup: func(t *testing.T, path string) {
				writeListBody(t, path, `{"schema":"niwa.launch-plugins/v1","plugins":[],"unresolved":[],"extra":1}`)
			},
			want: "malformed",
		},
		{
			name: "wrong schema",
			setup: func(t *testing.T, path string) {
				writeListBody(t, path, `{"schema":"niwa.launch-plugins/v9","plugins":[],"unresolved":[]}`)
			},
			want: "schema",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := t.TempDir()
			if err := writeLaunchPlugins(inst, buildLaunchPlugins(nil, nil, "/i/niwa")); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, LaunchPluginsPath(inst))
			_, err := ReadLaunchPlugins(inst)
			if err == nil {
				t.Fatal("ReadLaunchPlugins succeeded, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestReadLaunchPlugins_MissingIsNotExist(t *testing.T) {
	_, err := ReadLaunchPlugins(t.TempDir())
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error %v does not wrap os.ErrNotExist", err)
	}
}

// TestLeaveUserConfig_WritesLaunchPlugins checks create with the setting on
// writes the list, with niwa's own copy placed in the instance, and an apply
// with the setting off removes it.
func TestLeaveUserConfig_WritesLaunchPlugins(t *testing.T) {
	f := newTrustFixture(t)
	f.mustCreate(t, f.writeConfig(t, leaveOn))

	lp, err := ReadLaunchPlugins(f.instanceRoot)
	if err != nil {
		t.Fatalf("ReadLaunchPlugins after create: %v", err)
	}
	if len(lp.Unresolved) != 0 {
		t.Errorf("unresolved = %q, want none", lp.Unresolved)
	}
	if len(lp.Plugins) == 0 {
		t.Fatal("the list holds no plugin, want niwa's own")
	}
	last := lp.Plugins[len(lp.Plugins)-1]
	if last.Name != agentplan.NiwaPluginTreeName {
		t.Errorf("last plugin = %q, want niwa's own", last.Name)
	}
	if _, err := os.Stat(filepath.Join(last.Root, ".claude-plugin", "plugin.json")); err != nil {
		t.Errorf("niwa's own copy has no manifest: %v", err)
	}
	assertNoClaudeConfig(t, f.home)

	f.mustApply(t, f.writeConfig(t, ""))
	if _, err := os.Stat(LaunchPluginsPath(f.instanceRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("list still there after an apply with the setting off: %v", err)
	}
}

// TestReviewInstance_WritesLaunchPlugins checks that an instance niwa watch
// provisions gets the list with leave_user_config off, since a document
// session staged there takes its workflow plugin from it, that a later apply
// of it keeps the list, and that an ordinary instance still gets none.
func TestReviewInstance_WritesLaunchPlugins(t *testing.T) {
	f := newTrustFixture(t)
	f.applier.ReviewInstance = true
	f.mustCreate(t, f.writeConfig(t, ""))

	lp, err := ReadLaunchPlugins(f.instanceRoot)
	if err != nil {
		t.Fatalf("ReadLaunchPlugins after a review create with the setting off: %v", err)
	}
	if len(lp.Plugins) == 0 || lp.Plugins[len(lp.Plugins)-1].Name != agentplan.NiwaPluginTreeName {
		t.Errorf("plugins = %+v, want niwa's own last", lp.Plugins)
	}

	f.applier.ReviewInstance = false
	f.mustApply(t, f.writeConfig(t, ""))
	if _, err := ReadLaunchPlugins(f.instanceRoot); err != nil {
		t.Errorf("a later apply of the review instance removed its list: %v", err)
	}

	other := newTrustFixture(t)
	other.mustCreate(t, other.writeConfig(t, ""))
	if _, err := os.Stat(LaunchPluginsPath(other.instanceRoot)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an ordinary instance with the setting off got a list: %v", err)
	}
}

func removeOrFail(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func writeListBody(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
