package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// The classes and reasons an older watcher gave a session niwa didn't
// dispatch. The watcher no longer writes them, but a record may still hold
// lines with them, and every reader has to take those lines.
const (
	oldClassWaiting     Class = "waiting on a person"
	oldClassNotWaiting  Class = "not waiting on a person"
	oldReasonPrompt           = "permission-prompt"
	oldReasonNotWaiting       = "not-waiting"
)

func sline(session, t string, class Class, reason string, watched bool) recordLine {
	ts, _ := time.Parse(time.RFC3339, t)
	return recordLine{session: &SessionLine{T: ts, Kind: kindSession, Session: session, Class: class, Reason: reason, Watched: watched}}
}

func TestStopsCountEachLeavingOfWorking(t *testing.T) {
	lines := []recordLine{
		sline(sessA, "2026-12-01T10:00:00Z", ClassWorking, ReasonBusyLivePID, true),
		sline(sessA, "2026-12-01T10:02:00Z", ClassTurnEndedIdle, "r", true),                // stop 1
		sline(sessA, "2026-12-01T10:04:00Z", ClassPermissionPrompt, "r", true),             // same stop
		sline(sessA, "2026-12-01T10:06:00Z", ClassCantTell, ReasonListingUnreadable, true), // skipped
		sline(sessA, "2026-12-01T10:08:00Z", ClassWorking, ReasonBusyLivePID, true),
		sline(sessA, "2026-12-01T10:10:00Z", ClassCantTell, ReasonListingUnreadable, true), // skipped
		sline(sessA, "2026-12-01T10:12:00Z", ClassWorking, ReasonBusyLivePID, true),        // carries on working
		sline(sessA, "2026-12-01T10:14:00Z", ClassCantTell, ReasonNoLiveProcess, true),     // stop 2, can't tell
		sline(sessB, "2026-12-01T10:00:00Z", ClassFinished, "r", true),                     // first line not working: stop 3
		sline(sessC, "2026-12-01T10:00:00Z", oldClassWaiting, oldReasonPrompt, false),
		sline(sessC, "2026-12-01T10:02:00Z", oldClassNotWaiting, oldReasonNotWaiting, false),
	}
	got := stopsOf(lines)
	want := []struct {
		session string
		t       string
		class   Class
	}{
		{sessA, "2026-12-01T10:02:00Z", ClassTurnEndedIdle},
		{sessA, "2026-12-01T10:14:00Z", ClassCantTell},
		{sessB, "2026-12-01T10:00:00Z", ClassFinished},
	}
	if len(got) != len(want) {
		t.Fatalf("stops = %+v", got)
	}
	for i, w := range want {
		if got[i].Session != w.session || got[i].T.Format(time.RFC3339) != w.t || got[i].Class != w.class {
			t.Errorf("stop %d = %+v, want %+v", i, got[i], w)
		}
	}
}

// stopsN is n stops of distinct sessions, cantTell of them can't tell.
func stopsN(n, cantTell int) []Stop {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	out := make([]Stop, n)
	for i := range out {
		class := ClassFinished
		if i < cantTell {
			class = ClassCantTell
		}
		out[i] = Stop{Session: sessionN(i), T: base.Add(time.Duration(i) * time.Second), Class: class}
	}
	return out
}

func sessionN(i int) string {
	return fmt.Sprintf("%08x-0000-4000-8000-000000000000", i)
}

func correctionsFor(stops []Stop, n int) []CorrectionLine {
	var out []CorrectionLine
	for _, s := range stops[:n] {
		out = append(out, CorrectionLine{Kind: kindCorrection, Session: s.Session, At: s.T, Recorded: s.Class, Class: ClassTurnEndedIdle})
	}
	return out
}

func conditionHolds(t *testing.T, s Summary, name string) bool {
	t.Helper()
	for _, c := range s.Conditions {
		if c.Name == name {
			return c.Pass
		}
	}
	t.Fatalf("no condition %q", name)
	return false
}

