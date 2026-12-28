package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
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
				// The transcript under the recorded id isn't read any more.
				var left time.Time
				if id != resumeTestSessionID {
					left = m.DispatchedAt
				}
				m.DispatchedAt = time.Time{}
				want := observe.Marker{IDLeftAt: left, SessionID: id, DispatchID: resumeTestDispatchID, WorkspaceRoot: f.root, Instance: f.instancePath()}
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

// writeMarkers writes the given markers into home's store.
func writeMarkers(t *testing.T, home string, markers ...observe.Marker) {
	t.Helper()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	for _, m := range markers {
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
			t.Fatal(err)
		}
	}
}

// noMarkerLeft holds home to a store with no marker and no watcher started.
func noMarkerLeft(t *testing.T, home string) {
	t.Helper()
	markers, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(markers) != 0 || len(bad) != 0 || observerSpawnsFor(home) != 0 {
		t.Fatalf("markers %+v, unreadable %v, watchers started %d, want nothing", markers, bad, observerSpawnsFor(home))
	}
}

// watcherLines are the lines of stderr that name the session watcher.
func watcherLines(stderr string) []string {
	var out []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.Contains(l, "session watcher") {
			out = append(out, l)
		}
	}
	return out
}

// A session that ended and was resumed between two passes still has its
// marker. It keeps that one, under the id it is under: the watcher moves it to
// the new id itself, with what it knows of the session.
func TestResumeGivesAWatchedSessionNoSecondMarker(t *testing.T) {
	f := newWatchedResumeFixture(t)
	captureAs(t, lifecycleNewID)
	watcherRuns(t, f.home)
	// Filled in by a watcher at its start, so its dispatch id is a word.
	writeMarkers(t, f.home, observerMarker(resumeTestSessionID, "fill-in", f.root, f.instancePath(), time.Now().Add(-time.Hour)))
	before := time.Now()

	if _, stderr, err := runResumeCmd(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	m := oneMarker(t, f.home)
	if m.SessionID != resumeTestSessionID || m.DispatchID != resumeTestDispatchID || m.DispatchedAt.Before(before) {
		t.Fatalf("marker = %+v, want the one under %s with the record's dispatch id and the resume's time", m, resumeTestSessionID)
	}
}

// A worker that was started is watched, also where niwa couldn't learn the id
// it runs as or couldn't write the launch record.
func TestAResumedWorkerIsWatchedWhatElseFails(t *testing.T) {
	for name, c := range map[string]struct {
		fail    func(t *testing.T)
		id      string
		wantErr bool
	}{
		"the new id isn't confirmed": {id: resumeTestSessionID, fail: func(t *testing.T) {
			prev := dispatchCapture
			dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
				return "", "", errors.New("no job record appeared")
			}
			t.Cleanup(func() { dispatchCapture = prev })
		}},
		"the launch record isn't written": {id: lifecycleNewID, fail: func(t *testing.T) {
			captureAs(t, lifecycleNewID)
			prev := launchreg.WriteLaunchRecord
			launchreg.WriteLaunchRecord = func(string, workspace.LaunchRecord) error { return errors.New("disk full") }
			t.Cleanup(func() { launchreg.WriteLaunchRecord = prev })
		}},
		"the stop note isn't removed": {id: lifecycleNewID, wantErr: true, fail: func(t *testing.T) {
			captureAs(t, lifecycleNewID)
			prev := removeStopNoteFunc
			removeStopNoteFunc = func(string, string) error { return errors.New("read-only file system") }
			t.Cleanup(func() { removeStopNoteFunc = prev })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatchedResumeFixture(t)
			c.fail(t)
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if (err != nil) != c.wantErr {
				t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
			}
			if m := oneMarker(t, f.home); m.SessionID != c.id || m.DispatchID != resumeTestDispatchID {
				t.Fatalf("marker = %+v, want one under %s", m, c.id)
			}
		})
	}
}

