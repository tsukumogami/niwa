package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

const sessB = "bbbbbbbb-2222-4222-8222-222222222222"

// fakeReader is a runner that counts its calls.
type fakeReader struct {
	mu       sync.Mutex
	listing  runner.Listing
	listErr  error
	lists    int
	versions int
}

func (f *fakeReader) List(context.Context) (runner.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	return f.listing, f.listErr
}

func (f *fakeReader) Version(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions++
	return "2.1.332 (Claude Code)", nil
}

func (f *fakeReader) set(l runner.Listing, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listing, f.listErr = l, err
}

func (f *fakeReader) listCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

// fakeClock moves on a minute every read, so each pass has its own time.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Minute)
	return c.t
}

// testHome is a home with the observer tree made and the given sessions
// watched.
func testHome(t *testing.T, sessions ...string) string {
	t.Helper()
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if err := WriteMarker(hostdir.ObserverWatchedDir(home), testMarker(s)); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func busy(session, id string) runner.Row {
	return runner.Row{ID: id, SessionID: session, PID: 4242, Status: "busy", State: "working"}
}

// recordLines reads every complete line of the record under home. Tests call
// it while a watcher is still running, and appendPrivate creates a day file
// before it writes the pass's lines to it, so a read can find the file empty
// or, in principle, a write not yet finished. Every write ends its last line
// with a newline, so only the text up to the last newline is read: what
// follows it is a write in flight, read on the caller's next poll. Every
// complete line must still parse.
func recordLines(t *testing.T, home string) []map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(home), "*.jsonl"))
	var out []map[string]any
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		end := strings.LastIndex(string(data), "\n")
		if end < 0 {
			continue
		}
		for _, l := range strings.Split(string(data[:end]), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("record line %q: %v", l, err)
			}
			out = append(out, m)
		}
	}
	return out
}

func newTestWatcher(home string, r runner.Reader, clock *fakeClock) *Watcher {
	return NewWatcher(Config{Home: home, Reader: r, RunnerPath: "/bin/claude", PID: 77, Now: clock.now}, "2.1.332 (Claude Code)")
}

func TestPassReadsTheListingOnceForEveryWatchedSession(t *testing.T) {
	home := testHome(t, sessA, sessB)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.listCalls() != 1 {
		t.Fatalf("a pass over two watched sessions read the listing %d times, want 1", r.listCalls())
	}
	lines := recordLines(t, home)
	if len(lines) != 3 {
		t.Fatalf("first pass wrote %d lines, want two session lines and a pass line: %v", len(lines), lines)
	}
	for i, want := range []string{sessA, sessB} {
		if lines[i]["kind"] != "session" || lines[i]["session"] != want || lines[i]["class"] != "working" || lines[i]["would"] != "leave-alone" {
			t.Errorf("line %d = %v", i, lines[i])
		}
		if lines[i]["workspace"] != "/ws" || lines[i]["instance"] != "/ws/inst-1" {
			t.Errorf("line %d workspace/instance = %v", i, lines[i])
		}
	}
	p := lines[2]
	if p["kind"] != "pass" || p["runner"] != "2.1.332 (Claude Code)" || p["runner_path"] != "/bin/claude" || p["pid"] != float64(77) {
		t.Errorf("pass line = %v", p)
	}
	if counts, _ := p["counts"].(map[string]any); counts["working"] != float64(2) {
		t.Errorf("counts = %v", p["counts"])
	}
	if _, ok := p["unreadable"]; ok {
		t.Errorf("a readable pass carries unreadable: %v", p)
	}
}

