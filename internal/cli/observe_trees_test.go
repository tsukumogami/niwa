package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// listingRunner is a runner whose listing is fixed.
type listingRunner struct{ listing runner.Listing }

func (r listingRunner) List(context.Context) (runner.Listing, error) { return r.listing, nil }
func (r listingRunner) Version(context.Context) (string, error) {
	return "2.1.332 (Claude Code)", nil
}

// countListings swaps the pass's process-listing hook for one that counts
// its calls and returns procs, built from the instances once they exist.
func countListings(t *testing.T, procs func() *removal.Listing) func() int {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return procs()
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

// stoppedSessions makes n watched sessions whose rows say done with no pid,
// each with an instance directory and a transcript whose last turn ended
// cleanly, and returns their markers and the listing.
func stoppedSessions(t *testing.T, home string, n int) ([]observe.Marker, runner.Listing) {
	t.Helper()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	var markers []observe.Marker
	var listing runner.Listing
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%08x-1111-4111-8111-111111111111", i+1)
		inst := filepath.Join(home, "ws", fmt.Sprintf("inst-%d", i))
		if err := os.MkdirAll(inst, 0o755); err != nil {
			t.Fatal(err)
		}
		transcript := sessionattach.TranscriptPath(home, inst, id)
		if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
			t.Fatal(err)
		}
		body := `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" +
			`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn"}}` + "\n"
		if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		m := observerMarker(id, fmt.Sprintf("d-%d", i), filepath.Join(home, "ws"), inst, time.Now())
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
			t.Fatal(err)
		}
		markers = append(markers, m)
		listing.Rows = append(listing.Rows, runner.Row{ID: id[:8], SessionID: id, State: "done"})
	}
	return markers, listing
}

func readingsOf(t *testing.T, home string) map[string]observe.SessionLine {
	t.Helper()
	entries, err := observe.ReadLog(home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]observe.SessionLine{}
	for _, e := range entries {
		for _, r := range e.Readings {
			out[r.Session] = r
		}
	}
	return out
}

// TestObserverTakesOneListingPerPass is the step's count: a pass with ten
// stopped sessions takes one process listing through the hook every removal
// pass takes its listing through, and each session is read against it.
func TestObserverTakesOneListingPerPass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	markers, listing := stoppedSessions(t, home, 10)
	calls := countListings(t, func() *removal.Listing { return &removal.Listing{} })

	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{listing}
	w := observe.NewWatcher(cfg, "2.1.332 (Claude Code)")
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := calls(); got != 1 {
		t.Fatalf("a pass with ten stopped sessions took %d process listings, want 1", got)
	}
	got := readingsOf(t, home)
	for _, m := range markers {
		r, ok := got[m.SessionID]
		if !ok || r.Class != observe.ClassFinished || r.Reason != observe.ReasonDoneQuietTree {
			t.Fatalf("session %s reading %+v, want finished", m.SessionID, r)
		}
	}
	left, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(left) != 0 {
		t.Fatalf("finished sessions kept %d markers", len(left))
	}
}

// TestObserverTreeBusyThenFinished holds a stopped session with a process
// still in its instance to can't tell, tree-busy, and lets it go finished on
// the pass after that process is gone.
func TestObserverTreeBusyThenFinished(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	markers, listing := stoppedSessions(t, home, 2)
	busy := true
	calls := countListings(t, func() *removal.Listing {
		if busy {
			return &removal.Listing{Procs: []removal.Process{{PID: 4321, Cwd: filepath.Join(markers[0].Instance, "repo")}}}
		}
		return &removal.Listing{}
	})

	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{listing}
	w := observe.NewWatcher(cfg, "2.1.332 (Claude Code)")
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := readingsOf(t, home)
	if r := got[markers[0].SessionID]; r.Class != observe.ClassCantTell || r.Reason != observe.ReasonTreeBusy || r.Sources.Tree != observe.TreeBusy {
		t.Fatalf("busy session reading %+v, want can't tell, tree-busy", r)
	}
	if r := got[markers[1].SessionID]; r.Class != observe.ClassFinished {
		t.Fatalf("quiet session reading %+v, want finished", r)
	}
	left, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(left) != 1 || left[0].SessionID != markers[0].SessionID {
		t.Fatalf("markers after the first pass = %+v, want only the busy session's", left)
	}

	busy = false
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := readingsOf(t, home)[markers[0].SessionID]; r.Class != observe.ClassFinished {
		t.Fatalf("after the process ended the reading is %+v, want finished", r)
	}
	if left, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home)); len(left) != 0 {
		t.Fatalf("markers after the second pass = %+v", left)
	}
	if got := calls(); got != 2 {
		t.Fatalf("two passes took %d listings, want 2", got)
	}
}

