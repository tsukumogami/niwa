package observe

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The relaunch note as Claude Code 2.1.346 wrote it, the fixture the sources
// package pins the match to.
const relaunchNoteFixture = "sources/testdata/relaunch-note-2.1.346.jsonl"

// diedRig is one dispatched session watched pass after pass: the listing,
// the tree answers, the daemon log and the transcript can each change
// between passes.
type diedRig struct {
	t          *testing.T
	home       string
	w          *Watcher
	reader     *fakeReader
	answers    map[string]TreeReading
	daemon     string
	transcript string
}

func newDiedRig(t *testing.T) *diedRig {
	t.Helper()
	r := &diedRig{t: t, home: testHome(t, sessA), answers: map[string]TreeReading{}}
	dir := t.TempDir()
	r.daemon = filepath.Join(dir, "daemon.log")
	r.transcript = filepath.Join(dir, "t.jsonl")
	r.appendTo(r.daemon, `[2026-12-12T03:41:18.795Z] [bg] bg claimed-spare aaaaaaaa (shell)`)
	r.appendTo(r.transcript, `{"type":"user","message":{"role":"user","content":"do it"}}`)
	r.w, _ = classWatcher(t, r.home, nil, r.answers, Config{DaemonLog: r.daemon, Transcript: func(Marker) string { return r.transcript }})
	r.reader = r.w.cfg.Reader.(*fakeReader)
	return r
}

func (r *diedRig) appendTo(path, line string) {
	r.t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		r.t.Fatal(err)
	}
}

