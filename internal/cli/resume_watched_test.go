package cli

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// The tests here are about the session watcher's marker of a session niwa
// resume brings back. The session's marker is normally gone by then: a pass
// that finds the session gone removes it.

// newWatchedResumeFixture is a resume fixture whose account keeps the
// watcher's folders at their defaults, which it says, since the fixture's
// folders are in the test's temp directory.
func newWatchedResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	f := newLifecycleResumeFixture(t)
	if err := observe.WriteWatcherFolders(f.home, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

// watcherRuns holds the watcher's lock, as a running watcher does.
func watcherRuns(t *testing.T, home string) {
	t.Helper()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

// oneMarker is the only marker there is.
func oneMarker(t *testing.T, home string) observe.Marker {
	t.Helper()
	markers, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(bad) != 0 {
		t.Fatalf("markers that can't be read: %v", bad)
	}
	if len(markers) == 0 {
		t.Fatal("nothing writes a new marker for the resumed session")
	}
	if len(markers) != 1 {
		t.Fatalf("markers = %+v, want one", markers)
	}
	return markers[0]
}

// A session resumed after its marker went is watched again from the resume
// on, under the id it runs as and with the dispatch id its launch record has,
// whether or not a watcher is running.
func TestResumeHandsTheSessionToTheWatcher(t *testing.T) {
	for name, id := range map[string]string{"under a new id": lifecycleNewID, "under the same id": resumeTestSessionID} {
		for _, running := range []bool{true, false} {
			watcher := "no watcher running"
			if running {
				watcher = "a watcher running"
			}
			t.Run(name+", "+watcher, func(t *testing.T) {
				f := newWatchedResumeFixture(t)
				captureAs(t, id)
				if running {
					watcherRuns(t, f.home)
				}
				before := time.Now()

				_, stderr, err := runResumeCmd(t, resumeTestInstance)
				if err != nil {
					t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
				}
				m := oneMarker(t, f.home)
				if m.DispatchedAt.Before(before) {
					t.Errorf("the marker's time is %v, want the resume's", m.DispatchedAt)
				}
				m.DispatchedAt = time.Time{}
				want := observe.Marker{SessionID: id, DispatchID: resumeTestDispatchID, WorkspaceRoot: f.root, Instance: f.instancePath()}
				if m != want {
					t.Errorf("marker = %+v, want %+v", m, want)
				}
				starts := 1
				if running {
					starts = 0
				}
				if n := observerSpawnsFor(f.home); n != starts {
					t.Errorf("the watcher was started %d times, want %d", n, starts)
				}
			})
		}
	}
}
