package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestDiscover_StopsWhereNiwaHasNoWorkspaceConfigButPrevDoes: .niwa is there
// without a workspace.toml and .niwa.prev holds one. Discover moves neither,
// says so, and doesn't walk on to an enclosing workspace.
func TestDiscover_StopsWhereNiwaHasNoWorkspaceConfigButPrevDoes(t *testing.T) {
	var buf bytes.Buffer
	outer := t.TempDir()
	writeFile(t, filepath.Join(outer, ConfigDir, ConfigFile), "name = outer")
	root := filepath.Join(outer, "ws")
	live := filepath.Join(root, ConfigDir)
	writeFile(t, filepath.Join(live, "notes.md"), "mine")
	writeFile(t, filepath.Join(live+PrevSuffix, ConfigFile), "name = ws")
	instance := filepath.Join(root, "ws-1")
	writeFile(t, filepath.Join(instance, ConfigDir, "instance.json"), "{}")
	below := filepath.Join(root, "notes")
	if err := os.Mkdir(below, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{root, below, live, instance} {
		path, configDir, err := DiscoverTo(&buf, dir)
		if !errors.Is(err, ErrConfigAside) || path != "" || configDir != "" {
			t.Errorf("Discover(%s) = %q, %q, %v, want ErrConfigAside", dir, path, configDir, err)
		}
	}

	if got, err := os.ReadFile(filepath.Join(live, "notes.md")); err != nil || string(got) != "mine" {
		t.Errorf("%s changed: %q, %v", live, got, err)
	}
	if got, err := os.ReadFile(filepath.Join(live+PrevSuffix, ConfigFile)); err != nil || string(got) != "name = ws" {
		t.Errorf("%s changed: %q, %v", live+PrevSuffix, got, err)
	}
	if buf.Len() != 0 {
		t.Errorf("Discover printed %q", buf.String())
	}
}

// TestDiscover_WalksOnWhenNeitherFolderHasAWorkspaceConfig: a .niwa.prev with
// no workspace.toml says nothing about a workspace here, so the walk goes on.
func TestDiscover_WalksOnWhenNeitherFolderHasAWorkspaceConfig(t *testing.T) {
	outer := t.TempDir()
	writeFile(t, filepath.Join(outer, ConfigDir, ConfigFile), "name = outer")
	inner := filepath.Join(outer, "inner")
	writeFile(t, filepath.Join(inner, ConfigDir, "other"), "x")
	writeFile(t, filepath.Join(inner, ConfigDir+PrevSuffix, "other"), "x")

	_, configDir, err := Discover(inner)
	if err != nil || configDir != filepath.Join(outer, ConfigDir) {
		t.Errorf("Discover = %q, %v, want the enclosing workspace", configDir, err)
	}
}
