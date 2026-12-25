//go:build unix

package workspace

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudetrust"
)

// TestRootNoticeSave_TakesTurnsWithARefresh holds the lock a refresh of the
// root's configuration holds and has a command record a notice in the root's
// state. The save must wait for the lock, and then add its notice to what the
// state holds by that time.
func TestRootNoticeSave_TakesTurnsWithARefresh(t *testing.T) {
	root := t.TempDir()
	if err := SaveState(root, &InstanceState{SchemaVersion: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, StateDir, WorkspaceConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	release := holdWorkspaceSnapshotLock(t, root)
	p := parkAtLockWait(t)

	a := &Applier{Reporter: NewReporterWithTTY(io.Discard, false)}
	grant := &claudetrust.Grant{Key: "/work/ws+a", Source: claudetrust.SourceWorkspace}
	done := make(chan error, 1)
	go func() {
		a.discloseOverlayTrust(root, true, true, grant, nil)
		done <- nil
	}()

	guard := time.After(60 * time.Second)
	for !faultFileExists(p + ".held") {
		select {
		case <-done:
			t.Fatal("a real race: the root's state was saved while a refresh held its lock")
		case <-guard:
			t.Fatal("the save never reached the lock")
		case <-time.After(20 * time.Millisecond):
		}
	}

	// What the lock's holder writes in the meantime has to survive.
	if err := SaveState(root, &InstanceState{SchemaVersion: SchemaVersion, OverlayURL: "org/overlay"}); err != nil {
		t.Fatal(err)
	}
	if err := letGo(t, release, p, done); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.OverlayURL != "org/overlay" {
		t.Errorf("overlay URL = %q, want the one saved while the lock was held", st.OverlayURL)
	}
	if !sliceContains(st.DisclosedNotices, noticeClaudeTrustOverlay) {
		t.Errorf("notices = %v, want %s among them", st.DisclosedNotices, noticeClaudeTrustOverlay)
	}
}
