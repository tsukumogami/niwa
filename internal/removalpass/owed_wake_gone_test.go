package removalpass

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// oweOther has the watcher owe otherSession a wake for work in folder, which the
// record by names: its mapping, the watcher's marker or its job entry.
func (f *heldFixture) oweOther(t *testing.T, by, folder string) {
	t.Helper()
	home := filepath.Dir(f.claude)
	must(t, hostdir.EnsureObserverTree(home))
	// The entry goneReview wrote names the workspace root.
	f.deleteJob(t, otherSession)
	switch by {
	case "its mapping":
		f.mapSession(t, folder, otherSession, thirdDispatch)
	case "its marker":
		must(t, observe.WriteMarker(hostdir.ObserverWatchedDir(home), observe.Marker{
			SessionID: otherSession, DispatchID: thirdDispatch, WorkspaceRoot: f.root, Instance: folder, DispatchedAt: f.made,
		}))
	case "its job entry":
		f.jobEntry(t, otherSession, folder, "")
	default:
		t.Fatalf("no record is called %q", by)
	}
	stopped := time.Now().Add(-time.Hour)
	must(t, observe.WriteUnstickState(home, otherSession, observe.UnstickState{
		Updated: stopped, PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"},
	}))
}

// otherFolder is where the other session worked, by whether that is still there.
func (f *heldFixture) otherFolder(t *testing.T, there bool) string {
	t.Helper()
	dir := filepath.Join(f.root, "ws+other")
	if there {
		must(t, os.MkdirAll(dir, 0o700))
	}
	return dir
}

// A wake niwa owes another session, for work in another folder, doesn't keep the
// record of a review whose instance is gone, whether that folder is there or not.
// The review's own wake keeps it all the same.
func TestGoneReviewHold_AnotherSessionsWake(t *testing.T) {
	for _, by := range []string{"its mapping", "its marker", "its job entry"} {
		for state, there := range map[string]bool{"gone too": false, "there": true} {
			t.Run(by+" names a folder that is "+state, func(t *testing.T) {
				f := goneReview(t)
				f.oweOther(t, by, f.otherFolder(t, there))
				why, wake := f.askGoneWake()
				wantFree(t, why)
				if wake {
					t.Error("a wake is given as the reason")
				}

				oweWake(t, f)
				why, wake = f.askGoneWake()
				wantUntold(t, why, "session "+heldSession+": niwa stopped it")
				if !wake {
					t.Errorf("no wake is given as the reason: %s", why.Reason)
				}
			})
		}
	}
}

// An instance is gone only when the folder it was in can be read and doesn't have
// it. Where niwa can't tell, the record stays, whatever is owed to whom.
func TestGoneReviewHold_CantTellWhetherItIsGone(t *testing.T) {
	const cantTell = "whether its instance is gone can't be told"
	for name, tc := range map[string]struct {
		spoil func(t *testing.T, parent, instance string)
		word  string
	}{
		"the folder above can't be listed": {func(t *testing.T, parent, _ string) {
			must(t, os.Chmod(parent, 0o100))
			t.Cleanup(func() { must(t, os.Chmod(parent, 0o700)) })
		}, cantTell},
		"nothing in the folder above can be looked at": {func(t *testing.T, parent, _ string) {
			must(t, os.Chmod(parent, 0))
			t.Cleanup(func() { must(t, os.Chmod(parent, 0o700)) })
		}, ""},
		"the folder above is missing": {func(t *testing.T, parent, _ string) { must(t, os.Remove(parent)) }, cantTell},
		"the folder above is a link to nowhere": {func(t *testing.T, parent, _ string) {
			must(t, os.Remove(parent))
			must(t, os.Symlink(filepath.Join(t.TempDir(), "nothing"), parent))
		}, cantTell},
		"a link to nowhere is in its place": {func(t *testing.T, _, instance string) {
			must(t, os.Symlink(filepath.Join(t.TempDir(), "nothing"), instance))
		}, "something is at "},
		"a folder without instance state is in its place": {func(t *testing.T, _, instance string) {
			must(t, os.MkdirAll(filepath.Join(instance, "app"), 0o700))
		}, "something is at "},
	} {
		if os.Geteuid() == 0 && strings.Contains(name, " can") {
			continue // root reads every folder
		}
		t.Run(name, func(t *testing.T) {
			f := goneReview(t)
			parent := filepath.Join(t.TempDir(), "disk")
			must(t, os.Mkdir(parent, 0o700))
			f.instance = filepath.Join(parent, filepath.Base(f.instance))
			f.stage(t, "review_a-0a1b2c3d", heldSession)
			f.oweOther(t, "its mapping", f.otherFolder(t, false))
			wantFree(t, f.askGone())

			tc.spoil(t, parent, f.instance)
			wantUntold(t, f.askGone(), tc.word)
		})
	}
}

// A wake of which niwa can't tell whose work it is for may be the review's, under
// an id its session went on with, so it keeps the record.
func TestGoneReviewHold_AWakeThatCantBePlaced(t *testing.T) {
	f := goneReview(t)
	f.oweOther(t, "its mapping", f.otherFolder(t, false))
	wantFree(t, f.askGone())
	must(t, os.RemoveAll(filepath.Join(f.claude, "projects")))
	why, wake := f.askGoneWake()
	wantUntold(t, why, "session "+otherSession+": niwa may owe it a wake, and which instance it worked in can't be told")
	if !wake {
		t.Errorf("no wake is given as the reason: %s", why.Reason)
	}
}