func TestPassWritesOnlyChanges(t *testing.T) {
	home := testHome(t, sessA, sessB)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)})
	ctx := context.Background()
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	// Nothing changed: only a pass line, naming both as unchanged.
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	lines := recordLines(t, home)
	if len(lines) != 4 || lines[3]["kind"] != "pass" {
		t.Fatalf("an unchanged pass wrote %v", lines[3:])
	}
	if u, _ := lines[3]["unchanged"].([]any); len(u) != 2 || u[0] != "aaaaaaaa" || u[1] != "bbbbbbbb" {
		t.Fatalf("unchanged = %v", lines[3]["unchanged"])
	}
	// B's process exits: B's line, then the pass line naming A unchanged.
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), {ID: "bbbbbbbb", SessionID: sessB, State: "done"}}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	lines = recordLines(t, home)
	if len(lines) != 6 {
		t.Fatalf("got %d lines, want 6", len(lines))
	}
	// B's row is done with no process, and this watcher has no tree reader,
	// so B can't be called finished.
	if lines[4]["session"] != sessB || lines[4]["class"] != "can't tell" || lines[4]["reason"] != ReasonTreeUnreadable {
		t.Fatalf("change line = %v", lines[4])
	}
	if u, _ := lines[5]["unchanged"].([]any); len(u) != 1 || u[0] != "aaaaaaaa" {
		t.Fatalf("unchanged = %v", lines[5]["unchanged"])
	}
	// Only the sources changing is a change too.
	r.set(runner.Listing{Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, PID: 5000, Status: "busy", State: "working"}, {ID: "bbbbbbbb", SessionID: sessB, State: "done"}}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	lines = recordLines(t, home)
	if len(lines) != 8 || lines[6]["session"] != sessA || lines[6]["class"] != "working" {
		t.Fatalf("a sources change wrote %v", lines[6:])
	}
}

func TestPassWithAnUnreadableListing(t *testing.T) {
	home := testHome(t, sessA, sessB)
	r := &fakeReader{listErr: errors.New("claude agents: exit status 1")}
	var log bytes.Buffer
	w := NewWatcher(Config{Home: home, Reader: r, Now: (&fakeClock{t: time.Now()}).now, Log: &log}, "v")
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := recordLines(t, home)
	if len(lines) != 3 {
		t.Fatalf("got %d lines", len(lines))
	}
	for _, l := range lines[:2] {
		if l["class"] != "can't tell" || l["reason"] != ReasonListingUnreadable {
			t.Errorf("session line = %v", l)
		}
	}
	if lines[2]["unreadable"] != true {
		t.Errorf("pass line = %v", lines[2])
	}
	if !strings.Contains(log.String(), "couldn't be read") {
		t.Errorf("log = %q", log.String())
	}
}

