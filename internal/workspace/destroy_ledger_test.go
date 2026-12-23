package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// writeLedger puts a ledger file for instance under home, as the removal
// package's store writes one.
func writeLedger(t *testing.T, home, root, instance string) string {
	t.Helper()
	p := hostdir.LedgerPath(home, root, instance)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"schema":"niwa.ledger/v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// DestroyInstance removes the instance's ledger file with the instance, and
// leaves another instance's ledger alone.
func TestDestroyInstanceRemovesItsLedger(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	inst := destroySetupInstance(t, root, "doomed")
	ledger := writeLedger(t, home, root, "doomed")
	other := writeLedger(t, home, root, "other")
	remembered := filepath.Join(hostdir.LedgerDir(home, root), "doomed"+hostdir.LeftoversSuffix)
	if err := os.WriteFile(remembered, []byte(`{"schema":"niwa.leftovers/v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := DestroyInstance(root, inst); err != nil {
		t.Fatalf("DestroyInstance: %v", err)
	}
	if _, err := os.Lstat(remembered); !os.IsNotExist(err) {
		t.Errorf("what was remembered of the instance's commits survived the destroy: %v", err)
	}
	if _, err := os.Lstat(ledger); !os.IsNotExist(err) {
		t.Errorf("the instance's ledger survived the destroy: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Errorf("another instance's ledger was touched: %v", err)
	}
}

// DestroyWorkspace removes the whole ledger directory with the workspace.
func TestDestroyWorkspaceRemovesTheLedgerDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	destroySetupInstance(t, root, "one")
	writeLedger(t, home, root, "one")
	writeLedger(t, home, root, "gone-already")
	dir := hostdir.LedgerDir(home, root)

	if err := DestroyWorkspace(root, DestroyWorkspaceOpts{Home: home}); err != nil {
		t.Fatalf("DestroyWorkspace: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the ledger directory survived: %v", err)
	}
}

// DestroyWorkspace removes the held on-reap failure counts with the
// workspace: the session records they belong to were under the root.
func TestDestroyWorkspaceRemovesHeldOnReapCounts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	dir := filepath.Join(hostdir.WorkspaceDir(home, root), hostdir.OnReapFailuresDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "11111111-1111-1111-1111-111111111111"), []byte("3 2026-01-01T00:00:00Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := DestroyWorkspace(root, DestroyWorkspaceOpts{Home: home}); err != nil {
		t.Fatalf("DestroyWorkspace: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the held on-reap counts survived: %v", err)
	}
	if _, err := os.Lstat(hostdir.WorkspaceDir(home, root)); !os.IsNotExist(err) {
		t.Errorf("the key directory survived with nothing left in it: %v", err)
	}
}