// work grows the transcript by one model reply.
func (r *diedRig) work() {
	r.appendTo(r.transcript, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working"}]}}`)
}

// relaunch writes the runner's relaunch note, as it does as the first line of
// a session it restarted after its process exited unexpectedly.
func (r *diedRig) relaunch() {
	r.t.Helper()
	note, err := os.ReadFile(relaunchNoteFixture)
	if err != nil {
		r.t.Fatal(err)
	}
	r.appendTo(r.transcript, string(bytes.TrimRight(note, "\n")))
}

// pass lists rows (a nil listing error) and runs one pass, returning the
// reading it took of the session.
func (r *diedRig) pass(rows ...runner.Row) Reading {
	r.t.Helper()
	r.reader.set(runner.Listing{Rows: rows}, nil)
	return r.passNow()
}

func (r *diedRig) passNow() Reading {
	r.t.Helper()
	if err := r.w.Pass(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return r.w.last[sessA]
}

func busyPID(pid int) runner.Row {
	return runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: pid, Status: "busy", State: "working"}
}

// deadRow is the row the runner lists for a session whose process died
// mid-run: no pid, no status, still working.
var deadRow = runner.Row{ID: "aaaaaaaa", SessionID: sessA, State: "working"}

func wantDied(t *testing.T, step string, got Reading, class Class, reason string) {
	t.Helper()
	if got.Class != class || got.Reason != reason {
		t.Fatalf("%s: %q / %q, want %q / %q", step, got.Class, got.Reason, class, reason)
	}
}

// TestKilledSessionTheRunnerRelaunchesBeforeAPass records process died for a
// death no pass saw, from the relaunch note the transcript gained, and reads
// the relaunched session afresh on the pass after.
func TestKilledSessionTheRunnerRelaunchesBeforeAPass(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.work()
	wantDied(t, "working", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	// Killed and relaunched between two passes.
	r.relaunch()
	r.work()
	got := r.pass(busyPID(200))
	wantDied(t, "relaunched", got, ClassProcessDied, ReasonRunnerRelaunched)
	if !got.Sources.Relaunched || got.Would != WouldBringBack {
		t.Fatalf("relaunched reading = %+v", got)
	}
	if l := lastReading(t, r.home, sessA); l["reason"] != ReasonRunnerRelaunched {
		t.Fatalf("recorded %v", l)
	}
	r.work()
	wantDied(t, "after the relaunch", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
	wantDied(t, "quiet after the relaunch", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
}

// TestKilledSessionAPassSeesDead records process died from the dead row in
// the window before the runner relaunches, and doesn't record the same death
// again from the note the relaunch writes.
func TestKilledSessionAPassSeesDead(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.work()
	wantDied(t, "working", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	got := r.pass(deadRow)
	wantDied(t, "dead window", got, ClassProcessDied, ReasonWorkingNoProcess)
	if got.Sources.Daemon != "running" || got.Sources.State != "working" || got.Sources.Tree != TreeQuiet {
		t.Fatalf("dead window sources = %+v", got.Sources)
	}
	r.relaunch()
	r.work()
	wantDied(t, "relaunched", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
}

// TestKilledSessionTheRunnerDoesntRelaunch records process died on every
// pass while the row stays working with no process, never can't tell.
func TestKilledSessionTheRunnerDoesntRelaunch(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	for i := 0; i < 3; i++ {
		wantDied(t, "dead", r.pass(deadRow), ClassProcessDied, ReasonWorkingNoProcess)
	}
}

// TestLiveWorkingSessionIsNeverProcessDied reads a session that keeps
// working, its transcript growing every pass with no relaunch note, as
// working, including on the observer's first pass over a transcript that
// already holds an old note.
func TestLiveWorkingSessionIsNeverProcessDied(t *testing.T) {
	r := newDiedRig(t)
	r.relaunch()
	r.work()
	wantDied(t, "first pass over an old note", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	for i := 0; i < 3; i++ {
		r.work()
		wantDied(t, "working", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	}
	// A live row whose tree is busy and whose pid moved, with no note:
	// nothing says a process died.
	r.work()
	wantDied(t, "a new pid, no note", r.pass(busyPID(300)), ClassWorking, ReasonBusyLivePID)
}

// TestStoppedOnPurposeIsNeverProcessDied reads a session stopped with
// claude stop, then resumed, as stopped on purpose and then working: the
// daemon settles the stop killed, and a resume writes no relaunch note.
func TestStoppedOnPurposeIsNeverProcessDied(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.appendTo(r.daemon, `[2026-12-12T03:50:35.313Z] [bg] bg settled aaaaaaaa (killed)`)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	stopped := runner.Row{ID: "aaaaaaaa", SessionID: sessA, State: "stopped"}
	wantDied(t, "stopped", r.pass(stopped), ClassStoppedOnPurpose, ReasonStoppedKilled)
	// A stop whose row still says working (the listing behind the log)
	// isn't read as a death: the daemon settled it.
	wantDied(t, "stopped, row behind", r.pass(deadRow), ClassCantTell, ReasonNoLiveProcess)
	// Resumed between passes: a new claim and a new pid, but no note.
	r.appendTo(r.daemon, `[2026-12-12T03:51:28.756Z] [bg] bg claimed-spare aaaaaaaa (shell)`)
	r.work()
	wantDied(t, "resumed", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
}

// TestUnreadableListingIsNeverProcessDied reads every pass whose listing
// couldn't be read as can't tell, whatever the transcript gained.
func TestUnreadableListingIsNeverProcessDied(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.relaunch()
	r.work()
	r.reader.set(runner.Listing{}, errors.New("claude agents failed"))
	wantDied(t, "unreadable", r.passNow(), ClassCantTell, ReasonListingUnreadable)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	wantDied(t, "unreadable again", r.passNow(), ClassCantTell, ReasonListingUnreadable)
}

// TestRelaunchWithAnUnreadableTranscript gives no reading from a transcript
// it can't read for the note: the row decides the class.
func TestRelaunchWithAnUnreadableTranscript(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.relaunch()
	if err := os.Chmod(r.transcript, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(r.transcript, 0o600) })
	if f, err := os.Open(r.transcript); err == nil {
		f.Close()
		t.Skip("the transcript is still readable (running as root)")
	}
	wantDied(t, "unreadable note", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
}

// TestLaunchingSessionIsNeverProcessDied reads a session the runner has
// claimed but not yet given a process as can't tell: the watcher never saw it
// live, so the row is a launch, not a death.
func TestLaunchingSessionIsNeverProcessDied(t *testing.T) {
	r := newDiedRig(t)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	wantDied(t, "launching", r.pass(deadRow), ClassCantTell, ReasonDaemonRunning)
	wantDied(t, "still launching", r.pass(deadRow), ClassCantTell, ReasonDaemonRunning)
	wantDied(t, "started", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
}

// TestResumeAfterASeenStopIsNeverProcessDied reads a session stopped on
// purpose, then resumed, as can't tell while the resume has no process yet:
// the pass that read the stop's settle cleared the live sighting.
func TestResumeAfterASeenStopIsNeverProcessDied(t *testing.T) {
	r := newDiedRig(t)
	wantDied(t, "first pass", r.pass(busyPID(100)), ClassWorking, ReasonBusyLivePID)
	r.appendTo(r.daemon, `[2026-12-12T03:50:35.313Z] [bg] bg settled aaaaaaaa (killed)`)
	r.answers[sessA] = TreeReading{Tree: TreeQuiet}
	stopped := runner.Row{ID: "aaaaaaaa", SessionID: sessA, State: "stopped"}
	wantDied(t, "stopped", r.pass(stopped), ClassStoppedOnPurpose, ReasonStoppedKilled)
	r.appendTo(r.daemon, `[2026-12-12T03:51:28.756Z] [bg] bg claimed-spare aaaaaaaa (shell)`)
	wantDied(t, "resuming", r.pass(deadRow), ClassCantTell, ReasonDaemonRunning)
	r.work()
	wantDied(t, "resumed", r.pass(busyPID(200)), ClassWorking, ReasonBusyLivePID)
	// Seen live again, so a death now is one.
	wantDied(t, "killed after the resume", r.pass(deadRow), ClassProcessDied, ReasonWorkingNoProcess)
}
