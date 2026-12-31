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

// promptWatcher watches sessA standing on a permission prompt every record
// agrees on, with the facts facts gives.
func promptWatcher(t *testing.T, facts func(Marker, time.Time) SessionFacts) (string, *Watcher, *fakeReader) {
	t.Helper()
	home := testHome(t, sessA)
	p := newPromptRecords(t)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{p.stand(sessA)}}}
	clock := &fakeClock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	cfg := Config{Home: home, Reader: r, PID: 77, Now: clock.now, Facts: facts}
	p.use(&cfg)
	return home, NewWatcher(cfg, "v"), r
}

func TestFirstPassOnAPromptRecordsTooSoonAndKeepsFirstSeen(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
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
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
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
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts {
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
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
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
	home, w, r := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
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
	r.set(runner.Listing{Rows: []runner.Row{promptRowOf(sessA, waitingPermissionPrompt)}}, nil)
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

// withoutDecisions is another home with home's record, its decision lines taken
// out, and how many those were.
func withoutDecisions(t *testing.T, home string) (bare string, removed int) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, ".niwa", "observer", "record", "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no record")
	}
	bare = t.TempDir()
	if err := os.MkdirAll(filepath.Join(bare, ".niwa", "observer", "record"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(bare, ".niwa", "observer"), 0o700); err != nil {
		t.Fatal(err)
	}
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
	return bare, removed
}

func TestLogPrintsDecisionsAndSummaryIgnoresThem(t *testing.T) {
	home, w, r := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
	ctx := context.Background()
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	r.set(runner.Listing{Rows: []runner.Row{promptRowOf(sessA, waitingPermissionPrompt)}}, nil)
	for range 3 {
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	with, err := ReadSummary(home)
	if err != nil {
		t.Fatal(err)
	}
	bare, removed := withoutDecisions(t, home)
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
	home, w, r := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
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

// seedFile writes data as the store file name, private, as a pass would.
func seedFile(t *testing.T, home, name, data string) string {
	t.Helper()
	if err := os.MkdirAll(UnstickDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(home), name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// rfc is t as a JSON string.
func rfc(t time.Time) string { return `"` + t.UTC().Format(time.RFC3339Nano) + `"` }

// stampList is ts as a JSON array.
func stampList(ts []time.Time) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = rfc(t)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// seedDialog seeds sessA's state: on the permission prompt it stands on in
// p since an hour before now, with no attempts and the given wakes.
func seedDialog(t *testing.T, home string, p *promptRecords, now time.Time, wakes []time.Time) {
	t.Helper()
	seedFile(t, home, sessA+".json", `{"schema":"`+UnstickSchema+`","class":"`+string(ClassPermissionPrompt)+
		`","prompt_id":"`+p.identity(sessA)+`","first_seen":`+rfc(now.Add(-time.Hour))+`,"attempts":0,"wakes":`+stampList(wakes)+`,"updated":`+rfc(now.Add(-time.Hour))+`}`)
}

func TestTheFactsAreReadAtThePassTime(t *testing.T) {
	var asked time.Time
	home, w, _ := promptWatcher(t, func(_ Marker, now time.Time) SessionFacts {
		asked = now
		return readFacts()
	})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	passT, _ := time.Parse(time.RFC3339Nano, decisionLines(t, home, sessA)[0]["t"].(string))
	if !asked.Equal(passT) {
		t.Fatalf("facts read as of %v, want the pass time %v", asked, passT)
	}
}

func TestTheKeptFirstSeenOutlivesARestart(t *testing.T) {
	for _, c := range []struct {
		later    time.Duration
		decision Decision
		reason   DecisionReason
	}{
		{9 * time.Minute, DecisionLeave, WhyTooSoon},
		{10 * time.Minute, DecisionWouldAct, WhyNobodyThere},
	} {
		t.Run(c.later.String(), func(t *testing.T) {
			facts := func(Marker, time.Time) SessionFacts { return readFacts() }
			home, w, _ := promptWatcher(t, facts)
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			first, _ := time.Parse(time.RFC3339Nano, decisionLines(t, home, sessA)[0]["t"].(string))
			// A new watcher on the same home is the observer started again;
			// its clock reads first+later on its first pass.
			clock := &fakeClock{t: first.Add(c.later - time.Minute)}
			cfg := w.cfg
			cfg.PID, cfg.Now = 78, clock.now
			again := NewWatcher(cfg, "v")
			if err := again.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			lines := decisionLines(t, home, sessA)
			if l := lines[len(lines)-1]; l["decision"] != string(c.decision) || l["reason"] != string(c.reason) {
				t.Fatalf("after the restart, %v later: %v", c.later, l)
			}
			if st, _ := ReadUnstickState(home, sessA); !st.FirstSeen.Equal(first) {
				t.Fatalf("first_seen %v, want the first pass %v", st.FirstSeen, first)
			}
		})
	}
}

func TestSeededWakesReachTheDailyLimit(t *testing.T) {
	// promptWatcher's first pass reads 12:01.
	now := time.Date(2026, 12, 7, 12, 1, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		wakes    []time.Time
		decision Decision
		reason   DecisionReason
	}{
		{"six in a day", times(now, DailyWakes, 3*time.Hour), DecisionLeave, WhyDailyLimit},
		{"five in a day and one 25 hours old", append(times(now, DailyWakes-1, 3*time.Hour), now.Add(-25*time.Hour)), DecisionWouldAct, WhyNobodyThere},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
			seedDialog(t, home, recordsOf(t, w.cfg), now, c.wakes)
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			lines := decisionLines(t, home, sessA)
			if len(lines) != 1 || lines[0]["decision"] != string(c.decision) || lines[0]["reason"] != string(c.reason) || lines[0]["attempts"] != 0.0 {
				t.Fatalf("decision lines = %v", lines)
			}
		})
	}
}

func TestSeededHostActsReachTheHostLimit(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 1, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		acts     []time.Time
		decision Decision
		reason   DecisionReason
	}{
		{"twelve in the last hour", times(now, HostActs, 4*time.Minute), DecisionLeave, WhyHostLimit},
		{"eleven and one 61 minutes old", append(times(now, HostActs-1, 4*time.Minute), now.Add(-61*time.Minute)), DecisionWouldAct, WhyNobodyThere},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
			seedDialog(t, home, recordsOf(t, w.cfg), now, nil)
			seedFile(t, home, "host.json", `{"schema":"`+UnstickHostSchema+`","acts":`+stampList(c.acts)+`,"updated":`+rfc(now.Add(-time.Minute))+`}`)
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			lines := decisionLines(t, home, sessA)
			if len(lines) != 1 || lines[0]["decision"] != string(c.decision) || lines[0]["reason"] != string(c.reason) {
				t.Fatalf("decision lines = %v", lines)
			}
		})
	}
}

