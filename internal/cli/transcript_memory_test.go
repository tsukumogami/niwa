package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// memoryFixture is a transcriptMemory that counts the times it opens a file,
// and a transcript for it to read. Each turn in it is one a person typed.
type memoryFixture struct {
	m     *transcriptMemory
	opens int
	path  string
}

func newMemoryFixture(t *testing.T, turns ...time.Time) *memoryFixture {
	t.Helper()
	f := &memoryFixture{m: newTranscriptMemory(), path: filepath.Join(t.TempDir(), "s.jsonl")}
	f.m.scanFile = func(path string, maxBytes int64) (activity.Result, error) {
		f.opens++
		return activity.Scan(path, maxBytes)
	}
	writeTestFile(t, f.path, typedTurns(turns...))
	return f
}

func typedTurns(at ...time.Time) string {
	body := ""
	for _, a := range at {
		body += transcriptTurn(a.Format(time.RFC3339Nano), "human", "x")
	}
	return body
}

// expect scans once and checks the time of the last turn read, and whether
// the scan opened the file.
func (f *memoryFixture) expect(t *testing.T, last time.Time, opened bool) {
	t.Helper()
	before := f.opens
	res, err := f.m.scan(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(res.Turns); n == 0 || !res.Turns[n-1].At.Equal(last) {
		t.Errorf("turns = %+v, want the last at %v", res.Turns, last)
	}
	if got := f.opens > before; got != opened {
		t.Errorf("opened the file = %v, want %v", got, opened)
	}
}

// expectFailure scans once and checks that the read failed.
func (f *memoryFixture) expectFailure(t *testing.T) {
	t.Helper()
	if res, err := f.m.scan(f.path); err == nil {
		t.Fatalf("the read gave %+v, want it to fail", res)
	}
}

func modTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func setModTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// An unchanged transcript is opened once; one that grew, was replaced or had
// its time changed is read again, and then kept as it is now.
func TestTranscriptMemoryReadsAChangedFileAgain(t *testing.T) {
	old := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	newer := old.Add(time.Hour)
	for name, change := range map[string]func(t *testing.T, path string){
		"it grew": func(t *testing.T, path string) {
			appendFile(t, path, typedTurns(newer))
			setModTime(t, path, modTime(t, path).Add(time.Second))
		},
		"it grew and its time was set back": func(t *testing.T, path string) {
			was := modTime(t, path)
			appendFile(t, path, typedTurns(newer))
			setModTime(t, path, was)
		},
		"another file of the same size and time took its place": func(t *testing.T, path string) {
			was := modTime(t, path)
			other := path + ".new"
			writeTestFile(t, other, typedTurns(newer))
			setModTime(t, other, was)
			if err := os.Rename(other, path); err != nil {
				t.Fatal(err)
			}
		},
		"it was rewritten at the same size": func(t *testing.T, path string) {
			was := modTime(t, path)
			writeTestFile(t, path, typedTurns(newer))
			setModTime(t, path, was.Add(time.Second))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryFixture(t, old)
			f.expect(t, old, true)
			f.expect(t, old, false)
			f.m.endPass()
			f.expect(t, old, false)
			change(t, f.path)
			f.expect(t, newer, true)
			f.expect(t, newer, false)
		})
	}
}

// A read that fails is a failure each time, whatever was kept before it, and
// the pass after it that can read the file reads it again.
func TestTranscriptMemoryKeepsNoFailedRead(t *testing.T) {
	at := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ breakIt, mend func(path string) error }{
		"it went away": {
			func(path string) error { return os.Rename(path, path+".away") },
			func(path string) error { return os.Rename(path+".away", path) },
		},
		"it can't be opened": {
			func(path string) error { return os.Chmod(path, 0) },
			func(path string) error { return os.Chmod(path, 0o600) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "it can't be opened" && os.Geteuid() == 0 {
				t.Skip("root opens a file whatever its mode")
			}
			f := newMemoryFixture(t, at)
			f.expect(t, at, true)
			if err := tc.breakIt(f.path); err != nil {
				t.Fatal(err)
			}
			f.expectFailure(t)
			f.expectFailure(t)
			f.m.endPass()
			if err := tc.mend(f.path); err != nil {
				t.Fatal(err)
			}
			f.expect(t, at, true)
			f.expect(t, at, false)
		})
	}
}

