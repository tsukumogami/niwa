package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// linkLaunchStore moves root's launch store to another directory and leaves
// a symlink to it at .niwa-launch, so every record in it is still valid and
// only the store itself fails its check. It returns the directory the link
// points to.
func linkLaunchStore(t *testing.T, root string) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(workspace.LaunchDir(root), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, workspace.LaunchDir(root)); err != nil {
		t.Fatal(err)
	}
	return target
}

// The cleanup sweep reads no record through a symlinked launch store and
// removes nothing from the directory it points to.
func TestSweepLeavesASymlinkedLaunchStoreAlone(t *testing.T) {
	now := time.Now().UTC()
	// The record is past its grace and its transcript is gone, so a sweep
	// that read it would remove it.
	root, home, rec := launchRecordFixture(t, now.Add(-2*removalpass.LaunchRecordGrace))
	target := linkLaunchStore(t, root)

	var w bytes.Buffer
	if n := removalpass.SweepLaunchRecords(root, home, &w, now); n != 0 {
		t.Errorf("removed %d records through a symlinked store", n)
	}
	if _, err := os.Stat(filepath.Join(target, rec.DispatchID+".json")); err != nil {
		t.Errorf("the record the link points to is gone: %v", err)
	}
	if !strings.Contains(w.String(), "could not read the launch store") {
		t.Errorf("output = %q, want the launch store warning", w.String())
	}
}

// A missing launch store still sweeps as empty, with nothing said.
func TestSweepOfAMissingLaunchStoreSaysNothing(t *testing.T) {
	var w bytes.Buffer
	if n := removalpass.SweepLaunchRecords(t.TempDir(), t.TempDir(), &w, time.Now()); n != 0 || w.Len() != 0 {
		t.Errorf("removed %d, output %q", n, w.String())
	}
}

// The koto dispatcher finds no launch record through a symlinked store,
// neither by the dispatch its session mapping names nor by listing.
func TestLaunchRecordForSessionReadsNoSymlinkedStore(t *testing.T) {
	rec := workspace.LaunchRecord{
		DispatchID: "0b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d", SessionID: dispatchTestSessionID,
		Agent: "claude", InstanceName: "test-ws+fix-0123abcd",
	}
	for _, mapped := range []bool{false, true} {
		root := t.TempDir()
		if err := workspace.WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		if mapped {
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: rec.SessionID, InstanceName: rec.InstanceName,
				InstancePath: filepath.Join(root, rec.InstanceName), DispatchID: rec.DispatchID,
			}); err != nil {
				t.Fatal(err)
			}
		}
		linkLaunchStore(t, root)
		if got, ok := launchRecordForSession(root, rec.SessionID); ok {
			t.Errorf("mapped=%v: read %+v through a symlinked store", mapped, got)
		}
	}
	if _, ok := launchRecordForSession(t.TempDir(), rec.SessionID); ok {
		t.Error("a missing store gave a record")
	}
}

// The instance context reads a symlinked launch store as unreadable, never
// as holding the session's record.
func TestHookLaunchStoreReadsNoSymlinkedStore(t *testing.T) {
	rec := workspace.LaunchRecord{
		DispatchID: "0b1c2d3e-4f50-4a6b-8c7d-9e0f1a2b3c4d", SessionID: dispatchTestSessionID,
		Agent: "claude", InstanceName: "test-ws+fix-0123abcd",
	}
	root := t.TempDir()
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	linkLaunchStore(t, root)
	for _, dispatchID := range []string{rec.DispatchID, ""} {
		if _, unreadable := hookLaunchStore(root, rec.SessionID, dispatchID); !unreadable {
			t.Errorf("dispatch %q: a symlinked store read as readable", dispatchID)
		}
	}
	if held, unreadable := hookLaunchStore(t.TempDir(), rec.SessionID, ""); held || unreadable {
		t.Errorf("a missing store: held %v, unreadable %v", held, unreadable)
	}
}
