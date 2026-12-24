package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestObserverStopNote reads every kind of stop note. Whether a niwa stop
// stands is the shared check's answer (TestStopStanding); what is added here
// is a retask's own note, until any turn comes after it.
func TestObserverStopNote(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	note := now.Add(-time.Hour)
	before, after := note.Add(-time.Minute), note.Add(time.Minute)
	retask := func(byObserver, unknown bool) observe.NoteFact {
		return observe.NoteFact{Kind: observe.NoteRetask, WrittenAt: note, ByObserver: byObserver, TurnUnknown: unknown}
	}
	unlabelled := func(at time.Time) string {
		return tLine(map[string]any{"type": "user", "timestamp": at, "message": map[string]any{"content": "hi"}}) + "\n"
	}
	remove := func(t *testing.T, s stopNoteSession) {
		if err := os.Remove(s.transcript); err != nil {
			t.Fatal(err)
		}
	}
	none := observe.NoteFact{Kind: observe.NoteNone}
	for _, tc := range []struct {
		name  string
		by    string
		lines string
		setup func(t *testing.T, s stopNoteSession)
		want  observe.NoteFact
	}{
		{"a niwa stop", workspace.StopNoteByNiwaStop, "", nil, observe.NoteFact{Kind: observe.NoteStanding}},
		{"a niwa stop, then a scheduled wake-up's turn", workspace.StopNoteByNiwaStop, labelledTurn(after, "task_notification"), nil, observe.NoteFact{Kind: observe.NoteStanding}},
		{"a niwa stop, then a turn with no label", workspace.StopNoteByNiwaStop, unlabelled(after), nil, observe.NoteFact{Kind: observe.NoteReleaseUnknown}},
		{"a niwa stop, then a person's turn", workspace.StopNoteByNiwaStop, labelledTurn(after, "human"), nil, none},
		{"a note that names nobody", "", "", nil, none},
		{"a retask's note", retaskCallerCLI, "", nil, retask(false, false)},
		{"the wake pass's note", retaskCallerWake, "", nil, retask(false, false)},
		{"the observer's note", workspace.LedgerKindObserve, "", nil, retask(true, false)},
		{"a retask's note, then its turn", retaskCallerCLI, labelledTurn(after, "human"), nil, none},
		{"a retask's note, then a task notification", retaskCallerCLI, labelledTurn(after, "task_notification"), nil, none},
		{"a retask's note, the transcript gone", retaskCallerCLI, "", remove, retask(false, true)},
		{"the observer's note, the transcript gone", workspace.LedgerKindObserve, "", remove, retask(true, true)},
		{"a note that can't be read", workspace.StopNoteByNiwaStop, "", func(t *testing.T, s stopNoteSession) {
			writeTestFile(t, filepath.Join(workspace.StopNoteDir(s.root), stopNoteSID+".json"), "{")
		}, observe.NoteFact{Kind: observe.NoteUnreadable}},
		{"no note", "", "", func(t *testing.T, s stopNoteSession) {
			if err := workspace.RemoveStopNote(s.root, stopNoteSID); err != nil {
				t.Fatal(err)
			}
		}, none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.turns(t, before)
			appendFile(t, s.transcript, tc.lines)
			s.note(t, tc.by, note)
			if tc.setup != nil {
				tc.setup(t, s)
			}
			got := observerStopNote(s.snapshot().View, now)
			got.WrittenAt = got.WrittenAt.UTC()
			if got != tc.want {
				t.Errorf("observerStopNote = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestAStopDuringTheRetaskCheckIsNotMissed lands a niwa stop, or a note that
// can't be read, after a retask's note was found to count and before the
// check for a standing stop. The later one wins: a live session stalled on
// its limit is decided on its error line when all it has is a retask's note.
func TestAStopDuringTheRetaskCheckIsNotMissed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	for _, tc := range []struct {
		name string
		land func(t *testing.T, s stopNoteSession)
		want observe.NoteKind
	}{
		{"nothing lands", func(*testing.T, stopNoteSession) {}, observe.NoteRetask},
		{"a niwa stop", func(t *testing.T, s stopNoteSession) {
			s.note(t, workspace.StopNoteByNiwaStop, now)
		}, observe.NoteStanding},
		{"a note that can't be read", func(t *testing.T, s stopNoteSession) {
			writeTestFile(t, filepath.Join(workspace.StopNoteDir(s.root), stopNoteSID+".json"), "{")
		}, observe.NoteUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.turns(t, at.Add(-time.Minute))
			s.note(t, retaskCallerCLI, at)
			v := s.snapshot().View
			retask := retaskNote(v)
			if retask.fact.Kind != observe.NoteRetask {
				t.Fatalf("retaskNote = %+v, want a retask's note", retask)
			}
			tc.land(t, s)
			if got := retask.settle(v, now).Kind; got != tc.want {
				t.Errorf("the note reads %v, want %v", got, tc.want)
			}
		})
	}
}

// TestANoteThatChangesBetweenItsTwoReadsIsUnreadable starts from each thing the
// first read can find and lands each change before the second. Unless the
// second finds a niwa stop that stands, or finds just what the first did, the
// note is unreadable: never no stop, and never the first read's retask.
func TestANoteThatChangesBetweenItsTwoReadsIsUnreadable(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	type state func(t *testing.T, s stopNoteSession)
	wrote := func(by string, at time.Time) state {
		return func(t *testing.T, s stopNoteSession) { s.note(t, by, at) }
	}
	var (
		nothing state = func(*testing.T, stopNoteSession) {}
		gone    state = func(t *testing.T, s stopNoteSession) {
			if err := workspace.RemoveStopNote(s.root, stopNoteSID); err != nil {
				t.Fatal(err)
			}
		}
		broken state = func(t *testing.T, s stopNoteSession) {
			s.note(t, retaskCallerCLI, at)
			writeTestFile(t, filepath.Join(workspace.StopNoteDir(s.root), stopNoteSID+".json"), "{")
		}
		aRetask  = wrote(retaskCallerCLI, at)
		aRelease = func(t *testing.T, s stopNoteSession) {
			s.note(t, workspace.StopNoteByNiwaStop, at)
			appendFile(t, s.transcript, labelledTurn(at.Add(time.Minute), "human"))
		}
		aStop = wrote(workspace.StopNoteByNiwaStop, now)
	)
	for _, tc := range []struct {
		name          string
		before, after state
		want          observe.NoteKind
	}{
		{"no note, and still none", nothing, nothing, observe.NoteNone},
		{"no note, then a retask's", nothing, aRetask, observe.NoteUnreadable},
		{"no note, then one that names nobody", nothing, wrote("", at), observe.NoteUnreadable},
		{"no note, then a niwa stop", nothing, aStop, observe.NoteStanding},
		{"a retask's, then a later retask's", aRetask, wrote(retaskCallerCLI, now), observe.NoteUnreadable},
		{"a retask's, then another caller's", aRetask, wrote(retaskCallerWake, at), observe.NoteUnreadable},
		{"a retask's, then none", aRetask, gone, observe.NoteUnreadable},
		{"a retask's, then a niwa stop", aRetask, aStop, observe.NoteStanding},
		{"a released niwa stop, unchanged", aRelease, nothing, observe.NoteNone},
		{"a released niwa stop, then none", aRelease, gone, observe.NoteUnreadable},
		{"a released niwa stop, then a new one", aRelease, aStop, observe.NoteStanding},
		{"unreadable, and still so", broken, nothing, observe.NoteUnreadable},
		{"unreadable, then none", broken, gone, observe.NoteUnreadable},
		{"unreadable, then a retask's", broken, aRetask, observe.NoteUnreadable},
		{"unreadable, then a niwa stop", broken, aStop, observe.NoteStanding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.turns(t, at.Add(-time.Minute))
			tc.before(t, s)
			v := s.snapshot().View
			first := retaskNote(v)
			tc.after(t, s)
			if got := first.settle(v, now).Kind; got != tc.want {
				t.Errorf("the note reads %v, want %v", got, tc.want)
			}
		})
	}
}

// TestObserverStopFactsFollowANewID finds the note of a session Claude Code
// runs under another id than the marker names, and the turns it had there.
func TestObserverStopFactsFollowANewID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	at := time.Now().UTC().Add(-time.Minute)
	p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
	writeTestFile(t, p, labelledTurn(at.Add(-time.Hour), "human"))
	facts := observerStopFacts(rf.home, nil)
	for by, want := range map[string]observe.NoteKind{workspace.StopNoteByNiwaStop: observe.NoteStanding, retaskCallerCLI: observe.NoteRetask} {
		rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: by, WrittenAt: at})
		if got := facts(unstickMarker(rf), time.Now()).StopNote.Kind; got != want {
			t.Errorf("a note by %s: %v, want %v", by, got, want)
		}
	}
	appendFile(t, p, labelledTurn(at.Add(time.Second), "human"))
	if got := facts(unstickMarker(rf), time.Now()).StopNote.Kind; got != observe.NoteNone {
		t.Errorf("after a turn under the new id: %v, want none", got)
	}
}