func TestAnUnreadableHostHistoryIsCantTellAndLeftAlone(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
	junk := `{"schema":"something-else","acts":[]}` + "\n"
	path := seedFile(t, home, "host.json", junk)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := decisionLines(t, home, sessA)
	if len(lines) != 1 || lines[0]["decision"] != string(DecisionCantTell) || lines[0]["reason"] != string(WhyAttemptsUnreadable) {
		t.Fatalf("decision lines = %v", lines)
	}
	if data, _ := os.ReadFile(path); string(data) != junk {
		t.Fatalf("the unreadable host history was rewritten: %q", data)
	}
}

func TestStoreWritesDropEntriesPastTheirWindow(t *testing.T) {
	home := testHome(t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	st := UnstickState{Wakes: []time.Time{now.Add(-23 * time.Hour), now.Add(-25 * time.Hour)}, Updated: now}
	if err := WriteUnstickState(home, sessA, st); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadUnstickState(home, sessA); err != nil || len(got.Wakes) != 1 {
		t.Fatalf("wakes kept = %v (%v), want the one within a day", got.Wakes, err)
	}
	h := UnstickHost{Acts: []time.Time{now.Add(-59 * time.Minute), now.Add(-61 * time.Minute)}}
	if err := WriteUnstickHost(home, h, now); err != nil {
		t.Fatal(err)
	}
	got, err := ReadUnstickHost(home)
	if err != nil || len(got.Acts) != 1 {
		t.Fatalf("acts kept = %v (%v), want the one within the hour", got.Acts, err)
	}
	if info, _ := os.Lstat(filepath.Join(UnstickDir(home), "host.json")); info.Mode().Perm() != 0o600 {
		t.Fatalf("host.json has mode %04o", info.Mode().Perm())
	}
	if err := WriteUnstickState(home, "host", UnstickState{}); err == nil {
		t.Fatal("a session named host overwrote the host file")
	}
}

// disarmedLines are the record's disarmed lines, which name no session.
func disarmedLines(t *testing.T, home string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == kindDecision && l["reason"] == string(WhyDisarmed) {
			out = append(out, l)
		}
	}
	return out
}

