package observe

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// classWatcher is a watcher over rows, answering the Trees hook with
// answers and recording every query it gets.
func classWatcher(t *testing.T, home string, rows []runner.Row, answers map[string]TreeReading, cfg Config) (*Watcher, *[][]TreeQuery) {
	t.Helper()
	var calls [][]TreeQuery
	cfg.Home, cfg.Reader, cfg.PID = home, &fakeReader{listing: runner.Listing{Rows: rows}}, 77
	cfg.Now = (&fakeClock{t: time.Now()}).now
	cfg.Trees = func(_ context.Context, q []TreeQuery) map[string]TreeReading {
		calls = append(calls, q)
		return answers
	}
	return NewWatcher(cfg, "v"), &calls
}

// lastReading is the last session line the record holds for session.
func lastReading(t *testing.T, home, session string) map[string]any {
	t.Helper()
	var last map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == kindSession && l["session"] == session {
			last = l
		}
	}
	if last == nil {
		t.Fatalf("no session line for %s", session)
	}
	return last
}

func watchedIDs(t *testing.T, home string) []string {
	t.Helper()
	markers, _ := ReadMarkers(hostdir.ObserverWatchedDir(home))
	var out []string
	for _, m := range markers {
		out = append(out, m.SessionID)
	}
	return out
}

// TestPassRecordsGoneFromRemovalsVerdict asks the hook about a session with
// no row, records gone from the verdict it returns, and removes the marker
// once the line is on the record.
func TestPassRecordsGoneFromRemovalsVerdict(t *testing.T) {
	home := testHome(t, sessA, sessB)
	w, calls := classWatcher(t, home, []runner.Row{busy(sessB, "bbbbbbbb")},
		map[string]TreeReading{sessA: {Tree: TreeQuiet, Liveness: LivenessGone}}, Config{})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := [][]TreeQuery{{{Session: sessA, Instance: "/ws/inst-1"}}}; !reflect.DeepEqual(*calls, want) {
		t.Fatalf("Trees calls = %+v, want %+v", *calls, want)
	}
	l := lastReading(t, home, sessA)
	if l["class"] != string(ClassGone) || l["reason"] != ReasonRemovalGone || l["state"] != "stopped" || l["would"] != string(WouldForget) {
		t.Fatalf("reading = %v", l)
	}
	if got := watchedIDs(t, home); !reflect.DeepEqual(got, []string{sessB}) {
		t.Fatalf("markers left = %v, want the gone session's removed", got)
	}
}

// TestPassKeepsWatchingANoRowSessionRemovalFindsLive keeps the marker of a
// session with no row that removal finds live, and of one whose verdict the
// hook left out.
func TestPassKeepsWatchingANoRowSessionRemovalFindsLive(t *testing.T) {
	home := testHome(t, sessA, sessB)
	w, _ := classWatcher(t, home, nil, map[string]TreeReading{sessA: {Tree: TreeQuiet, Liveness: LivenessLive}}, Config{})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := lastReading(t, home, sessA); l["reason"] != ReasonNoRowLive || l["state"] != "unknown" {
		t.Fatalf("live verdict: %v", l)
	}
	if l := lastReading(t, home, sessB); l["reason"] != ReasonLivenessUnreadable {
		t.Fatalf("verdict left out: %v", l)
	}
	if got := watchedIDs(t, home); len(got) != 2 {
		t.Fatalf("markers left = %v, want both", got)
	}
}

// TestPassAsksAboutARowsPID passes a row's pid to the hook and records
// process died when the hook finds no process with it.
func TestPassAsksAboutARowsPID(t *testing.T) {
	home := testHome(t, sessA)
	r := runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 4242, State: "working"}
	w, calls := classWatcher(t, home, []runner.Row{r},
		map[string]TreeReading{sessA: {Tree: TreeQuiet, Process: ProcessGone}}, Config{})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := [][]TreeQuery{{{Session: sessA, Instance: "/ws/inst-1", PID: 4242}}}; !reflect.DeepEqual(*calls, want) {
		t.Fatalf("Trees calls = %+v, want %+v", *calls, want)
	}
	if l := lastReading(t, home, sessA); l["class"] != string(ClassProcessDied) || l["reason"] != ReasonPIDGone || l["would"] != string(WouldBringBack) {
		t.Fatalf("reading = %v", l)
	}
	// An answer with no process word for a row with a pid is unreadable.
	home = testHome(t, sessA)
	w, _ = classWatcher(t, home, []runner.Row{r}, map[string]TreeReading{sessA: {Tree: TreeQuiet}}, Config{})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := lastReading(t, home, sessA); l["reason"] != ReasonProcessUnreadable {
		t.Fatalf("reading = %v", l)
	}
}