// TestObserverOverReadsARetiredUnit reads a unit niwa retire marked and kept
// as over, one whose mark was broken as unreadable and one with none as not
// over, and leaves the mark and its ledger as they were each time.
func TestObserverOverReadsARetiredUnit(t *testing.T) {
	f := newRetireFixture(t, false)
	m := observe.Marker{WorkspaceRoot: f.root, Instance: f.inst}
	if got := observerOver(m, time.Now()); got != observe.OverNo {
		t.Errorf("before niwa retire: %v, want not over", got)
	}
	if _, _, err := f.run(t, "test-ws-pass"); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(f.inst, ".niwa", removal.MarkName)
	vouched, err := os.ReadFile(mark)
	if err != nil {
		t.Fatal(err)
	}
	if got := observerOver(m, time.Now()); got != observe.OverYes {
		t.Errorf("after niwa retire: %v, want over", got)
	}
	if after, err := os.ReadFile(mark); err != nil || string(after) != string(vouched) || f.mark().Kind != removal.MarkValid {
		t.Errorf("the mark or its ledger changed (%v)", err)
	}
	// A ledger from an earlier instance of the same name vouches for nothing.
	// A removal pass deletes it; the observer leaves it where it is.
	ledger := hostdir.LedgerPath(f.home, f.root, filepath.Base(f.inst))
	own, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	var l removal.Ledger
	if err := json.Unmarshal(own, &l); err != nil {
		t.Fatal(err)
	}
	l.InstanceCreated = l.InstanceCreated.Add(-time.Hour)
	stale, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, ledger, string(stale))
	if got := observerOver(m, time.Now()); got != observe.OverNo {
		t.Errorf("with an earlier instance's ledger: %v, want not over", got)
	}
	if after, err := os.ReadFile(ledger); err != nil || string(after) != string(stale) {
		t.Errorf("the observer changed or removed an earlier instance's ledger (%v)", err)
	}
	writeTestFile(t, ledger, string(own))

	writeTestFile(t, mark, "{")
	if got := observerOver(m, time.Now()); got != observe.OverUnreadable {
		t.Errorf("with a broken mark: %v, want unreadable", got)
	}
}

