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

// runExitWait bounds how long a test's cleanup waits for a cancelled watcher
// to return. Once its context ends, Run finishes the pass it is in and its
// deferred removals; with the fake readers these tests use, that takes
// milliseconds even under -race. 10 seconds is the deadline the package's
// tests already give a watcher to make progress (waitPasses), so a slow
// runner never trips it, while a watcher that doesn't stop fails its own test
// instead of hanging until go test's timeout.
const runExitWait = 10 * time.Second

// runUntil runs Run in the background and returns its result channel and the
// cancel that ends it. The test may read the result itself. Either way, its
// cleanup cancels Run and waits for it to return, so the watcher's last
// writes under home (the record, the listing-unreadable file, the removals
// Run defers) are done before t.TempDir's cleanup removes home. Cleanups run
// last in, first out, and home was made before runUntil was called, so this
// wait always comes first.
func runUntil(t *testing.T, cfg Config) (<-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		done <- Run(ctx, cfg)
		close(exited)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(runExitWait):
			t.Errorf("the watcher hadn't returned %v after its context was cancelled", runExitWait)
		}
	})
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
// session, which is gone. The watcher records the gone one, removes its
// marker and ends with a final line. It writes no line for the waiting one,
// and a session it wasn't asked to watch never keeps it running.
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
	var gone, other bool
	for _, l := range lines {
		switch {
		case l["kind"] == kindSession && l["session"] == sessA:
			gone = l["class"] == string(ClassGone)
		case l["kind"] == kindSession:
			other = true
		}
	}
	if !gone || other || finalLines(lines) != 1 || lines[len(lines)-1]["final"] != true {
		t.Fatalf("record = %v, want the gone line, no line for the undispatched session, and a final pass line last", lines)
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

// noListingTrees answers every query the way the cli supplier does when the
// process listing fails: an unreadable tree, a listing failure of kind
// missing, the given verdict, and InstanceGone from an Lstat of the
// instance path.
func noListingTrees(verdict Liveness) func(context.Context, []TreeQuery) map[string]TreeReading {
	return func(_ context.Context, qs []TreeQuery) map[string]TreeReading {
		out := map[string]TreeReading{}
		for _, q := range qs {
			_, err := os.Lstat(q.Instance)
			out[q.Session] = TreeReading{
				Tree:         TreeUnreadable,
				Liveness:     verdict,
				InstanceGone: errors.Is(err, os.ErrNotExist),
				ListFailure:  runner.FaultMissing,
			}
		}
		return out
	}
}

// watchedWithInstance is a home watching session, whose marker names
// instance as the session's instance directory.
func watchedWithInstance(t *testing.T, session, instance string) string {
	t.Helper()
	home := testHome(t)
	m := testMarker(session)
	m.Instance = instance
	if err := WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	return home
}

func waitDone(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher didn't end once its last session's instance was gone")
	}
}

// TestRunEndsWithNoProcessListingOnceTheInstanceIsGone runs the watcher with
// the process listing failing every pass. The one marked session's instance
// directory was removed and the runner lists no row for it, so its tree
// reads quiet: it is recorded gone, its marker goes, and the watcher writes
// the exiting flag and ends with a final line.
func TestRunEndsWithNoProcessListingOnceTheInstanceIsGone(t *testing.T) {
	inst := filepath.Join(t.TempDir(), "inst-1")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatal(err)
	}
	home := watchedWithInstance(t, sessA, inst)
	if err := os.Remove(inst); err != nil {
		t.Fatal(err)
	}
	done, _ := runUntil(t, Config{Home: home, Reader: &fakeReader{}, PID: 9, Trees: noListingTrees(LivenessGone), Interval: time.Hour, LockWait: 100 * time.Millisecond})
	waitDone(t, done)
	lines := recordLines(t, home)
	if len(lines) != 3 || lines[0]["class"] != string(ClassGone) || lines[0]["reason"] != ReasonInstanceGone || lines[2]["final"] != true {
		t.Fatalf("record = %v, want the gone line, its pass line and a final pass line", lines)
	}
	src := lines[0]["sources"].(map[string]any)
	if src["tree"] != string(TreeUnreadable) || src["instanceGone"] != true {
		t.Fatalf("sources = %v, want the unreadable tree and the gone instance it was read quiet from", src)
	}
	if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); has {
		t.Fatal("the gone session's marker is still there")
	}
	if _, err := os.Lstat(hostdir.ObserverExitingPath(home)); err != nil {
		t.Fatalf("no exiting flag after the watcher ended: %v", err)
	}
}