// TestSummaryConditionsAtTheirBoundaries builds records on each side of each
// of the four conditions.
func TestSummaryConditionsAtTheirBoundaries(t *testing.T) {
	if s := summarize(stopsN(199, 0), nil, nil); conditionHolds(t, s, condStops) || s.Pass {
		t.Fatal("199 stops passed")
	}
	if s := summarize(stopsN(200, 0), nil, nil); !conditionHolds(t, s, condStops) || !s.Pass {
		t.Fatalf("200 stops failed: %+v", s.Conditions)
	}

	stops := stopsN(200, 0)
	if s := summarize(stops, correctionsFor(stops, 1), nil); !conditionHolds(t, s, condCorrected) || s.Corrected != 1 {
		t.Fatal("1 in 200 corrected failed")
	}
	if s := summarize(stops, correctionsFor(stops, 2), nil); conditionHolds(t, s, condCorrected) || s.Pass {
		t.Fatal("2 in 200 corrected passed")
	}
	// Two corrections of one stop count it once; a correction naming no stop
	// counts nothing.
	twice := append(correctionsFor(stops, 1), correctionsFor(stops, 1)...)
	twice = append(twice, CorrectionLine{Kind: kindCorrection, Session: sessB, At: time.Now(), Class: ClassTurnEndedIdle})
	if s := summarize(stops, twice, nil); s.Corrected != 1 {
		t.Fatalf("corrected = %d", s.Corrected)
	}

	if s := summarize(stopsN(200, 40), nil, nil); !conditionHolds(t, s, condCantTell) || s.CantTell != 40 {
		t.Fatal("40 in 200 can't tell failed")
	}
	if s := summarize(stopsN(200, 41), nil, nil); conditionHolds(t, s, condCantTell) || s.Pass {
		t.Fatal("41 in 200 can't tell passed")
	}

	right := []PlantedLine{{Kind: kindPlanted, Session: stops[0].Session, Class: ClassFinished}}
	if s := summarize(stops, nil, right); !conditionHolds(t, s, condPlanted) || !s.Planted[0].Right {
		t.Fatal("a planted case classed as planted failed")
	}
	wrong := []PlantedLine{{Kind: kindPlanted, Session: stops[0].Session, Class: ClassUsageLimit}}
	if s := summarize(stops, nil, wrong); conditionHolds(t, s, condPlanted) || s.Pass || s.Planted[0].Got != ClassFinished {
		t.Fatal("a planted case classed otherwise passed")
	}
	// A case with no stop recorded (its stop hasn't happened, its id is
	// mistyped, or niwa didn't dispatch it) is not judged, and never passes.
	waiting := []PlantedLine{{Kind: kindPlanted, Session: sessC, Class: ClassFinished}}
	if s := summarize(stops, nil, waiting); conditionHolds(t, s, condPlanted) || s.Pass || s.Planted[0].Got != "" || s.Planted[0].Judged || s.Planted[0].Right {
		t.Fatalf("a planted case with no stop passed the condition: %+v", s.Planted)
	}
	// One case not judged fails the condition beside one that is right.
	mixed := append(append([]PlantedLine{}, right...), waiting...)
	if s := summarize(stops, nil, mixed); conditionHolds(t, s, condPlanted) || len(s.Planted) != 2 || !s.Planted[0].Right || s.Planted[1].Judged {
		t.Fatalf("a case not judged beside a right one passed: %+v", s.Planted)
	}
}

// TestPlantedCaseOnAnUndispatchedSessionIsNotJudged plants a case on a
// session niwa didn't dispatch, whose lines an older watcher left in the
// record: stopsOf counts none of its stops, so the case is never judged and
// the condition fails.
func TestPlantedCaseOnAnUndispatchedSessionIsNotJudged(t *testing.T) {
	lines := []recordLine{
		{session: &SessionLine{T: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), Session: sessC, Watched: false, Class: oldClassWaiting}},
		{session: &SessionLine{T: time.Date(2026, 12, 3, 10, 2, 0, 0, time.UTC), Session: sessC, Watched: false, Class: oldClassNotWaiting}},
	}
	s := summarize(stopsOf(lines), nil, []PlantedLine{{Kind: kindPlanted, Session: sessC, Class: ClassFinished}})
	if s.Stops != 0 || conditionHolds(t, s, condPlanted) || s.Planted[0].Judged {
		t.Fatalf("a case on an undispatched session was judged or passed: %+v", s)
	}
}

