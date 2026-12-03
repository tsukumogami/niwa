package observe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

func TestHasMarkersCountsMarkerNamesOnly(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverWatchedDir(home)
	if has, err := HasMarkers(filepath.Join(home, "missing")); err != nil || has {
		t.Fatalf("a missing directory: %v, %v", has, err)
	}
	for _, name := range []string{".x.json.tmp", ".hidden.json", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if has, err := HasMarkers(dir); err != nil || has {
		t.Fatalf("dot names and other names counted as markers: %v, %v", has, err)
	}
	// A marker the watcher can't use still counts, the same name test
	// ReadMarkers applies, so the check and the watcher agree.
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if has, err := HasMarkers(dir); err != nil || !has {
		t.Fatalf("a marker went uncounted: %v, %v", has, err)
	}
	file := filepath.Join(home, "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if has, err := HasMarkers(file); err != nil || has {
		t.Fatalf("a file in place of the directory: %v, %v", has, err)
	}
}

func TestWatcherNeededWithNoMarkerOpensNoLock(t *testing.T) {
	home := testHome(t)
	need, err := WatcherNeeded(home, time.Now())
	if err != nil || need {
		t.Fatalf("WatcherNeeded = %v, %v with no marker", need, err)
	}
	if _, err := os.Lstat(hostdir.ObserverLockPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the check opened the lock with no marker: %v", err)
	}
	if need, err := WatcherNeeded("", time.Now()); err != nil || need {
		t.Fatalf("WatcherNeeded with no home = %v, %v", need, err)
	}
}

func TestWatcherNeeded(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	stamp := func(t *testing.T, home string, at time.Time) {
		t.Helper()
		if err := writeStamp(hostdir.ObserverSpawnedPath(home), at); err != nil {
			t.Fatal(err)
		}
	}
	hold := func(t *testing.T, home string) {
		t.Helper()
		release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
	}
	for name, tc := range map[string]struct {
		setup func(t *testing.T, home string)
		want  bool
	}{
		"a marker and a free lock": {func(*testing.T, string) {}, true},
		"a watcher holds the lock": {hold, false},
		"the holder is exiting": {func(t *testing.T, home string) {
			hold(t, home)
			if err := writeStamp(hostdir.ObserverExitingPath(home), now); err != nil {
				t.Fatal(err)
			}
		}, true},
		"a start 59 seconds ago": {func(t *testing.T, home string) { stamp(t, home, now.Add(-59*time.Second)) }, false},
		"a start 61 seconds ago": {func(t *testing.T, home string) { stamp(t, home, now.Add(-61*time.Second)) }, true},
		"a start dated later":    {func(t *testing.T, home string) { stamp(t, home, now.Add(time.Hour)) }, true},
		"a spawned file with no time": {func(t *testing.T, home string) {
			if err := os.WriteFile(hostdir.ObserverSpawnedPath(home), []byte("garbage\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, true},
		"an exiting holder and a start 10 seconds ago": {func(t *testing.T, home string) {
			hold(t, home)
			if err := writeStamp(hostdir.ObserverExitingPath(home), now); err != nil {
				t.Fatal(err)
			}
			stamp(t, home, now.Add(-10*time.Second))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			tc.setup(t, home)
			need, err := WatcherNeeded(home, now)
			if err != nil {
				t.Fatal(err)
			}
			if need != tc.want {
				t.Fatalf("WatcherNeeded = %v, want %v", need, tc.want)
			}
		})
	}
}

// TestAFailedStartHoldsOffOthersForAMinuteOnly is the start whose watcher
// never came up: the spawned file it left keeps the commands of the next
// minute from starting another, and the first command after that starts one.
func TestAFailedStartHoldsOffOthersForAMinuteOnly(t *testing.T) {
	home := testHome(t, sessA)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	spawnErr := errors.New("exec format error")
	if err := StartWatcher(home, now, func(string) error { return spawnErr }); !errors.Is(err, spawnErr) {
		t.Fatalf("StartWatcher = %v, want the spawn's error", err)
	}
	if need, err := WatcherNeeded(home, now.Add(59*time.Second)); err != nil || need {
		t.Fatalf("a start 59 seconds after the failed one: %v, %v", need, err)
	}
	var started []string
	if need, err := WatcherNeeded(home, now.Add(61*time.Second)); err != nil || !need {
		t.Fatalf("a start 61 seconds after the failed one: %v, %v", need, err)
	}
	if err := StartWatcher(home, now.Add(61*time.Second), func(h string) error {
		started = append(started, h)
		return nil
	}); err != nil || len(started) != 1 || started[0] != home {
		t.Fatalf("the later start: %v, %v", started, err)
	}
	if need, _ := WatcherNeeded(home, now.Add(62*time.Second)); need {
		t.Fatal("the later start didn't hold off the next command")
	}
}

func TestStartWatcherRefusesASpawnedLink(t *testing.T) {
	home := testHome(t, sessA)
	target := filepath.Join(home, "elsewhere")
	if err := os.Symlink(target, hostdir.ObserverSpawnedPath(home)); err != nil {
		t.Fatal(err)
	}
	called := false
	err := StartWatcher(home, time.Now(), func(string) error { called = true; return nil })
	if err == nil || called {
		t.Fatalf("StartWatcher followed a link: err %v, spawned %v", err, called)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link's target was created: %v", err)
	}
}

// goneTrees answers every query with removal's gone verdict and a quiet tree.
func goneTrees(_ context.Context, qs []TreeQuery) map[string]TreeReading {
	out := map[string]TreeReading{}
	for _, q := range qs {
		out[q.Session] = TreeReading{Tree: TreeQuiet, Liveness: LivenessGone}
	}
	return out
}

// runUntil runs Run in the background and returns its result channel and the
// cancel that ends it.
func runUntil(t *testing.T, cfg Config) (<-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	t.Cleanup(cancel)
	return done, cancel
}

func finalLines(lines []map[string]any) int {
	n := 0
	for _, l := range lines {
		if l["kind"] == kindPass && l["final"] == true {
			n++
		}
	}
	return n
}

func TestRunEndsOnceTheLastSessionIsGone(t *testing.T) {
	home := testHome(t, sessA)
	r := &fakeReader{}
	done, _ := runUntil(t, Config{Home: home, Reader: r, PID: 9, Trees: goneTrees, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher didn't end once its last session was gone")
	}
	lines := recordLines(t, home)
	if len(lines) != 3 || lines[0]["class"] != string(ClassGone) || lines[1]["kind"] != kindPass || lines[1]["final"] != nil {
		t.Fatalf("record = %v, want the gone line, its pass line and a final pass line", lines)
	}
	last := lines[2]
	if last["kind"] != kindPass || last["final"] != true || last["pid"] != float64(9) || len(last["counts"].(map[string]any)) != 0 {
		t.Fatalf("final line = %v", last)
	}
	if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); has {
		t.Fatal("the gone session's marker is still there")
	}
	if _, err := os.Lstat(hostdir.ObserverExitingPath(home)); err != nil {
		t.Fatalf("no exiting flag after the watcher ended: %v", err)
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "test")
	if err != nil {
		t.Fatalf("the lock outlived the watcher: %v", err)
	}
	release()
	// With the last marker gone, nothing calls for a new watcher.
	if need, err := WatcherNeeded(home, time.Now()); err != nil || need {
		t.Fatalf("WatcherNeeded after the exit = %v, %v", need, err)
	}
}

// TestRunEndsWhileAnUndispatchedSessionStillWaits lists a session niwa
// didn't dispatch, waiting on a permission prompt, beside the one dispatched
// session, which is gone. The watcher records the waiting one, removes the
// gone one's marker and ends with a final line: a waiting session it wasn't
// asked to watch never keeps it running once the last marker is gone.
func TestRunEndsWhileAnUndispatchedSessionStillWaits(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessB: `,"state":"working"`})
	waiting := runner.Row{ID: "bbbbbbbb", SessionID: sessB, PID: 4243, Status: "waiting", WaitingFor: "permission prompt"}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{waiting}}}
	done, _ := runUntil(t, Config{Home: home, Reader: r, PID: 9, JobsDir: jobs, Trees: goneTrees, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher kept running for a waiting session it wasn't asked to watch")
	}
	lines := recordLines(t, home)
	var gone, waited bool
	for _, l := range lines {
		switch {
		case l["kind"] == kindSession && l["session"] == sessA:
			gone = l["class"] == string(ClassGone)
		case l["kind"] == kindSession && l["session"] == sessB:
			waited = l["class"] == string(ClassWaitingOnPerson) && l["watched"] == false && l["waiting_on_person"] == true
		}
	}
	if !gone || !waited || finalLines(lines) != 1 || lines[len(lines)-1]["final"] != true {
		t.Fatalf("record = %v, want the gone line, the waiting line and a final pass line last", lines)
	}
	if r.listCalls() != 1 {
		t.Fatalf("the listing was read %d times, want once: the pass that saw the last session gone", r.listCalls())
	}
	if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); has {
		t.Fatal("the gone session's marker is still there")
	}
	if need, err := WatcherNeeded(home, time.Now()); err != nil || need {
		t.Fatalf("WatcherNeeded with only an undispatched session waiting = %v, %v", need, err)
	}
}

func TestRunWithNoMarkerRecordsOnePassAndAFinalLine(t *testing.T) {
	home := testHome(t)
	r := &fakeReader{}
	done, _ := runUntil(t, Config{Home: home, Reader: r, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a watcher with nothing to watch didn't end")
	}
	lines := recordLines(t, home)
	if len(lines) != 2 || finalLines(lines) != 1 || lines[1]["final"] != true {
		t.Fatalf("record = %v", lines)
	}
	if r.listCalls() != 0 {
		t.Fatalf("the listing was read %d times with nothing watched", r.listCalls())
	}
}

// TestRunStaysForAMarkerWrittenWhileItLeaves writes a marker after the
// exiting flag and before the second look: the watcher stays, takes the flag
// back, writes no final line and reads the new session at its next pass.
func TestRunStaysForAMarkerWrittenWhileItLeaves(t *testing.T) {
	home := testHome(t)
	written := false
	prev := beforeSecondLook
	beforeSecondLook = func() {
		if written {
			return
		}
		written = true
		if _, err := os.Lstat(hostdir.ObserverExitingPath(home)); err != nil {
			t.Errorf("the second look came before the exiting flag: %v", err)
		}
		if err := WriteMarker(hostdir.ObserverWatchedDir(home), testMarker(sessB)); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { beforeSecondLook = prev })
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessB, "bbbbbbbb")}}}
	done, cancel := runUntil(t, Config{Home: home, Reader: r, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	deadline := time.Now().Add(10 * time.Second)
	for r.listCalls() < 2 {
		select {
		case err := <-done:
			t.Fatalf("the watcher ended with a marker written while it left: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher didn't read the new session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(hostdir.ObserverExitingPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the exiting flag outlived the watcher's return: %v", err)
	}
	if n := finalLines(recordLines(t, home)); n != 0 {
		t.Fatalf("%d final lines from a watcher that stayed", n)
	}
}

func TestRunRemovesTheFlagsOnceItHoldsTheLock(t *testing.T) {
	home := testHome(t, sessA)
	if err := writeStamp(hostdir.ObserverExitingPath(home), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(hostdir.ObserverSpawnedPath(home), time.Now()); err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	done, cancel := runUntil(t, Config{Home: home, Reader: r, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	deadline := time.Now().Add(10 * time.Second)
	for r.listCalls() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("no pass")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range []string{hostdir.ObserverExitingPath(home), hostdir.ObserverSpawnedPath(home)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is still there under the new watcher: %v", p, err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestRunStaysForAMarkerItCantUse: a marker the watcher can't read still counts,
// so the watcher stays rather than leaving one the restart check would start
// it again for.
func TestRunStaysForAMarkerItCantUse(t *testing.T) {
	home := testHome(t)
	if err := os.WriteFile(filepath.Join(hostdir.ObserverWatchedDir(home), "broken.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{}
	done, cancel := runUntil(t, Config{Home: home, Reader: r, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	deadline := time.Now().Add(10 * time.Second)
	for len(recordLines(t, home)) < 3 {
		select {
		case err := <-done:
			t.Fatalf("the watcher ended with an unusable marker left: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher stopped passing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := finalLines(recordLines(t, home)); n != 0 {
		t.Fatalf("%d final lines", n)
	}
}

// BenchmarkWatcherNeededWithNoMarker is the cost every niwa command pays on a
// host with nothing watched.
func BenchmarkWatcherNeededWithNoMarker(b *testing.B) {
	home := b.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if need, err := WatcherNeeded(home, now); err != nil || need {
			b.Fatal(need, err)
		}
	}
}

// BenchmarkWatcherNeededWithALiveWatcher times the check on a host with a
// watched session and a watcher holding the lifetime lock: one directory
// read, one shared probe of the lock and one look for the exiting flag.
func BenchmarkWatcherNeededWithALiveWatcher(b *testing.B) {
	home := b.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		b.Fatal(err)
	}
	marker := filepath.Join(hostdir.ObserverWatchedDir(home), "f0f0f0f0-0000-4000-8000-000000000001.json")
	if err := os.WriteFile(marker, []byte("{}"), 0o600); err != nil {
		b.Fatal(err)
	}
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
	if err != nil {
		b.Fatal(err)
	}
	defer release()
	now := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if need, err := WatcherNeeded(home, now); err != nil || need {
			b.Fatal(need, err)
		}
	}
}
