package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// The watcher names no coordinator from a launch store that is a symlink,
// even when the directory it points to holds a record that would match.
func TestFindEligibleCoordinatorReadsNoSymlinkedStore(t *testing.T) {
	w := newCoordWorkspace(t)
	git := w.session(coordWorkerID, "ws-1", coordSession)
	looseRef(t, git, coordHeadRef, coordHeadOID)
	if c, why := w.lookup(coordHeadRef, coordHeadOID); c == nil {
		t.Fatalf("no coordinator before the store was linked: %s", why)
	}

	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(workspace.LaunchDir(w.root), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, workspace.LaunchDir(w.root)); err != nil {
		t.Fatal(err)
	}
	c, why := w.lookup(coordHeadRef, coordHeadOID)
	if c != nil {
		t.Fatalf("named %+v from a symlinked launch store", *c)
	}
	if !strings.Contains(why, "launch records can't be listed") {
		t.Errorf("reason = %q, want the listing reason", why)
	}
}

// A workspace with no launch store names no coordinator and says there is
// no match, as before.
func TestFindEligibleCoordinatorWithNoStore(t *testing.T) {
	w := newCoordWorkspace(t)
	c, why := w.lookup(coordHeadRef, coordHeadOID)
	if c != nil {
		t.Fatalf("named %+v with no launch store", *c)
	}
	if strings.Contains(why, "can't be listed") {
		t.Errorf("reason = %q: a missing store is an empty one", why)
	}
}