// writeStops records three dispatched stops through a watcher, so the
// commands below work on a real record.
func writeStops(t *testing.T) (string, []Stop) {
	t.Helper()
	home := testHome(t, sessA, sessB)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)})
	// Unchanged transcripts: the working pass records A's size, so its
	// prompt on the next pass is read as real.
	plantTranscript(t, w, map[string]string{sessA: transcriptWithCall, sessB: transcriptWithCall})
	ctx := context.Background()
	for _, l := range []runner.Listing{
		{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}},
		{Rows: []runner.Row{waitingRowFor(sessA, "permission prompt"), busy(sessB, "bbbbbbbb")}},
		{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), waitingRowFor(sessB, "input needed")}},
		{Rows: []runner.Row{waitingRowFor(sessA, "input needed"), waitingRowFor(sessB, "input needed")}},
	} {
		r.set(l, nil)
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return home, readStops(t, home)
}

func TestCorrectAppendsOneLineForARecordedStop(t *testing.T) {
	home, stops := writeStops(t)
	if len(stops) != 3 {
		t.Fatalf("stops = %+v", stops)
	}
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	const note = "the prompt was an AskUserQuestion"
	line, err := Correct(home, "aaaa", stops[0].T, ClassQuestionDialog, note, now)
	if err != nil {
		t.Fatal(err)
	}
	if line.Session != sessA || !line.At.Equal(stops[0].T) || line.Recorded != ClassPermissionPrompt || line.Class != ClassQuestionDialog || line.Note != note {
		t.Fatalf("line = %+v", line)
	}
	data, err := os.ReadFile(correctionsPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if read, err := readCorrections(home); err != nil || len(read) != 1 || read[0].Note != note {
		t.Fatalf("corrections read back = %+v, %v", read, err)
	}
	if n := strings.Count(string(data), "\n"); n != 1 {
		t.Fatalf("corrections file holds %d lines", n)
	}
	if info, _ := os.Stat(correctionsPath(home)); info.Mode().Perm() != 0o600 {
		t.Fatalf("corrections file mode %v", info.Mode().Perm())
	}
	s, err := ReadSummary(home)
	if err != nil || s.Stops != 3 || s.Corrected != 1 {
		t.Fatalf("summary = %+v, %v", s, err)
	}

	before := string(data)
	for name, try := range map[string]func() error{
		"a time that starts no stop": func() error {
			_, err := Correct(home, sessA, stops[0].T.Add(time.Second), ClassTurnEndedIdle, "", now)
			return err
		},
		"a working line's time": func() error {
			_, err := Correct(home, sessA, time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC), ClassTurnEndedIdle, "", now)
			return err
		},
		"another session's stop": func() error {
			_, err := Correct(home, sessB, stops[0].T, ClassTurnEndedIdle, "", now)
			return err
		},
		"an unknown class": func() error {
			_, err := Correct(home, sessA, stops[0].T, "asleep", "", now)
			return err
		},
		"the class it has": func() error {
			_, err := Correct(home, sessA, stops[0].T, ClassPermissionPrompt, "", now)
			return err
		},
		"a note past the bound": func() error {
			_, err := Correct(home, sessA, stops[0].T, ClassTurnEndedIdle, strings.Repeat("x", MaxNoteBytes+1), now)
			return err
		},
		"a note that isn't UTF-8": func() error {
			_, err := Correct(home, sessA, stops[0].T, ClassTurnEndedIdle, "bad \xff byte", now)
			return err
		},
		"no session": func() error {
			_, err := Correct(home, "", stops[0].T, ClassTurnEndedIdle, "", now)
			return err
		},
	} {
		if err := try(); err == nil {
			t.Errorf("%s: corrected", name)
		}
	}
	if after, _ := os.ReadFile(correctionsPath(home)); string(after) != before {
		t.Fatal("a refused correction wrote a line")
	}
}

func TestPlantAppendsALineTheSummaryLists(t *testing.T) {
	home, _ := writeStops(t)
	now := time.Now()
	if _, err := Plant(home, sessB, ClassQuestionDialog, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Plant(home, sessC, ClassFinished, now); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		session string
		class   Class
	}{{sessA, "asleep"}, {sessA, oldClassWaiting}, {"../x", ClassFinished}, {"", ClassFinished}} {
		if _, err := Plant(home, bad.session, bad.class, now); err == nil {
			t.Errorf("planted %q as %q", bad.session, bad.class)
		}
	}
	s, err := ReadSummary(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Planted) != 2 || s.Planted[0].Session != sessB || s.Planted[0].Got != ClassQuestionDialog || !s.Planted[0].Right ||
		s.Planted[1].Session != sessC || s.Planted[1].Got != "" {
		t.Fatalf("planted = %+v", s.Planted)
	}

	var out bytes.Buffer
	if err := WriteSummary(&out, s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stops: 3", "no stop recorded yet", `should be "waiting on a question dialog", got "waiting on a question dialog"`, "fail at least 200 stops", "record: fail"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := WriteSummaryJSON(&out, s); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out.Bytes(), &m); err != nil || m["schema"] != summarySchema || m["stops"] != float64(3) || len(m["conditions"].([]any)) != 4 {
		t.Fatalf("summary JSON = %s (%v)", out.String(), err)
	}
}