// A file that changes while it's read isn't kept: the result is of neither
// the file before nor the one after.
func TestTranscriptMemoryKeepsNoReadOfAChangingFile(t *testing.T) {
	old := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	f := newMemoryFixture(t, old)
	scan := f.m.scanFile
	f.m.scanFile = func(path string, maxBytes int64) (activity.Result, error) {
		res, err := scan(path, maxBytes)
		if f.opens == 1 {
			appendFile(t, path, typedTurns(old.Add(time.Hour)))
		}
		return res, err
	}
	f.expect(t, old, true)
	f.expect(t, old.Add(time.Hour), true)
	f.expect(t, old.Add(time.Hour), false)
}

// With no size, time or identity to compare by, a read is used and not kept.
func TestTranscriptMemoryKeepsNothingItCantStat(t *testing.T) {
	f := newMemoryFixture(t, time.Now())
	f.path = filepath.Join(t.TempDir(), "none.jsonl")
	f.m.scanFile = func(string, int64) (activity.Result, error) {
		f.opens++
		return activity.Result{Whole: true}, nil
	}
	for n := 1; n <= 2; n++ {
		if res, err := f.m.scan(f.path); err != nil || !res.Whole {
			t.Fatalf("scan %d = %+v, %v", n, res, err)
		}
		if f.opens != n {
			t.Errorf("after %d scans the file was read %d times", n, f.opens)
		}
	}
	if len(f.m.kept) != 0 {
		t.Errorf("kept %d results, want none", len(f.m.kept))
	}
}

// A result no scan asked for in a whole pass goes away.
func TestTranscriptMemoryDropsWhatAPassDidntAskFor(t *testing.T) {
	f := newMemoryFixture(t, time.Now())
	f.expectKept(t, 0)
	if _, err := f.m.scan(f.path); err != nil {
		t.Fatal(err)
	}
	f.m.endPass()
	f.expectKept(t, 1)
	f.m.endPass()
	f.expectKept(t, 0)
}

func (f *memoryFixture) expectKept(t *testing.T, want int) {
	t.Helper()
	if got := len(f.m.kept); got != want {
		t.Errorf("kept %d results, want %d", got, want)
	}
}

// An unchanged transcript that every pass asks for is read once, however many
// passes there are: serving a kept result counts as asking for it.
func TestTranscriptMemoryKeepsWhatEveryPassAsksFor(t *testing.T) {
	at := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	f := newMemoryFixture(t, at)
	f.expect(t, at, true)
	for pass := 2; pass <= 4; pass++ {
		f.m.endPass()
		f.expect(t, at, false)
	}
}

// A kept result is judged at the pass's own time. The first dated line of the
// part read is 10 minutes old at first, so a person's turn before it, or an
// unattributed one, could still count; 40 minutes later none can, though the
// file wasn't read again. It was rewritten unseen with newer lines, which a
// fresh read would show. The ledger holds an outside resume, without which no
// turn could be unattributed however far back the read reached.
func TestObserverJudgesAKeptReadAtThePassTime(t *testing.T) {
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	now := time.Now().UTC().Truncate(time.Second)
	later := now.Add(40 * time.Minute)
	long := func(at time.Time) string { return fillerAt(int(activity.MaxRead)+1000, at) }
	path := f.writeTranscript(t, long(now.Add(-10*time.Minute)))
	f.appendLedger(t, workspace.LedgerKindOutsideResume, now.Add(-3*time.Hour))
	m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)

	first := cfg.BringBackFacts(m, now)
	if got := first.LastPersonActivity; got.OK {
		t.Fatalf("activity at first = %+v, want it unreadable", got)
	}
	if got := first.LastUnattributedActivity; got.OK {
		t.Fatalf("unattributed activity at first = %+v, want it unreadable", got)
	}

	was, body := modTime(t, path), long(later.Add(-10*time.Minute))
	if len(body) != len(long(now.Add(-10*time.Minute))) {
		t.Fatal("the rewritten transcript has another size")
	}
	f.writeTranscript(t, body)
	setModTime(t, path, was)
	cfg.PassEnd()
	kept, fresh := cfg.BringBackFacts(m, later), observerBringBackFacts(nil)(m, later)
	if got := kept.LastPersonActivity; !got.OK || !got.Value.IsZero() {
		t.Errorf("activity 40 minutes later = %+v, want none", got)
	}
	if got := kept.LastUnattributedActivity; !got.OK || !got.Value.IsZero() {
		t.Errorf("unattributed activity 40 minutes later = %+v, want none", got)
	}
	if got := fresh.LastPersonActivity; got.OK {
		t.Errorf("activity read afresh = %+v, want it unreadable", got)
	}
	if got := fresh.LastUnattributedActivity; got.OK {
		t.Errorf("unattributed activity read afresh = %+v, want it unreadable", got)
	}
}

