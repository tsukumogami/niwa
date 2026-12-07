package observe

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// lockedLog is a log a running watcher writes to while the test reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// fakeFillIn answers with its markers and errors, and counts its calls and
// the listings read before its first one.
type fakeFillIn struct {
	mu          sync.Mutex
	reader      *fakeReader
	markers     []Marker
	errs        []error
	calls       int
	listsBefore int
	rows        int
}

func (f *fakeFillIn) fill(_ context.Context, l runner.Listing) ([]Marker, []error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls == 1 {
		f.listsBefore = f.reader.listCalls()
		f.rows = len(l.Rows)
	}
	return f.markers, f.errs
}

func (f *fakeFillIn) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// waitPasses waits until the record holds n pass lines and returns the
// record.
func waitPasses(t *testing.T, home string, n int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		lines := recordLines(t, home)
		passes := 0
		for _, l := range lines {
			if l["kind"] == kindPass {
				passes++
			}
		}
		if passes >= n {
			return lines
		}
		if time.Now().After(deadline) {
			t.Fatalf("the record holds %d pass lines, want %d: %v", passes, n, lines)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sessionsPerPass counts each pass's watched session lines by session id,
// one map per pass, in record order.
func sessionsPerPass(lines []map[string]any) []map[string]int {
	var out []map[string]int
	cur := map[string]int{}
	for _, l := range lines {
		switch {
		case l["kind"] == kindPass:
			out = append(out, cur)
			cur = map[string]int{}
		case l["kind"] == kindSession && l["watched"] == true:
			cur[l["session"].(string)]++
		}
	}
	return out
}

// TestRunFillInBeforeItsFirstPass starts a watcher with no marker and a
// FillIn that finds two live dispatched sessions: it reads one listing for
// the fill-in, calls FillIn once with it, and its first pass records both
// sessions as watched.
func TestRunFillInBeforeItsFirstPass(t *testing.T) {
	home := testHome(t)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	b := testMarker(sessB)
	b.DispatchID, b.WorkspaceRoot, b.Instance = "fill-in", "/ws2", "/ws2/inst-2"
	f := &fakeFillIn{reader: r, markers: []Marker{testMarker(sessA), b}}
	runUntil(t, Config{Home: home, Reader: r, FillIn: f.fill, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	first := sessionsPerPass(waitPasses(t, home, 1))[0]
	if first[sessA] != 1 || first[sessB] != 1 || len(first) != 2 {
		t.Fatalf("first pass session lines = %v, want one watched line for each filled-in session", first)
	}
	if f.callCount() != 1 || f.listsBefore != 1 || f.rows != 2 {
		t.Fatalf("FillIn ran %d times after %d listings, given %d rows; want once, after the one start-up listing", f.callCount(), f.listsBefore, f.rows)
	}
	markers, bad := ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(bad) != 0 || len(markers) != 2 || markers[1] != b {
		t.Fatalf("markers = %v (bad %v), want both, the fill-in one read back as written", markers, bad)
	}
}

// TestRunFillInLeavesAnExistingMarker fills in a session that already has a
// marker: the marker dispatch wrote stays byte for byte, and every pass
// records each session at most once.
func TestRunFillInLeavesAnExistingMarker(t *testing.T) {
	home := testHome(t, sessA)
	path := filepath.Join(hostdir.ObserverWatchedDir(home), sessA+".json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	again := testMarker(sessA)
	again.DispatchID = "fill-in"
	f := &fakeFillIn{reader: r, markers: []Marker{again, testMarker(sessB)}}
	runUntil(t, Config{Home: home, Reader: r, FillIn: f.fill, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	passes := sessionsPerPass(waitPasses(t, home, 3))
	if passes[0][sessA] != 1 || passes[0][sessB] != 1 {
		t.Fatalf("first pass session lines = %v, want each session once", passes[0])
	}
	for i, p := range passes {
		if p[sessA] > 1 || p[sessB] > 1 {
			t.Fatalf("pass %d recorded a session more than once: %v", i, p)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("the existing marker was rewritten: before %s, after %s (%v)", before, after, err)
	}
}

// TestRunFillInSkippedOnAnUnreadableListing gives the watcher a
// listing it can't read: it doesn't call FillIn, writes no marker, says so
// once, and still passes over the marker that exists.
func TestRunFillInSkippedOnAnUnreadableListing(t *testing.T) {
	home := testHome(t, sessA)
	r := &fakeReader{listErr: errors.New("runner gone")}
	f := &fakeFillIn{reader: r, markers: []Marker{testMarker(sessB)}}
	log := &lockedLog{}
	runUntil(t, Config{Home: home, Reader: r, FillIn: f.fill, Log: log, Interval: 20 * time.Millisecond, LockWait: 100 * time.Millisecond})
	first := sessionsPerPass(waitPasses(t, home, 3))[0]
	if f.callCount() != 0 {
		t.Fatalf("FillIn ran %d times without a listing", f.callCount())
	}
	if _, err := os.Lstat(filepath.Join(hostdir.ObserverWatchedDir(home), sessB+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a marker was filled in without a listing: %v", err)
	}
	if n := strings.Count(log.String(), "no session was filled in at start"); n != 1 {
		t.Fatalf("the skipped fill-in was logged %d times, want once:\n%s", n, log.String())
	}
	if first[sessA] != 1 || len(first) != 1 {
		t.Fatalf("first pass session lines = %v, want the existing marker's session", first)
	}
}

// TestRunLogsEachFillInErrorOnce returns one error twice and another once:
// each is logged once, and the filled-in session is still recorded.
func TestRunLogsEachFillInErrorOnce(t *testing.T) {
	home := testHome(t)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	e1 := errors.New("skipping the session mapping /ws/.niwa/sessions/x.json: it doesn't parse as a session mapping")
	f := &fakeFillIn{reader: r, markers: []Marker{testMarker(sessA)}, errs: []error{e1, e1, errors.New("a second fault")}}
	log := &lockedLog{}
	runUntil(t, Config{Home: home, Reader: r, FillIn: f.fill, Log: log, Interval: time.Hour, LockWait: 100 * time.Millisecond})
	first := sessionsPerPass(waitPasses(t, home, 1))[0]
	if n := strings.Count(log.String(), e1.Error()); n != 1 {
		t.Fatalf("the error was logged %d times, want once:\n%s", n, log.String())
	}
	if !strings.Contains(log.String(), "a second fault") {
		t.Fatalf("the second error wasn't logged:\n%s", log.String())
	}
	if first[sessA] != 1 {
		t.Fatalf("first pass session lines = %v", first)
	}
}