// TestPassWithNoProcessListingKeepsSessionsItCantReadAsGone runs one pass
// with the process listing failing over three sessions it can't let go of:
// one whose instance still exists keeps its tree unreadable, one removal
// still finds live and one with a live row stay as they were, and every
// marker stays.
func TestPassWithNoProcessListingKeepsSessionsItCantReadAsGone(t *testing.T) {
	present := t.TempDir()
	cases := []struct {
		name     string
		instance string
		verdict  Liveness
		rows     []runner.Row
		reason   string
	}{
		{"instance present", present, LivenessGone, nil, ReasonTreeUnreadable},
		{"removal live, instance gone", "/ws/gone-inst", LivenessLive, nil, ReasonNoRowLive},
		{"live row, instance gone", "/ws/gone-inst", LivenessGone, []runner.Row{busy(sessA, "aaaaaaaa")}, ReasonBusyLivePID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := watchedWithInstance(t, sessA, tc.instance)
			w := NewWatcher(Config{Home: home, Reader: &fakeReader{listing: runner.Listing{Rows: tc.rows}}, PID: 9,
				Now: (&fakeClock{t: time.Now()}).now, Trees: noListingTrees(tc.verdict)}, "v")
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			lines := recordLines(t, home)
			if len(lines) != 2 || lines[0]["reason"] != tc.reason {
				t.Fatalf("record = %v, want one line with reason %s", lines, tc.reason)
			}
			if c := lines[0]["class"]; c == string(ClassGone) || c == string(ClassFinished) {
				t.Fatalf("class = %v, want the session kept", c)
			}
			if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); !has {
				t.Fatal("the marker went")
			}
		})
	}
}

// TestRunLetsGoOfAFilledInSessionWhoseInstanceIsGone fills in a session at
// start-up whose instance exists, with the process listing failing: it is
// kept while the instance is there and, once the instance is removed, is
// recorded gone, its marker removed, and the watcher ends, as for a session
// whose marker dispatch wrote.
func TestRunLetsGoOfAFilledInSessionWhoseInstanceIsGone(t *testing.T) {
	inst := filepath.Join(t.TempDir(), "inst-2")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatal(err)
	}
	home := testHome(t)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessB, "bbbbbbbb")}}}
	m := testMarker(sessB)
	m.DispatchID, m.Instance = "fill-in", inst
	f := &fakeFillIn{reader: r, markers: []Marker{m}}
	done, _ := runUntil(t, Config{Home: home, Reader: r, PID: 9, FillIn: f.fill, Trees: noListingTrees(LivenessGone), Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	waitPasses(t, home, 1)
	// The session's process ends and the listing drops its row: its tree
	// is unreadable while the instance exists.
	r.set(runner.Listing{}, nil)
	deadline := time.Now().Add(10 * time.Second)
	for !hasReason(recordLines(t, home), ReasonTreeUnreadable) {
		if time.Now().After(deadline) {
			t.Fatalf("no tree-unreadable line while the instance exists: %v", recordLines(t, home))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); !has {
		t.Fatal("the filled-in marker went while its instance existed")
	}
	if err := os.Remove(inst); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done)
	lines := recordLines(t, home)
	if !hasReason(lines, ReasonInstanceGone) || finalLines(lines) != 1 {
		t.Fatalf("record = %v, want an instance-gone line and a final line", lines)
	}
	if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); has {
		t.Fatal("the filled-in session's marker is still there")
	}
}

func hasReason(lines []map[string]any, reason string) bool {
	for _, l := range lines {
		if l["kind"] == kindSession && l["reason"] == reason {
			return true
		}
	}
	return false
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

// TestRunStaysForTheRouteAndEndsAfterItsRemoval holds a watcher whose last
// dispatched session is gone running while an alert route is set, and ends
// it with a final pass line once the route is removed.
func TestRunStaysForTheRouteAndEndsAfterItsRemoval(t *testing.T) {
	home := testHome(t, sessA)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	r := &fakeReader{}
	done, _ := runUntil(t, Config{Home: home, Reader: r, PID: 9, Trees: goneTrees, Send: send.send, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if has, _ := HasMarkers(hostdir.ObserverWatchedDir(home)); has {
			if _, err := os.Lstat(filepath.Join(hostdir.ObserverWatchedDir(home), sessA+".json")); os.IsNotExist(err) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the gone session's marker was never removed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("the watcher ended with a route still set: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := RemoveAlertRoute(home); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher kept running after the route was removed")
	}
	lines := recordLines(t, home)
	if finalLines(lines) != 1 || lines[len(lines)-1]["final"] != true {
		t.Fatalf("record = %v, want one final pass line last", lines)
	}
	if len(send.sent()) != 0 {
		t.Errorf("sent %+v with no session waiting", send.sent())
	}
}

// TestARouteAloneCallsForAWatcher starts a watcher for a host with a route
// and no dispatched session.
func TestARouteAloneCallsForAWatcher(t *testing.T) {
	home := testHome(t)
	if need, err := WatcherNeeded(home, time.Now()); err != nil || need {
		t.Fatalf("WatcherNeeded with nothing set = %v, %v", need, err)
	}
	setTestRoute(t, home, false)
	if need, err := WatcherNeeded(home, time.Now()); err != nil || !need {
		t.Fatalf("WatcherNeeded with a route = %v, %v", need, err)
	}
}