// Whether a niwa stop still stands is judged at the pass's own time too. A
// turn typed after the stop is dated 30 minutes ahead at first, which can't
// count yet and leaves the stop unknown; 40 minutes later it releases the
// stop, though the file wasn't read again. It was rewritten unseen with a turn
// dated ahead of the later pass, which a fresh read would show.
func TestObserverJudgesAKeptStopAtThePassTime(t *testing.T) {
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	now := time.Now().UTC().Truncate(time.Second)
	later, opening := now.Add(40*time.Minute), now.Add(-3*time.Hour)
	path := f.writeTranscript(t, typedTurns(opening, now.Add(30*time.Minute)))
	if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: modeTestSession, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)

	if got := cfg.StopFacts(m, now).StopNote.Kind; got != observe.NoteReleaseUnknown {
		t.Fatalf("stop note at first = %v, want %v", got, observe.NoteReleaseUnknown)
	}

	was, body := modTime(t, path), typedTurns(opening, later.Add(30*time.Minute))
	if len(body) != len(typedTurns(opening, now.Add(30*time.Minute))) {
		t.Fatal("the rewritten transcript has another size")
	}
	f.writeTranscript(t, body)
	setModTime(t, path, was)
	cfg.PassEnd()
	if got := cfg.StopFacts(m, later).StopNote.Kind; got != observe.NoteNone {
		t.Errorf("stop note 40 minutes later = %v, want %v", got, observe.NoteNone)
	}
	if got := observerStopFacts(enginebase.HomeDir(), nil)(m, later).StopNote.Kind; got != observe.NoteReleaseUnknown {
		t.Errorf("stop note read afresh = %v, want %v", got, observe.NoteReleaseUnknown)
	}
}

// Only what the observer records about a stopped session reads through the
// memory. The transcript here is rewritten in place at its old size and time,
// which a kept read can't see and a fresh one does, so each fact shows which
// of the two it rests on. A dialog's activity and its standing stop are always
// fresh, and a kept result goes once a whole pass didn't ask for it.
func TestObserverKeepsTranscriptReadsForStoppedSessionsOnly(t *testing.T) {
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	now := time.Now().UTC().Truncate(time.Second)
	opening, before, noted, after := now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour), now.Add(-time.Minute)
	path := f.writeTranscript(t, typedTurns(opening, before))
	if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: modeTestSession, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: noted}); err != nil {
		t.Fatal(err)
	}
	m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)

	recorded := func(when string, turn time.Time, note observe.NoteKind) {
		t.Helper()
		if got := cfg.BringBackFacts(m, now).LastPersonActivity; !got.OK || !got.Value.Equal(turn) {
			t.Errorf("%s: recorded activity = %+v, want %v", when, got, turn)
		}
		if got := cfg.StopFacts(m, now).StopNote.Kind; got != note {
			t.Errorf("%s: recorded stop note = %v, want %v", when, got, note)
		}
	}
	dialog := func(when string, turn time.Time, stands bool) {
		t.Helper()
		for which, facts := range map[string]observe.SessionFacts{"in the pass": cfg.Facts(m, now), "before the act": observeFactsNow(m)} {
			if got := facts.LastPersonActivity; !got.OK || !got.Value.Equal(turn) {
				t.Errorf("%s: a dialog's activity %s = %+v, want %v", when, which, got, turn)
			}
		}
		if got := cfg.StopStanding(m, now); (got != "") != stands {
			t.Errorf("%s: a dialog's standing stop = %q, want one %v", when, got, stands)
		}
	}

	recorded("at first", before, observe.NoteStanding)
	dialog("at first", before, true)

	was, body := modTime(t, path), typedTurns(opening, after)
	if len(body) != len(typedTurns(opening, before)) {
		t.Fatal("the rewritten transcript has another size")
	}
	f.writeTranscript(t, body)
	setModTime(t, path, was)
	recorded("rewritten unseen", before, observe.NoteStanding)
	dialog("rewritten unseen", after, false)

	cfg.PassEnd()
	recorded("in the next pass", before, observe.NoteStanding)
	cfg.PassEnd()
	cfg.PassEnd() // a pass that listed the session as running, or not at all
	recorded("after a pass without it", after, observe.NoteNone)
}
