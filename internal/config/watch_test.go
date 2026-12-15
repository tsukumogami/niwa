package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWatchDocumentsKey pins the [watch] documents switch: off when the table
// or key is absent, on when set, and parsed without an unknown-field warning.
func TestWatchDocumentsKey(t *testing.T) {
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n").Watch.Documents {
		t.Error("absent [watch] decoded as documents = true, want off by default")
	}
	if parseWorkspaceTOML(t, "[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = false\n").Watch.Documents {
		t.Error("documents = false decoded as true")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.toml")
	if err := os.WriteFile(path, []byte("[workspace]\nname = \"ws\"\n\n[watch]\ndocuments = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !res.Config.Watch.Documents {
		t.Error("documents = true decoded as false")
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "watch") {
			t.Errorf("unexpected warning for [watch] documents: %s", w)
		}
	}
}