// A resume that starts no worker, or takes back the one it started, hands
// nothing over.
func TestAResumeThatDoesntGoThroughHandsNothingOver(t *testing.T) {
	t.Run("the launch fails", func(t *testing.T) {
		f := newWatchedResumeFixture(t)
		stub := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "claude")
		if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runResumeCmd(t, resumeTestInstance); err == nil {
			t.Fatal("the resume went through")
		}
		noMarkerLeft(t, f.home)
	})
	t.Run("the new id's mapping can't be written", func(t *testing.T) {
		f := newWatchedResumeFixture(t)
		captureAs(t, lifecycleNewID)
		installFakeResumedJobs(t, f, lifecycleNewID)
		failResumedMappingWrite(t)
		if _, _, err := runResumeCmd(t, resumeTestInstance); err == nil {
			t.Fatal("the resume went through")
		}
		noMarkerLeft(t, f.home)
	})
}

// A resume whose session can't be handed over says so on one line and is as
// good as any other: the same output and the same exit status.
func TestResumeSucceedsWhenTheWatcherDoesnt(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, home string){
		"the spawn fails": func(t *testing.T, home string) {
			stubSpawn(t, func(string) error { return errors.New("exec format error\nand a second line") })
		},
		"the watched directory is a file": func(t *testing.T, home string) {
			if err := os.RemoveAll(hostdir.ObserverDir(home)); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, hostdir.ObserverDir(home), "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatchedResumeFixture(t)
			captureAs(t, lifecycleNewID)
			spoil(t, f.home)
			stdout, stderr, err := runResumeCmd(t, resumeTestInstance)
			if err != nil {
				t.Fatalf("the resume failed with the watcher: %v", err)
			}
			if !strings.HasPrefix(stdout, "Resumed session "+lifecycleNewID+"\n") {
				t.Errorf("stdout = %q", stdout)
			}
			lines := watcherLines(stderr)
			if len(lines) != 1 || !strings.HasPrefix(lines[0], observerNotStartedLine) || len(lines[0]) == len(observerNotStartedLine) || strings.Contains(stderr, "\nand a second line") {
				t.Errorf("stderr = %q, want one line with the reason", stderr)
			}
		})
	}
}

// A resume from a program with folders of its own, with none recorded for the
// watcher, writes the marker and starts no watcher, as dispatch does. The
// root's hook leaves the line about it to the resume, so it is said once.
func TestAResumeFromAProgramWithItsOwnFoldersStartsNoWatcher(t *testing.T) {
	// The fixture's folders are in the test's temp directory.
	f := newLifecycleResumeFixture(t)
	captureAs(t, lifecycleNewID)
	other := observerMarker("0f0f0f0f-0000-4000-8000-00000000000f", "d-other", f.root, filepath.Join(f.root, "other"), time.Now())
	writeMarkers(t, f.home, other)
	if out := runRootHook(t, resumeCmd); out != "" {
		t.Errorf("the root's hook said %q, want nothing", out)
	}
	// Said each time, like dispatch.
	for range 2 {
		_, stderr, err := runResumeCmd(t, resumeTestInstance)
		if err != nil {
			t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
		}
		if lines := watcherLines(stderr); len(lines) != 1 || !strings.HasPrefix(lines[0], watcherNotStartedFoldersLine) {
			t.Fatalf("stderr = %q, want one line about the folders", stderr)
		}
		f.writeTranscript(t, lifecycleNewID)
	}
	if n := observerSpawnsFor(f.home); n != 0 {
		t.Errorf("the watcher was started %d times", n)
	}
	markers, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(f.home))
	if len(markers) != 2 || markers[0].SessionID != other.SessionID && markers[1].SessionID != other.SessionID {
		t.Errorf("markers = %+v, want the other session's and the resumed one's", markers)
	}
}

// Only a session of the agent whose listing the watcher reads is handed over.
func TestOnlyAResumedClaudeSessionIsWatched(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	codex, _ := enginebase.DispatchLaunchSpec(agent.AgentCodex)
	watchResumedSession(&stderr, home, codex, observerMarker(resumeTestSessionID, "d-1", "/ws", "/ws/inst", time.Now()), resumeTestSessionID)
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q", stderr.String())
	}
	if _, err := os.Lstat(hostdir.ObserverDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a Codex resume made the observer tree: %v", err)
	}
}
