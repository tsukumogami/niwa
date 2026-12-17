package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Create builds into a claimed directory and removes its claim marker, so a
// built instance never carries one.
func TestCreate_RemovesTheClaimMarker(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha"}, nil)
	dir := filepath.Join(h.workspaceRoot, h.instanceName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, InstanceClaimMarker)
	if err := os.WriteFile(marker, []byte(`{"pid":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.applier.Create(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the claim marker is still in the built instance (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); err != nil {
		t.Fatalf("the built instance has no .gitignore (%v)", err)
	}
}

// The marker goes and everything else in the instance stays; an instance
// without a marker is left as it is.
func TestRemoveInstanceClaimMarker(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, InstanceClaimMarker)
	gitignore := filepath.Join(dir, ".gitignore")
	for _, p := range []string{marker, gitignore} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	RemoveInstanceClaimMarker(dir)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the marker is still there (%v)", err)
	}
	if _, err := os.Stat(gitignore); err != nil {
		t.Fatalf("the .gitignore went (%v)", err)
	}
	RemoveInstanceClaimMarker(dir)
	if _, err := os.Stat(gitignore); err != nil {
		t.Fatalf("a second removal touched the .gitignore (%v)", err)
	}
}