// TestObserverTakesNoListingWithoutAStoppedSession leaves the process
// listing alone on a pass where every session is working.
func TestObserverTakesNoListingWithoutAStoppedSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_, listing := stoppedSessions(t, home, 3)
	for i := range listing.Rows {
		listing.Rows[i].PID, listing.Rows[i].Status, listing.Rows[i].State = 100+i, "busy", "working"
	}
	calls := countListings(t, func() *removal.Listing { return &removal.Listing{} })
	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{listing}
	if err := observe.NewWatcher(cfg, "2.1.332 (Claude Code)").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := calls(); got != 0 {
		t.Fatalf("a pass with no stopped session took %d listings", got)
	}
}

// TestObserverReadsGoneFromRemovalsVerdict runs sessions with no row through
// the real hook: one whose job entry is gone is recorded gone and loses its
// marker; one whose job entry is still there is live by removal's verdict,
// recorded can't tell, and kept. One listing serves the pass.
func TestObserverReadsGoneFromRemovalsVerdict(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	markers, _ := stoppedSessions(t, home, 2)
	writeJobStateFile(t, jobsDirFor(home), markers[1].SessionID[:8], markers[1].SessionID, markers[1].Instance, nil)
	calls := countListings(t, func() *removal.Listing { return &removal.Listing{} })

	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{}
	if err := observe.NewWatcher(cfg, "2.1.332 (Claude Code)").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := readingsOf(t, home)
	if r := got[markers[0].SessionID]; r.Class != observe.ClassGone || r.Reason != observe.ReasonRemovalGone || r.Sources.Liveness != observe.LivenessGone {
		t.Fatalf("deleted session reading %+v, want gone", r)
	}
	if r := got[markers[1].SessionID]; r.Class != observe.ClassCantTell || r.Reason != observe.ReasonNoRowLive {
		t.Fatalf("listed session reading %+v, want can't tell, no-row-live", r)
	}
	left, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(left) != 1 || left[0].SessionID != markers[1].SessionID {
		t.Fatalf("markers = %+v, want only the live session's", left)
	}
	if n := calls(); n != 1 {
		t.Fatalf("the pass took %d listings, want 1", n)
	}
}

// TestObserverChecksARowsPIDAgainstTheListing finds a row's pid in the pass's
// one listing: a pid still there is can't tell, a pid gone is process died.
func TestObserverChecksARowsPIDAgainstTheListing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	markers, listing := stoppedSessions(t, home, 2)
	listing.Rows[0].PID, listing.Rows[1].PID = 5151, 5252
	countListings(t, func() *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{{PID: 5151, Cwd: filepath.Join(home, "elsewhere")}}}
	})
	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{listing}
	if err := observe.NewWatcher(cfg, "2.1.332 (Claude Code)").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := readingsOf(t, home)
	if r := got[markers[0].SessionID]; r.Class != observe.ClassCantTell || r.Reason != observe.ReasonPIDLive {
		t.Fatalf("listed pid reading %+v, want can't tell, pid-live", r)
	}
	if r := got[markers[1].SessionID]; r.Class != observe.ClassProcessDied || r.Reason != observe.ReasonPIDGone {
		t.Fatalf("missing pid reading %+v, want process died", r)
	}
}

// TestObserverLetsGoOfAGoneInstanceWithNoProcessListing runs a pass through
// the real hook with the process listing failing because its program can't
// be found. A session with no row whose instance was removed is recorded
// gone, and a done row whose instance was removed is recorded finished, both
// losing their markers. A done row whose instance still exists keeps its
// tree unreadable, and a session with no row that removal still finds live
// stays can't tell; both keep their markers.
func TestObserverLetsGoOfAGoneInstanceWithNoProcessListing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	markers, listing := stoppedSessions(t, home, 4)
	// Sessions 0 and 3 have no row; 3 still has a live job entry.
	listing.Rows = []runner.Row{listing.Rows[1], listing.Rows[2]}
	writeJobStateFile(t, jobsDirFor(home), markers[3].SessionID[:8], markers[3].SessionID, markers[3].Instance, nil)
	for _, i := range []int{0, 1, 3} {
		if err := os.RemoveAll(markers[i].Instance); err != nil {
			t.Fatal(err)
		}
	}
	countListings(t, func() *removal.Listing {
		return &removal.Listing{Err: fmt.Errorf("no lsof on the filtered PATH (%w)", exec.ErrNotFound)}
	})
	var log strings.Builder
	cfg := observerConfig(home, "", &log)
	cfg.Reader = listingRunner{listing}
	w := observe.NewWatcher(cfg, "2.1.332 (Claude Code)")
	for range 3 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := readingsOf(t, home)
	if r := got[markers[0].SessionID]; r.Class != observe.ClassGone || r.Reason != observe.ReasonInstanceGone || !r.Sources.InstanceGone {
		t.Fatalf("no-row session with its instance gone: %+v, want gone, instance-gone", r)
	}
	if r := got[markers[1].SessionID]; r.Class != observe.ClassFinished || r.Reason != observe.ReasonDoneQuietTree {
		t.Fatalf("done session with its instance gone: %+v, want finished", r)
	}
	if r := got[markers[2].SessionID]; r.Class != observe.ClassCantTell || r.Reason != observe.ReasonTreeUnreadable || r.Sources.InstanceGone {
		t.Fatalf("done session with its instance present: %+v, want can't tell, tree-unreadable", r)
	}
	if r := got[markers[3].SessionID]; r.Class != observe.ClassCantTell || r.Reason != observe.ReasonNoRowLive {
		t.Fatalf("live session with its instance gone: %+v, want can't tell, no-row-live", r)
	}
	left, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(left) != 2 || left[0].SessionID != markers[2].SessionID || left[1].SessionID != markers[3].SessionID {
		t.Fatalf("markers = %+v, want the present-instance and live sessions'", left)
	}
	if n := strings.Count(log.String(), "the process listing couldn't be read (missing)"); n != 1 {
		t.Fatalf("three passes with a missing lister logged %d lines, want 1: %q", n, log.String())
	}
}