// TestListingFailuresAreLoggedOncePerKind fails the session listing on
// several passes in a row, then the process listing on several more: each
// logs one line per kind of fault for the watcher's lifetime, and a new kind
// gets a line of its own.
func TestListingFailuresAreLoggedOncePerKind(t *testing.T) {
	home := testHome(t, sessA)
	r := &fakeReader{listErr: errors.New("claude agents: exit status 1")}
	kind := runner.FaultMissing
	trees := func(_ context.Context, qs []TreeQuery) map[string]TreeReading {
		out := map[string]TreeReading{}
		for _, q := range qs {
			out[q.Session] = TreeReading{Tree: TreeUnreadable, Liveness: LivenessGone, ListFailure: kind}
		}
		return out
	}
	var log bytes.Buffer
	w := NewWatcher(Config{Home: home, Reader: r, Now: (&fakeClock{t: time.Now()}).now, Log: &log, Trees: trees}, "v")
	pass := func(n int) {
		t.Helper()
		for range n {
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
	}
	pass(3)
	if n := strings.Count(log.String(), "the session listing couldn't be read"); n != 1 {
		t.Fatalf("three failed session listings logged %d lines, want 1: %q", n, log.String())
	}
	r.set(runner.Listing{}, os.ErrPermission)
	pass(2)
	if n := strings.Count(log.String(), "the session listing couldn't be read"); n != 2 {
		t.Fatalf("a new kind of session-listing fault logged %d lines in all, want 2: %q", n, log.String())
	}
	r.set(runner.Listing{}, nil)
	pass(3)
	if n := strings.Count(log.String(), "the process listing couldn't be read (missing)"); n != 1 {
		t.Fatalf("three failed process listings logged %d lines, want 1: %q", n, log.String())
	}
	kind = runner.FaultDenied
	pass(2)
	if n := strings.Count(log.String(), "the process listing couldn't be read"); n != 2 {
		t.Fatalf("a new kind of process-listing fault logged %d lines in all, want 2: %q", n, log.String())
	}
}

func TestPassWithNoMarkersReadsNoListing(t *testing.T) {
	home := testHome(t)
	r := &fakeReader{}
	w := newTestWatcher(home, r, &fakeClock{t: time.Now()})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.listCalls() != 0 {
		t.Fatal("a pass with nothing watched read the listing")
	}
	if lines := recordLines(t, home); len(lines) != 1 || lines[0]["kind"] != "pass" {
		t.Fatalf("lines = %v", lines)
	}
}

func TestPassReportsAnInvalidMarkerOnceAndCarriesOn(t *testing.T) {
	home := testHome(t, sessA)
	if err := os.WriteFile(filepath.Join(hostdir.ObserverWatchedDir(home), "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	w := NewWatcher(Config{Home: home, Reader: r, Now: (&fakeClock{t: time.Now()}).now, Log: &log}, "v")
	for range 2 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.String(), "bad.json"); n != 1 {
		t.Fatalf("the bad marker was reported %d times: %q", n, log.String())
	}
	if lines := recordLines(t, home); len(lines) != 3 || lines[0]["session"] != sessA {
		t.Fatalf("lines = %v", lines)
	}
}

func TestPassRefusesARecordOthersCanReach(t *testing.T) {
	home := testHome(t, sessA)
	day := dayFile(hostdir.ObserverRecordDir(home), time.Date(2026, 11, 29, 0, 1, 0, 0, time.UTC))
	if err := os.WriteFile(day, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(day, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)})
	if err := w.Pass(context.Background()); err == nil {
		t.Fatal("a pass appended to a world-readable record")
	}
	// The failed pass didn't move the baseline: once the file is private
	// again, the next pass writes the session's line.
	if err := os.Chmod(day, 0o600); err != nil {
		t.Fatal(err)
	}
	w.cfg.Now = func() time.Time { return time.Date(2026, 11, 29, 0, 2, 0, 0, time.UTC) }
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lines := recordLines(t, home); len(lines) != 2 || lines[0]["kind"] != "session" {
		t.Fatalf("lines = %v", lines)
	}
}

func TestRunPassesUntilCancelled(t *testing.T) {
	home := testHome(t, sessA)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Home: home, Reader: r, PID: 1, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for r.listCalls() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("Run didn't keep passing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't end with its context")
	}
	if r.versions != 1 {
		t.Fatalf("the version was read %d times, want once", r.versions)
	}
	// The lock is free again once Run returned.
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "test")
	if err != nil {
		t.Fatalf("the lock outlived Run: %v", err)
	}
	release()
}

func TestRunExitsCleanlyWhenAnotherWatcherHoldsTheLock(t *testing.T) {
	home := testHome(t, sessA)
	release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r := &fakeReader{}
	const wait = 200 * time.Millisecond
	start := time.Now()
	err = Run(context.Background(), Config{Home: home, Reader: r, LockWait: wait, Interval: time.Hour})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("a watcher that lost the lock returned %v, want nil", err)
	}
	if elapsed < wait || elapsed > wait+3*time.Second {
		t.Fatalf("Run returned after %s; it should wait about %s for the lock", elapsed, wait)
	}
	if r.listCalls() != 0 || r.versions != 0 {
		t.Fatal("a watcher without the lock read the runner")
	}
	if lines := recordLines(t, home); len(lines) != 0 {
		t.Fatalf("a watcher without the lock recorded %v", lines)
	}
}

func TestRunRefusesAnObserverTreeThatIsntADirectory(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostdir.ObserverDir(home), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), Config{Home: home, Reader: &fakeReader{}}); err == nil {
		t.Fatal("Run accepted a file at the observer directory")
	}
}