func TestSideFilesRefuseWhatOthersCanReach(t *testing.T) {
	home, _ := writeStops(t)
	if _, err := Plant(home, sessB, ClassFinished, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plantedPath(home), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSummary(home); err == nil {
		t.Fatal("read a planted file others can read")
	}
	if _, err := Plant(home, sessB, ClassFinished, time.Now()); err == nil {
		t.Fatal("appended to a planted file others can read")
	}
	if err := os.Remove(plantedPath(home)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "x"), correctionsPath(home)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSummary(home); err == nil {
		t.Fatal("read a symlinked corrections file")
	}
	if s, err := ReadSummary(t.TempDir()); err != nil || s.Stops != 0 {
		t.Fatalf("no watcher yet: %+v, %v", s, err)
	}
}

// TestOnlyPeopleWriteSideFiles holds the watcher to never writing the
// corrections or planted file: a run of passes leaves neither, and in the
// package's own code only Correct, Plant and Retire reach the helper that
// appends to them, and only they and the readers name their paths.
func TestOnlyPeopleWriteSideFiles(t *testing.T) {
	home, _ := writeStops(t)
	for _, p := range []string{correctionsPath(home), plantedPath(home)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the watcher's passes made %s", p)
		}
	}
	allowed := map[string]map[string]bool{
		"appendSideLine":  {"Correct": true, "Plant": true, "Retire": true},
		"correctionsPath": {"Correct": true, "readCorrections": true},
		"plantedPath":     {"Plant": true, "Retire": true, "readPlanted": true},
		"correctionsFile": {"correctionsPath": true},
		"plantedFile":     {"plantedPath": true},
	}
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if callers, watched := allowed[id.Name]; watched && !callers[fn.Name.Name] {
					t.Errorf("%s: %s uses %s", fset.Position(id.Pos()), fn.Name.Name, id.Name)
				}
				return true
			})
		}
	}
}

// TestSummarySkipsRetiredCases holds a retired case out of the planted
// condition and lists it with its reason, while a case planted again after
// its retired line is scored again.
func TestSummarySkipsRetiredCases(t *testing.T) {
	stops := stopsN(200, 0)
	wrongCase := PlantedLine{Kind: kindPlanted, Session: stops[0].Session, Class: ClassProcessDied}
	retireLine := PlantedLine{Kind: kindRetired, Session: stops[0].Session, Reason: "planted before the fix"}
	rightCase := PlantedLine{Kind: kindPlanted, Session: stops[1].Session, Class: ClassFinished}

	if s := summarize(stops, nil, []PlantedLine{wrongCase, rightCase}); conditionHolds(t, s, condPlanted) || s.Pass {
		t.Fatal("a misclassed planted case passed before it was retired")
	}
	s := summarize(stops, nil, []PlantedLine{wrongCase, rightCase, retireLine})
	if !conditionHolds(t, s, condPlanted) || !s.Pass {
		t.Fatalf("a retired case still failed the planted condition: %+v", s)
	}
	if len(s.Planted) != 1 || s.Planted[0].Session != stops[1].Session || !s.Planted[0].Right {
		t.Fatalf("planted = %+v", s.Planted)
	}
	want := RetiredResult{Session: stops[0].Session, Want: ClassProcessDied, Got: ClassFinished, Reason: "planted before the fix"}
	if len(s.Retired) != 1 || s.Retired[0] != want {
		t.Fatalf("retired = %+v, want %+v", s.Retired, want)
	}

	// Planting the session again puts its case back under the condition.
	again := PlantedLine{Kind: kindPlanted, Session: stops[0].Session, Class: ClassProcessDied}
	if s := summarize(stops, nil, []PlantedLine{wrongCase, rightCase, retireLine, again}); conditionHolds(t, s, condPlanted) || len(s.Retired) != 0 || len(s.Planted) != 2 {
		t.Fatalf("a case planted after its retired line wasn't scored: %+v", s)
	}
	// A retired line for a session never planted names no case.
	stray := PlantedLine{Kind: kindRetired, Session: stops[2].Session, Reason: "r"}
	if s := summarize(stops, nil, []PlantedLine{stray, rightCase}); len(s.Retired) != 0 || len(s.Planted) != 1 || !conditionHolds(t, s, condPlanted) {
		t.Fatalf("a stray retired line made a case: %+v", s)
	}
	// With every case retired the condition holds, as it does with none.
	if s := summarize(stops, nil, []PlantedLine{wrongCase, retireLine}); !conditionHolds(t, s, condPlanted) || len(s.Planted) != 0 {
		t.Fatalf("only retired cases: %+v", s)
	}

	var out bytes.Buffer
	if err := WriteSummary(&out, s); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"retired cases, not scored:", stops[0].Session + `  planted as "process died", retired: "planted before the fix"`, "record: pass"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("summary lacks %q:\n%s", w, out.String())
		}
	}
	out.Reset()
	if err := WriteSummaryJSON(&out, summarize(stops, nil, nil)); err != nil || !strings.Contains(out.String(), `"retired":[]`) {
		t.Fatalf("a summary with no retired cases: %s, %v", out.String(), err)
	}
}