// TestPassReadsTheDaemonLogOnceForStoppedRows reads the daemon log for the
// stopped rows with a quiet tree, classifies from it, and never for a busy
// tree.
func TestPassReadsTheDaemonLogOnceForStoppedRows(t *testing.T) {
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	home := testHome(t, sessA, sessB, sessC)
	log := filepath.Join(t.TempDir(), "daemon.log")
	body := strings.Join([]string{
		`[2026-11-30T10:00:00.000Z] [bg] bg settled aaaaaaaa (killed)`,
		`[2026-11-30T10:00:01.000Z] [bg] bg settled bbbbbbbb (crashed): SIGKILL (137) before init`,
		`[2026-11-30T10:00:02.000Z] [bg] bg settled cccccccc (crashed)`,
	}, "\n") + "\n"
	if err := os.WriteFile(log, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	transcript := cleanTranscript(t)
	rows := []runner.Row{
		{ID: "aaaaaaaa", SessionID: sessA, State: "stopped"},
		{ID: "bbbbbbbb", SessionID: sessB, State: "stopped"},
		{ID: "cccccccc", SessionID: sessC, State: "stopped"},
	}
	answers := map[string]TreeReading{sessA: {Tree: TreeQuiet}, sessB: {Tree: TreeQuiet}, sessC: {Tree: TreeBusy}}
	w, _ := classWatcher(t, home, rows, answers, Config{DaemonLog: log, Transcript: func(Marker) string { return transcript }})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := lastReading(t, home, sessA); l["class"] != string(ClassStoppedOnPurpose) || l["reason"] != ReasonStoppedKilled {
		t.Fatalf("killed: %v", l)
	}
	if l := lastReading(t, home, sessB); l["class"] != string(ClassProcessDied) || l["reason"] != ReasonSettledCrashed {
		t.Fatalf("crashed: %v", l)
	}
	l := lastReading(t, home, sessC)
	if l["reason"] != ReasonTreeBusy {
		t.Fatalf("busy tree: %v", l)
	}
	if src, _ := l["sources"].(map[string]any); src["daemon"] != nil {
		t.Fatalf("a busy tree recorded a daemon event: %v", src)
	}
}

// TestPassWithAnUnreadableDaemonLog says can't tell for a stopped row when
// the log exists but can't be read, and reports it once.
func TestPassWithAnUnreadableDaemonLog(t *testing.T) {
	home := testHome(t, sessA)
	transcript := cleanTranscript(t)
	var logged strings.Builder
	w, _ := classWatcher(t, home, []runner.Row{doneRow(sessA, "aaaaaaaa")}, map[string]TreeReading{sessA: {Tree: TreeQuiet}},
		Config{DaemonLog: t.TempDir(), Transcript: func(Marker) string { return transcript }, Log: &logged})
	for i := 0; i < 2; i++ {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if l := lastReading(t, home, sessA); l["reason"] != ReasonDaemonLogUnreadable {
		t.Fatalf("reading = %v", l)
	}
	if n := strings.Count(logged.String(), "couldn't be read"); n != 1 {
		t.Fatalf("reported %d times:\n%s", n, logged.String())
	}
	if got := watchedIDs(t, home); len(got) != 1 {
		t.Fatalf("the marker went: %v", got)
	}
}

// TestPassReadsTheJobStateOfAnIdleRow splits a turn that ended on needsAsk,
// reading the job state only for an idle row.
func TestPassReadsTheJobStateOfAnIdleRow(t *testing.T) {
	jobs := t.TempDir()
	dir := filepath.Join(jobs, sessA[:8])
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"sessionId":"`+sessA+`","needsAsk":{"id":"q1","text":"which?"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	home := testHome(t, sessA, sessB)
	rows := []runner.Row{
		{ID: "aaaaaaaa", SessionID: sessA, PID: 11, Status: "idle", State: "working"},
		{ID: "bbbbbbbb", SessionID: sessB, PID: 12, Status: "idle", State: "working"},
	}
	w, calls := classWatcher(t, home, rows, nil, Config{JobsDir: jobs})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatalf("live rows asked the Trees hook: %+v", *calls)
	}
	l := lastReading(t, home, sessA)
	if l["class"] != string(ClassTurnEndedAsked) || l["state"] != "idle" {
		t.Fatalf("asked: %v", l)
	}
	if strings.Contains(recordText(t, home), "which?") {
		t.Fatal("the question's text reached the record")
	}
	if l := lastReading(t, home, sessB); l["reason"] != ReasonNoJobEntry {
		t.Fatalf("no entry: %v", l)
	}
}

// TestSessionLinesCarryTheTablesState holds every session line's state and
// would to the class table.
func TestSessionLinesCarryTheTablesState(t *testing.T) {
	home := testHome(t, sessA, sessB)
	w, _ := classWatcher(t, home, []runner.Row{busy(sessA, "aaaaaaaa"), waitingRowFor(sessB, "permission prompt")}, nil, Config{})
	plantTranscript(t, w, map[string]string{sessB: transcriptWithCall})
	// The prompt is read as real on the second pass, the first with an
	// earlier transcript size to compare with.
	for range 2 {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range recordLines(t, home) {
		if l["kind"] != kindSession {
			continue
		}
		c := Class(l["class"].(string))
		if l["state"] != c.State().String() || l["would"] != string(c.Would()) {
			t.Fatalf("line %v disagrees with the table's row for %q", l, c)
		}
	}
	if l := lastReading(t, home, sessB); l["class"] != string(ClassPermissionPrompt) || l["state"] != string(StatePrompt) || l["would"] != string(WouldUnstickDialog) {
		t.Fatalf("permission prompt: %v", l)
	}
}

func waitingRowFor(session, waitingFor string) runner.Row {
	return runner.Row{ID: session[:8], SessionID: session, PID: 4243, Status: "waiting", State: "working", WaitingFor: waitingFor}
}

func recordText(t *testing.T, home string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(home), "*.jsonl"))
	var b strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
	}
	return b.String()
}