// TestObserverWakeRecord reads the wake pass's record for a session: none, one
// whose wake is still owed, one settled and one that can't be read.
func TestObserverWakeRecord(t *testing.T) {
	home := t.TempDir()
	if got := observerWakeRecord(home, stopNoteSID); got != (observe.WakeFact{Known: true}) {
		t.Errorf("no record: %+v", got)
	}
	p, err := wake.RecordPath(home, stopNoteSID)
	if err != nil {
		t.Fatal(err)
	}
	settled := time.Now().UTC()
	for _, tc := range []struct {
		settledAt *time.Time
		want      observe.WakeFact
	}{
		{nil, observe.WakeFact{Known: true, Found: true, State: wake.StateHeld, Reason: wakeReasonStoppedOnPurpose}},
		{&settled, observe.WakeFact{Known: true, Found: true, Settled: true, State: wake.StateHeld, Reason: wakeReasonStoppedOnPurpose}},
	} {
		r := wake.Record{SessionID: stopNoteSID, Instance: "/ws/inst-1", WaitID: "w-1", State: wake.StateHeld, Reason: wakeReasonStoppedOnPurpose, SettledAt: tc.settledAt}
		if err := wake.WriteRecord(home, wake.HeldInstanceLock(r.Instance), r); err != nil {
			t.Fatal(err)
		}
		if got := observerWakeRecord(home, stopNoteSID); got != tc.want {
			t.Errorf("a record: %+v, want %+v", got, tc.want)
		}
	}
	writeTestFile(t, p, "{")
	if got := observerWakeRecord(home, stopNoteSID); got != (observe.WakeFact{}) {
		t.Errorf("a record that can't be read: %+v", got)
	}
}

// TestTheObserverIsGivenTheStopFacts runs the watcher with the reads the
// bring-back decision needs, and with no reader of who holds a session and so
// nothing that could ever be decided would-act.
func TestTheObserverIsGivenTheStopFacts(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	standingNote(t, rf)
	cfg := observerConfig(rf.home, "", io.Discard)
	if cfg.StopFacts == nil {
		t.Fatal("the watcher reads no stop facts")
	}
	got := cfg.StopFacts(unstickMarker(rf), time.Now())
	if want := (observe.StopFacts{StopNote: observe.NoteFact{Kind: observe.NoteStanding}, Over: observe.OverNo, WakeRecord: observe.WakeFact{Known: true}}); got != want {
		t.Errorf("StopFacts = %+v, want %+v", got, want)
	}
	if cfg.Holder != nil {
		t.Error("the watcher has a holder read, which nothing here covers")
	}
}