// TestPlantedLinesRoundTrip writes planted and retired lines through Plant
// and Retire and reads them back as written, in order; a line of either kind
// missing what it needs is dropped on read.
func TestPlantedLinesRoundTrip(t *testing.T) {
	home, _ := writeStops(t)
	now := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)
	p, err := Plant(home, sessA, ClassProcessDied, now)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Retire(home, sessA[:8], "its first stop was a real turn end", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if r.Session != sessA || r.Kind != kindRetired || r.Class != "" {
		t.Fatalf("retired line = %+v", r)
	}
	for _, bad := range []PlantedLine{
		{T: now, Kind: kindRetired, Session: sessB},
		{T: now, Kind: kindRetired, Session: "../x", Reason: "r"},
		{T: now, Kind: kindPlanted, Session: sessB},
		{T: now, Kind: "withdrawn", Session: sessB, Reason: "r"},
	} {
		if err := appendSideLine(home, plantedPath(home), bad); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readPlanted(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != p || got[1] != r {
		t.Fatalf("read back %+v, want %+v and %+v", got, p, r)
	}
	raw, _ := os.ReadFile(plantedPath(home))
	first, second, _ := strings.Cut(string(raw), "\n")
	if strings.Contains(first, `"reason"`) || strings.Contains(second[:strings.Index(second, "\n")], `"class"`) {
		t.Fatalf("a line carries the other kind's field:\n%s", raw)
	}
}

// TestRetireRefuses holds Retire to writing nothing for a reason that is
// empty, too long or not UTF-8, and for a session that names no planted case,
// more than one, or one already retired.
func TestRetireRefuses(t *testing.T) {
	home, _ := writeStops(t)
	now := time.Now()
	twin1, twin2 := "abcdef00-1111-4111-8111-111111111111", "abcdef00-2222-4222-8222-222222222222"
	for _, id := range []string{sessA, twin1, twin2} {
		if _, err := Plant(home, id, ClassFinished, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Retire(home, sessA, "done with it", now); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(plantedPath(home))
	for name, try := range map[string]func() error{
		"no reason":     func() error { _, err := Retire(home, twin1, "", now); return err },
		"blank reason":  func() error { _, err := Retire(home, twin1, " \t\n", now); return err },
		"long reason":   func() error { _, err := Retire(home, twin1, strings.Repeat("x", MaxNoteBytes+1), now); return err },
		"bad UTF-8":     func() error { _, err := Retire(home, twin1, "\xff", now); return err },
		"no session":    func() error { _, err := Retire(home, "", "r", now); return err },
		"not planted":   func() error { _, err := Retire(home, sessB, "r", now); return err },
		"two cases":     func() error { _, err := Retire(home, "abcdef00", "r", now); return err },
		"retired again": func() error { _, err := Retire(home, sessA, "r", now); return err },
	} {
		if err := try(); err == nil {
			t.Errorf("%s: retired", name)
		}
	}
	if after, _ := os.ReadFile(plantedPath(home)); string(after) != string(before) {
		t.Fatal("a refused retire wrote a line")
	}
	if _, err := Retire(home, "abcdef00-2", "r", now); err != nil {
		t.Fatalf("a part naming one case: %v", err)
	}
}