// restartAt is the observer started again on home, its first pass reading at.
func restartAt(home string, r *fakeReader, at time.Time) *Watcher {
	clock := &fakeClock{t: at.Add(-time.Minute)}
	facts := func(Marker, time.Time) SessionFacts { return readFacts() }
	return NewWatcher(Config{Home: home, Reader: r, PID: 78, Now: clock.now, Facts: facts}, "v")
}

func pass(t *testing.T, w *Watcher) {
	t.Helper()
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func isArmed(home string) bool {
	_, err := ReadArmed(home)
	return err == nil
}

func TestTheDailyRecheckDisarmsARegressedRecord(t *testing.T) {
	home, w, r := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	regress(t, home, armAt)
	pass(t, w)
	// A restart a minute short of the day doesn't check: the marker stands.
	pass(t, restartAt(home, r, armAt.Add(ArmCheckInterval-time.Minute)))
	if got := disarmedLines(t, home); len(got) != 0 || !isArmed(home) {
		t.Fatalf("disarmed before the day was up: %v", got)
	}

	again := restartAt(home, r, armAt.Add(ArmCheckInterval))
	pass(t, again)
	pass(t, again)
	got := disarmedLines(t, home)
	if len(got) != 1 {
		t.Fatalf("disarmed lines = %v, want one", got)
	}
	d := got[0]
	if d["decision"] != string(DecisionLeave) || d["condition"] != condPlanted {
		t.Fatalf("disarmed line = %v", d)
	}
	if _, ok := d["session"]; ok {
		t.Fatalf("a disarmed line names a session: %v", d)
	}
	if isArmed(home) {
		t.Fatal("the marker outlived the re-check")
	}
	entries, err := ReadLog(home, LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	logged := 0
	for _, e := range entries {
		for _, l := range e.Decisions {
			if l.Reason == WhyDisarmed && l.Condition == condPlanted {
				logged++
			}
		}
	}
	if logged != 1 {
		t.Fatalf("the log prints %d disarmed lines, want 1", logged)
	}
}

func TestAPassedRecheckIsKeptAcrossARestart(t *testing.T) {
	home, _, r := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	checked := armAt.Add(25 * time.Hour)
	pass(t, restartAt(home, r, checked))
	if !isArmed(home) {
		t.Fatal("a passing re-check disarmed the host")
	}
	regress(t, home, checked)
	pass(t, restartAt(home, r, checked.Add(ArmCheckInterval-time.Minute)))
	if got := disarmedLines(t, home); len(got) != 0 || !isArmed(home) {
		t.Fatalf("re-checked within a day of the last check: %v", got)
	}
	pass(t, restartAt(home, r, checked.Add(ArmCheckInterval)))
	if got := disarmedLines(t, home); len(got) != 1 || isArmed(home) {
		t.Fatalf("a day after the last check: disarmed lines %v, armed %v", got, isArmed(home))
	}
}

func TestAnArmedHostStillRecordsWouldAct(t *testing.T) {
	home, w, _ := promptWatcher(t, func(Marker, time.Time) SessionFacts { return readFacts() })
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	for range 11 {
		pass(t, w)
	}
	lines := decisionLines(t, home, sessA)
	if l := lines[len(lines)-1]; l["decision"] != string(DecisionWouldAct) || l["reason"] != string(WhyNobodyThere) {
		t.Fatalf("armed, after ten minutes: %v", l)
	}
	if !isArmed(home) {
		t.Fatal("the host was disarmed")
	}
}
