package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestEnclosingWorkspaceRoot_CheckoutInsideInstance pins that a repository
// checkout inside an instance, whose source carries its own
// .niwa/workspace.toml, never counts as the workspace root.
func TestEnclosingWorkspaceRoot_CheckoutInsideInstance(t *testing.T) {
	root := t.TempDir()
	clone := filepath.Join(root, "alpha", "public", "dot-niwa")
	for _, f := range []string{
		filepath.Join(root, ".niwa", "workspace.toml"),
		filepath.Join(root, "alpha", ".niwa", "instance.json"),
		filepath.Join(clone, ".niwa", "workspace.toml"),
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{clone, filepath.Join(clone, ".niwa")} {
		got, err := enclosingWorkspaceRoot(dir)
		if err != nil || got != root {
			t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want %q", dir, got, err, root)
		}
	}
	// Outside every instance the checkout is its own workspace root.
	lone := filepath.Join(t.TempDir(), "dot-niwa")
	if err := os.MkdirAll(filepath.Join(lone, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lone, ".niwa", "workspace.toml"), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := enclosingWorkspaceRoot(lone); err != nil || got != lone {
		t.Errorf("enclosingWorkspaceRoot(%s) = %q, %v; want %q", lone, got, err, lone)
	}
}
