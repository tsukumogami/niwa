package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	h := sessionHold(root, factsSession)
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

	w := removalWait(h)
	if !w.Unreadable || w.Present {
		t.Fatalf("wait = %+v; want unreadable, not present", w)
	}
	if !strings.Contains(w.Refused, held+" is a symbolic link") {
		t.Errorf("wait's refusal %q doesn't name the linked directory %s", w.Refused, held)
	}
}
