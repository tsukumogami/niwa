package provision

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/tomlread"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestDeclaredPosture_RefusesAnOwnFilePastALimit checks that the person's own
// file is read within niwa's limits, and that the error names the file.
func TestDeclaredPosture_RefusesAnOwnFilePastALimit(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"too large", "#" + strings.Repeat("x", tomlread.MaxBytes)},
		{"nested too deeply", "a = " + strings.Repeat("[", tomlread.MaxDepth)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			dir, err := config.GlobalConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, workspace.GlobalConfigOverrideFile)
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg := &config.WorkspaceConfig{Workspace: config.WorkspaceMeta{Name: "ws"}}
			_, err = DeclaredPosture(t.Context(), t.TempDir(), cfg, nil)
			var limit *tomlread.LimitError
			if !errors.As(err, &limit) {
				t.Fatalf("DeclaredPosture gave %v, want a limit error", err)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("the error %q doesn't name %s", err, path)
			}
		})
	}
}

// The posture is what a create would record: the workspace's own setting wins
// over the overlay's, the person's file over both, and [instance] over all. A
// workspace set up without the person's file or the overlay doesn't read it.
func TestDeclaredPosture_MergesTheLayersACreateDoes(t *testing.T) {
	const (
		bypass = "[claude.settings]\npermissions = \"bypass\"\n"
		ask    = "[claude.settings]\npermissions = \"ask\"\n"
		own    = "[global.claude.settings]\npermissions = "
	)
	for _, tc := range []struct {
		name                    string
		workspace, overlay, own string
		state                   workspace.InstanceState
		want                    string
	}{
		{name: "nothing set", want: ""},
		{name: "the workspace's", workspace: bypass, want: "bypass"},
		{name: "the overlay's", overlay: bypass, want: "bypass"},
		{name: "the workspace's over the overlay's", workspace: ask, overlay: bypass, want: "ask"},
		{name: "the person's over the workspace's", workspace: bypass, own: own + "\"ask\"\n", want: "ask"},
		{name: "the person's for this workspace", workspace: ask, own: "[workspaces.ws.claude.settings]\npermissions = \"bypass\"\n", want: "bypass"},
		{name: "the person's for another workspace", workspace: ask, own: "[workspaces.other.claude.settings]\npermissions = \"bypass\"\n", want: "ask"},
		{name: "the instance's over the person's", workspace: "[instance.claude.settings]\npermissions = \"ask\"\n", own: own + "\"bypass\"\n", want: "ask"},
		{name: "the person's file skipped", workspace: ask, own: own + "\"bypass\"\n", state: workspace.InstanceState{SkipGlobal: true}, want: "ask"},
		{name: "the overlay turned off", overlay: bypass, state: workspace.InstanceState{NoOverlay: true}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			write := func(path, body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.overlay != "" {
				dir, err := config.OverlayDir("org/config-overlay")
				if err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(dir, "workspace-overlay.toml"), tc.overlay)
			}
			if tc.own != "" {
				dir, err := config.GlobalConfigDir()
				if err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(dir, workspace.GlobalConfigOverrideFile), tc.own)
			}
			root := t.TempDir()
			tc.state.SchemaVersion = workspace.SchemaVersion
			if err := workspace.SaveState(root, &tc.state); err != nil {
				t.Fatal(err)
			}
			loaded, err := config.Parse([]byte("[workspace]\nname = \"ws\"\n" + tc.workspace))
			if err != nil {
				t.Fatal(err)
			}
			gc := &config.GlobalConfig{Registry: map[string]config.RegistryEntry{"ws": {SourceURL: "org/config"}}}
			got, err := DeclaredPosture(t.Context(), root, loaded.Config, gc)
			if err != nil || got != tc.want {
				t.Errorf("DeclaredPosture = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
