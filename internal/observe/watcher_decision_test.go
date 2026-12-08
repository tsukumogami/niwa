package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// decisionLines are the record's decision lines for session.
func decisionLines(t *testing.T, home, session string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == kindDecision && l["session"] == session {
			out = append(out, l)
		}
	}
	return out
}

// promptWatcher watches sessA standing on a sandbox request, a permission
// prompt read from the listing alone, with the facts facts gives.
func promptWatcher(t *testing.T, facts func(Marker) SessionFacts) (string, *Watcher, *fakeReader) {
	t.Helper()
	home := testHome(t, sessA)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}}
	clock := &fakeClock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	w := NewWatcher(Config{Home: home, Reader: r, PID: 77, Now: clock.now, Facts: facts}, "v")
	return home, w, r
}

func TestFirstPassOnAPromptRecordsTooSoonAndKeepsFirstSeen(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 1 {
		t.Fatalf("decision lines = %v", lines)
	}
	d := lines[0]
	if d["class"] != string(ClassPermissionPrompt) || d["decision"] != string(DecisionLeave) || d["reason"] != string(WhyTooSoon) || d["attempts"] != 0.0 {
		t.Fatalf("decision line = %v", d)
	}
	if _, ok := d["outcome"]; ok {
		t.Fatalf("a leave line carries an outcome: %v", d)
	}
	passT, _ := time.Parse(time.RFC3339Nano, d["t"].(string))

	path := filepath.Join(UnstickDir(home), sessA+".json")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("the state file has mode %04o, want 0600", perm)
	}
	if dir, _ := os.Lstat(UnstickDir(home)); dir.Mode().Perm() != 0o700 {
		t.Fatalf("the store has mode %04o, want 0700", dir.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil || raw["schema"] != UnstickSchema {
		t.Fatalf("state file = %s (%v)", data, err)
	}
	st, err := ReadUnstickState(home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	if !st.FirstSeen.Equal(passT) || st.Class != ClassPermissionPrompt {
		t.Fatalf("state = %+v, want first_seen %v", st, passT)
	}
}

func TestLaterPassesMeasureFromTheKeptFirstSeen(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	// The fake clock moves a minute a pass: the eleventh pass is ten
	// minutes after the first.
	for range 11 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 11 {
		t.Fatalf("%d decision lines, want one a pass", len(lines))
	}
	if l := lines[9]; l["reason"] != string(WhyTooSoon) {
		t.Fatalf("after nine minutes: %v", l)
	}
	if l := lines[10]; l["decision"] != string(DecisionWouldAct) || l["reason"] != string(WhyNobodyThere) {
		t.Fatalf("after ten minutes: %v", l)
	}
}

func TestUnknownActivityIsCantTell(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker) SessionFacts {
		f := readFacts()
		f.LastPersonActivity = Fact[time.Time]{}
		return f
	})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 1 || lines[0]["decision"] != string(DecisionCantTell) || lines[0]["reason"] != string(WhyActivityUnreadable) {
		t.Fatalf("decision lines = %v", lines)
	}
}

func TestNoFactsFunctionIsCantTell(t *testing.T) {
	home, w, _ := promptWatcher(t, nil)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 1 || lines[0]["reason"] != string(WhyModeUnreadable) {
		t.Fatalf("decision lines = %v", lines)
	}
}

func TestAnUnreadableStateFileIsCantTellAndLeftAlone(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	if err := os.MkdirAll(UnstickDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(home), sessA+".json")
	junk := []byte("not json\n")
	if err := os.WriteFile(path, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 1 || lines[0]["reason"] != string(WhyAttemptsUnreadable) {
		t.Fatalf("decision lines = %v", lines)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, junk) {
		t.Fatalf("the unreadable state file was rewritten: %q", data)
	}
}

func TestOnlySessionsOnADialogGetADecision(t *testing.T) {
	home, w, r := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lines := decisionLines(t, home, sessA); len(lines) != 1 {
		t.Fatalf("a working pass wrote a decision: %v", lines)
	}
	st, err := ReadUnstickState(home, sessA)
	if err != nil || st.Class != "" || !st.FirstSeen.IsZero() {
		t.Fatalf("leaving the dialog kept %+v (%v)", st, err)
	}
	// Back on a prompt, the wait counts from this pass, not the first one.
	r.set(runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}, nil)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	st, _ = ReadUnstickState(home, sessA)
	passT, _ := time.Parse(time.RFC3339Nano, lines[1]["t"].(string))
	if !st.FirstSeen.Equal(passT) {
		t.Fatalf("first_seen %v, want the new dialog's pass %v", st.FirstSeen, passT)
	}
}

func TestLogPrintsDecisionsAndSummaryIgnoresThem(t *testing.T) {
	home, w, r := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	ctx := context.Background()
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	r.set(runner.Listing{Rows: []runner.Row{waitingRowFor(sessA, "sandbox request")}}, nil)
	for range 3 {
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	with, err := ReadSummary(home)
	if err != nil {
		t.Fatal(err)
	}
	// The same record with its decision lines taken out.
	files, _ := filepath.Glob(filepath.Join(home, ".niwa", "observer", "record", "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no record")
	}
	bare := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bare, ".niwa", "observer", "record"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(bare, ".niwa", "observer"), 0o700); err != nil {
		t.Fatal(err)
	}
	removed := 0
	for _, f := range files {
		data, _ := os.ReadFile(f)
		var kept []string
		for _, l := range strings.SplitAfter(string(data), "\n") {
			if strings.Contains(l, `"kind":"decision"`) {
				removed++
				continue
			}
			kept = append(kept, l)
		}
		if err := os.WriteFile(filepath.Join(bare, ".niwa", "observer", "record", filepath.Base(f)), []byte(strings.Join(kept, "")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if removed != 3 {
		t.Fatalf("%d decision lines in the record, want 3", removed)
	}
	without, err := ReadSummary(bare)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(with)
	b, _ := json.Marshal(without)
	if !bytes.Equal(a, b) || with.Stops != 1 {
		t.Fatalf("decision lines moved the summary:\nwith    %s\nwithout %s", a, b)
	}

	entries, err := ReadLog(home, LogFilter{Session: sessA[:4]})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := WriteLog(&out, entries); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), `"kind":"decision"`); n != 3 {
		t.Fatalf("the log printed %d decision lines, want 3:\n%s", n, out.String())
	}
	if entries, _ := ReadLog(home, LogFilter{Session: sessB}); len(entries) != 0 {
		t.Fatalf("a filter on another session printed %v", entries)
	}
}

func TestAFinishedSessionLosesItsState(t *testing.T) {
	home, w, r := promptWatcher(t, func(Marker) SessionFacts { return readFacts() })
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(UnstickDir(home), sessA+".json")); err != nil {
		t.Fatal(err)
	}
	r.set(runner.Listing{}, nil)
	w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
		return map[string]TreeReading{sessA: {Liveness: LivenessGone, Tree: TreeQuiet}}
	}
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := lastReading(t, home, sessA); l["class"] != string(ClassGone) {
		t.Fatalf("reading = %v", l)
	}
	if _, err := os.Lstat(filepath.Join(UnstickDir(home), sessA+".json")); !os.IsNotExist(err) {
		t.Fatalf("the gone session's state is still there: %v", err)
	}
}
