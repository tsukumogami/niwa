package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// seedProvisioning writes a provisioning marker with no repos, as a killed
// create leaves one.
func seedProvisioning(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	st := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: name, InstanceNumber: 1, Lifecycle: LifecycleProvisioning}
	if err := SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The callers of EnumerateInstances (picker, resolve-by-name, sessions, list,
// apply, the pass) see a provisioning marker with empty Repos as an instance,
// so a leftover is never hidden; a directory with clones and no marker is not
// one.
func TestEnumerateInstances_ListsAProvisioningMarkerAndNotAMarkerlessDirectory(t *testing.T) {
	root := t.TempDir()
	half := seedProvisioning(t, root, "half")
	if err := os.MkdirAll(filepath.Join(root, "markerless", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := EnumerateInstances(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != half {
		t.Fatalf("EnumerateInstances = %v, want only %s", got, half)
	}
	recs, err := EnumerateInstanceRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Name != "half" || recs[0].State != ListStateHalfMade {
		t.Fatalf("records = %+v, want one half-made record named half", recs)
	}
}

// A root with a provisioning child is a root with children, not a single
// instance layout.
func TestIsSingleInstanceLayout_ProvisioningChildIsAChild(t *testing.T) {
	root := t.TempDir()
	rootState := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "single", InstanceNumber: 1, Lifecycle: LifecycleReady}
	if err := os.MkdirAll(filepath.Join(root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveState(root, rootState); err != nil {
		t.Fatal(err)
	}
	if !IsSingleInstanceLayout(root) {
		t.Fatal("a root with a named state and no children should be single-instance")
	}
	seedProvisioning(t, root, "half")
	if IsSingleInstanceLayout(root) {
		t.Error("a root with a provisioning child answered single-instance")
	}
}
