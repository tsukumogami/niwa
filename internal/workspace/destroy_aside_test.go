package workspace

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestValidateInstanceDir_ARootWithItsConfigInPrevIsNoInstance: a workspace
// root is no instance while its workspace.toml is in .niwa.prev, nor with a
// .niwa.prev that has none, wherever the root is and whichever call asks.
func TestValidateInstanceDir_ARootWithItsConfigInPrevIsNoInstance(t *testing.T) {
	calls := map[string]func(outer, dir string) error{
		"validate": func(_, dir string) error { return ValidateInstanceDir(dir) },
		"prepare": func(outer, dir string) error {
			_, err := PrepareDestroy(outer, dir)
			return err
		},
		"destroy instance":  func(outer, dir string) error { return DestroyInstance(outer, dir) },
		"destroy workspace": func(outer, _ string) error { return DestroyWorkspace(outer, DestroyWorkspaceOpts{}) },
	}
	for name, call := range calls {
		for prevFile, content := range map[string]string{config.ConfigFile: "name = inner", "notes.md": "kept"} {
			t.Run(name+" with "+prevFile, func(t *testing.T) {
				outer := t.TempDir()
				writeLocal(t, filepath.Join(outer, StateDir), config.ConfigFile, "name = outer", 0o644)
				dir := filepath.Join(outer, "inner")
				configDir := filepath.Join(dir, StateDir)
				writeLocal(t, configDir, StateFile, "{}", 0o644)
				writeLocal(t, configDir+config.PrevSuffix, prevFile, content, 0o644)
				before := folderContents(t, outer)

				err := call(outer, dir)
				if !errors.Is(err, config.ErrConfigAside) {
					t.Fatalf("%s = %v, want ErrConfigAside", name, err)
				}
				assertComparesBothFolders(t, err.Error(), configDir)
				assertSameContents(t, before, folderContents(t, outer))
			})
		}
	}
}
