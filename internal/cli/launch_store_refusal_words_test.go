package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A launch store directory niwa refuses isn't a broken hold record: with
// held/ a symbolic link there may be no hold at all. The hold line and the
// wait fact the removal rule reads name the refused directory and how to
// clear it, not a record that can't be read.
func TestARefusedLaunchStoreIsNamedNotReadAsABrokenHold(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "held")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	held := workspace.HoldDir(root)
	if err := os.Symlink(elsewhere, held); err != nil {
		t.Fatal(err)
	}

	h := sessionlist.Hold(root, factsSession)
	if h == nil || !h.Unreadable {
		t.Fatalf("hold = %+v; want it marked unreadable", h)
	}
	phrase := holdPhrase(root, factsSession, h, time.Now())
	if strings.Contains(phrase, "a hold record is there") {
		t.Errorf("hold line %q says a record is there; held/ is a link and holds none", phrase)
	}
	for _, want := range []string{held + " is a symbolic link", "remove the link"} {
		if !strings.Contains(phrase, want) {
			t.Errorf("hold line %q doesn't name %q", phrase, want)
		}
	}

	w := removalpass.RemovalWait(h)
	if !w.Unreadable || w.Present {
		t.Fatalf("wait = %+v; want unreadable, not present", w)
	}
	if !strings.Contains(w.Refused, held+" is a symbolic link") {
		t.Errorf("wait's refusal %q doesn't name the linked directory %s", w.Refused, held)
	}
}

// The text listing doesn't mark a session held when all niwa knows is that it
// won't read the hold directory.
func TestSessions_ARefusedHoldStoreIsntMarkedHeld(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha)
	held := workspace.HoldDir(root)
	if err := os.RemoveAll(held); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "held")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, held); err != nil {
		t.Fatal(err)
	}

	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	var row string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == tgtAlpha.handle {
			row = l
		}
	}
	if !strings.Contains(row, "hold unknown (launch store refused)") || strings.Contains(row, "held") {
		t.Errorf("alpha's row = %q; want the hold unknown, not held", row)
	}
}
