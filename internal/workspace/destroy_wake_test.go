package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/wake"
)

const (
	wakeSessionAlpha = "0a000000-0000-4000-8000-0000000000a1"
	wakeSessionBeta  = "0a000000-0000-4000-8000-0000000000b2"
)

// mapWithWakeRecord maps sessionID to the instance at inst and writes a held
// wake record for it, as the wake pass would under the instance's lock.
func mapWithWakeRecord(t *testing.T, home, root, inst, sessionID string) string {
	t.Helper()
	if err := WriteSessionMapping(root, SessionMapping{
		SessionID: sessionID, InstanceName: filepath.Base(inst), InstancePath: inst, Origin: MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
	if err := wake.WriteRecord(home, wake.HeldInstanceLock(inst), wake.Record{
		SessionID: sessionID, WaitID: "w-0123456789ab", Instance: inst, State: wake.StateHeld, Reason: "switch-off",
	}); err != nil {
		t.Fatal(err)
	}
	path, err := wake.RecordPath(home, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// A destroy removes the wake record of each session mapped to the instance,
// once the directory is gone, and leaves another instance's record alone.
func TestDestroyInstance_RemovesItsSessionsWakeRecords(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	alpha := destroySetupInstance(t, root, "alpha")
	beta := destroySetupInstance(t, root, "beta")
	alphaRec := mapWithWakeRecord(t, home, root, alpha, wakeSessionAlpha)
	betaRec := mapWithWakeRecord(t, home, root, beta, wakeSessionBeta)

	var buf bytes.Buffer
	if err := DestroyInstance(root, alpha, WithDestroyReporter(NewReporterWithTTY(&buf, false))); err != nil {
		t.Fatalf("DestroyInstance: %v", err)
	}
	assertGone(t, alpha)
	if _, err := os.Lstat(alphaRec); !os.IsNotExist(err) {
		t.Errorf("the destroyed instance's session still has a wake record (%v)", err)
	}
	if _, err := os.Lstat(betaRec); err != nil {
		t.Errorf("another instance's wake record was removed: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("unexpected output: %s", buf.String())
	}
}

// A destroy refused before anything is deleted leaves the records: a record
// goes only once its instance is gone.
func TestDestroyInstance_RefusedKeepsWakeRecords(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := destroySetupWorkspace(t)
	alpha := destroySetupInstance(t, root, "alpha")
	rec := mapWithWakeRecord(t, home, root, alpha, wakeSessionAlpha)

	p, err := PrepareDestroy(root, alpha)
	if err != nil {
		t.Fatal(err)
	}
	// The directory the plan checked is replaced: Remove refuses it.
	if err := os.Rename(alpha, alpha+".moved"); err != nil {
		t.Fatal(err)
	}
	destroySetupInstance(t, root, "alpha")
	if err := p.Remove(alpha); err == nil {
		t.Fatal("Remove of a replaced directory succeeded")
	}
	if _, err := os.Lstat(rec); err != nil {
		t.Errorf("a refused destroy removed the wake record: %v", err)
	}
}
