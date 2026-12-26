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
			_, err = DeclaredPosture(t.TempDir(), cfg, nil)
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