func TestObserveListFailureKinds(t *testing.T) {
	for name, tc := range map[string]struct {
		procs *removal.Listing
		want  string
	}{
		"read":                {&removal.Listing{}, ""},
		"no listing":          {nil, runner.FaultFailed},
		"lsof not on PATH":    {&removal.Listing{Err: fmt.Errorf("no lsof on the filtered PATH (%w)", exec.ErrNotFound)}, runner.FaultMissing},
		"exec not found":      {&removal.Listing{Err: &exec.Error{Name: "lsof", Err: exec.ErrNotFound}}, runner.FaultMissing},
		"file missing":        {&removal.Listing{Err: fmt.Errorf("reading the system statistics: %w", &fs.PathError{Op: "open", Path: "/proc/stat", Err: fs.ErrNotExist})}, runner.FaultMissing},
		"permission":          {&removal.Listing{Err: fmt.Errorf("reading the system statistics: %w", &fs.PathError{Op: "open", Path: "/proc/stat", Err: fs.ErrPermission})}, runner.FaultDenied},
		"anything else":       {&removal.Listing{Err: io.ErrUnexpectedEOF}, runner.FaultFailed},
		"a timeout":           {&removal.Listing{Err: context.DeadlineExceeded}, runner.FaultFailed},
		"text says not found": {&removal.Listing{Err: errors.New("executable file not found in $PATH")}, runner.FaultFailed},
	} {
		if got := observeListFailure(tc.procs); got != tc.want {
			t.Errorf("%s: observeListFailure = %q, want %q", name, got, tc.want)
		}
	}
}

func TestInstanceGone(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		path string
		want bool
	}{
		"present":                    {dir, false},
		"removed":                    {filepath.Join(dir, "removed"), true},
		"empty path":                 {"", false},
		"a link to nothing is there": {link, false},
	} {
		if got := instanceGone(tc.path); got != tc.want {
			t.Errorf("%s: instanceGone = %v, want %v", name, got, tc.want)
		}
	}
}

func TestObserveLivenessMapsEveryVerdict(t *testing.T) {
	for in, want := range map[removal.Liveness]observe.Liveness{
		removal.LivenessGone:       observe.LivenessGone,
		removal.LivenessLive:       observe.LivenessLive,
		removal.LivenessStopped:    observe.LivenessLive,
		removal.LivenessUnreadable: observe.LivenessUnreadable,
	} {
		if got := observeLiveness(in); got != want {
			t.Errorf("observeLiveness(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestObserveProcess(t *testing.T) {
	procs := &removal.Listing{Procs: []removal.Process{{PID: 9}}}
	for name, tc := range map[string]struct {
		procs *removal.Listing
		pid   int
		want  observe.Process
	}{
		"no pid":           {procs, 0, observe.ProcessUnread},
		"listed":           {procs, 9, observe.ProcessLive},
		"not listed":       {procs, 10, observe.ProcessGone},
		"no listing":       {nil, 9, observe.ProcessUnreadable},
		"a failed listing": {&removal.Listing{Err: io.ErrUnexpectedEOF}, 9, observe.ProcessUnreadable},
		"no pid, no list":  {nil, 0, observe.ProcessUnread},
		"a negative pid":   {procs, -1, observe.ProcessUnread},
		"an empty listing": {&removal.Listing{}, 9, observe.ProcessGone},
	} {
		if got := observeProcess(tc.procs, tc.pid); got != tc.want {
			t.Errorf("%s: observeProcess = %q, want %q", name, got, tc.want)
		}
	}
}

func TestObserveTreeMapsEveryReading(t *testing.T) {
	for in, want := range map[removal.Tree]observe.Tree{
		removal.TreeQuiet:      observe.TreeQuiet,
		removal.TreeBusy:       observe.TreeBusy,
		removal.TreeUnreadable: observe.TreeUnreadable,
		removal.TreeUnread:     observe.TreeUnreadable,
	} {
		if got := observeTree(in); got != want {
			t.Errorf("observeTree(%v) = %q, want %q", in, got, want)
		}
	}
}
