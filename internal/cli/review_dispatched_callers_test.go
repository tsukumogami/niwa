package cli

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestEveryDispatchedLookupRefusesAStagedReview: niwa sessions <target> now
// answers a staged review, but every other command that resolves a target
// through resolveDispatchedSession still refuses one, by its handle or its
// session id, and changes nothing. The callers are niwa mode set from a
// person and from inside the review's own session, niwa authority change,
// and the two readers the session watcher uses, which read every fact as
// unreadable. A new caller of resolveDispatchedSession belongs in this table.
func TestEveryDispatchedLookupRefusesAStagedReview(t *testing.T) {
	f := newChangeFixture(t)
	rec := stageFactsReview(t, f.modeFixture)
	copyBefore, instBefore := f.recordFiles(t)

	for _, target := range []string{rec.Handle, rec.SessionID} {
		t.Run("mode set by a person/"+target, func(t *testing.T) {
			out, err := f.set(t, "interactive", "--session", target, "--json")
			assertModeRefused(t, err, out, clidoc.ReasonNotDispatched)
		})
		t.Run("authority change/"+target, func(t *testing.T) {
			out, _, err := runChangeCommand(t, "--session", target, "--add", "close-issue", "-w", f.root, "--json")
			if err == nil {
				t.Fatalf("no refusal: %s", out)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonNotDispatched {
				t.Fatalf("refusal = %+v, want not-dispatched", doc)
			}
		})
	}
	t.Run("mode set inside the review's session", func(t *testing.T) {
		placeAgent(t, rec.SessionID)
		out, err := f.set(t, "auto", "--json")
		assertModeRefused(t, err, out, clidoc.ReasonNotDispatched)
	})
	t.Run("the watcher's readers", func(t *testing.T) {
		m := observe.Marker{WorkspaceRoot: f.root, SessionID: rec.SessionID}
		if got := observerFacts(m, time.Now()); !reflect.DeepEqual(got, observe.SessionFacts{}) {
			t.Errorf("observerFacts = %+v, want every fact unreadable", got)
		}
		mode, act := modeOwnFacts(m, time.Now())
		if !mode.Unreadable || act != (clidoc.Activity{}) {
			t.Errorf("modeOwnFacts = %+v, %+v, want an unreadable mode and no activity", mode, act)
		}
	})

	if _, err := os.Stat(workspace.SessionStateDir(f.root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused lookup created the state store: %v", err)
	}
	if copyAfter, instAfter := f.recordFiles(t); copyAfter != copyBefore || instAfter != instBefore {
		t.Error("a refused lookup changed the dispatched session's authority record")
	}
	if f.wakes != 0 {
		t.Errorf("a refused lookup woke a session %d times", f.wakes)
	}
}
