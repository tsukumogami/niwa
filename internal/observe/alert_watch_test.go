package observe

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// alertPromptRow is a live row waiting on a permission prompt.
func alertPromptRow(session, cwd string) runner.Row {
	return runner.Row{ID: session[:8], SessionID: session, PID: 4243, Status: "waiting", State: "waiting", WaitingFor: "permission prompt", Cwd: cwd}
}

// promptCommand holds four secrets and an escape sequence.
var promptCommand = "API_TOKEN=abc123 deploy --password hunter2 -H 'Authorization: Bearer xyz789' --sig " +
	strings.Repeat("Q7", 20) + " \x1b[31mred\x1b[0m"

// promptTranscript is a transcript whose last turn waits on a Bash call
// running command.
func promptTranscript(t *testing.T, command string) string {
	t.Helper()
	input, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	return `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"call-p1","name":"Bash","input":` + string(input) + `}]}}` + "\n"
}

// linesOfSession is every session line for session, oldest first.
func linesOfSession(t *testing.T, home, session string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == "session" && l["session"] == session {
			out = append(out, l)
		}
	}
	return out
}

func runPasses(t *testing.T, w *Watcher, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPermissionPromptAlertsWithTheCommandCleaned holds an undispatched
// session on a permission prompt to the class a dispatched one gets, an
// alert only once the prompt is confirmed on the second pass, and a body
// naming Bash with each secret redacted and no control character.
func TestPermissionPromptAlertsWithTheCommandCleaned(t *testing.T) {
	home := testHome(t, sessA)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	body := promptTranscript(t, promptCommand)
	w, _ := alertWatcher(t, home, []runner.Row{alertPromptRow(sessA, "/ws/inst-1"), alertPromptRow(sessU, "/home/dev")}, send,
		map[string]string{sessA: body, sessU: body})

	runPasses(t, w, 1)
	for _, a := range send.sent() {
		if strings.Contains(a.Title, "dddddddd") {
			t.Fatalf("an unconfirmed prompt alerted: %+v", a)
		}
	}
	runPasses(t, w, 1)

	watched, unwatched := linesOfSession(t, home, sessA), linesOfSession(t, home, sessU)
	if len(watched) == 0 || len(unwatched) == 0 {
		t.Fatal("a session has no line")
	}
	lw, lu := watched[len(watched)-1], unwatched[len(unwatched)-1]
	if lw["class"] != string(ClassPermissionPrompt) || lu["class"] != lw["class"] || lu["waiting_on_person"] != lw["waiting_on_person"] {
		t.Errorf("dispatched %v against undispatched %v", lw, lu)
	}

	var got *Alert
	for _, a := range send.sent() {
		if strings.Contains(a.Title, "dddddddd") {
			a := a
			got = &a
		}
	}
	if got == nil {
		t.Fatalf("no alert for the undispatched session: %+v", send.sent())
	}
	if !strings.Contains(got.Body, "Bash") || !strings.Contains(got.Body, "permission prompt") {
		t.Errorf("body = %q", got.Body)
	}
	for _, secret := range []string{"abc123", "hunter2", "xyz789", "Q7Q7Q7"} {
		if strings.Contains(got.Body+got.Title, secret) {
			t.Errorf("the alert carries %q: %q", secret, got.Body)
		}
	}
	if n := strings.Count(got.Body, redacted); n != 4 {
		t.Errorf("%d redactions in %q, want 4", n, got.Body)
	}
	for _, r := range got.Body {
		if r != '\n' && unicode.IsControl(r) {
			t.Errorf("control character %U in %q", r, got.Body)
		}
	}
	// None of it reaches the record.
	text := recordText(t, home)
	for _, leaked := range []string{"deploy", "hunter2", "/home/dev"} {
		if strings.Contains(text, leaked) {
			t.Errorf("the record holds %q", leaked)
		}
	}
}

// TestUnwatchedTranscriptIsNamedFromTheRowsCwd holds the transcript lookup
// for an undispatched session to Config.Transcript with the row's cwd as the
// instance, the home directory included.
func TestUnwatchedTranscriptIsNamedFromTheRowsCwd(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{alertPromptRow(sessU, home)}, send, nil)
	var asked []Marker
	w.cfg.Transcript = func(m Marker) string { asked = append(asked, m); return "" }
	runPasses(t, w, 1)
	if len(asked) == 0 || asked[0].Instance != home || asked[0].SessionID != sessU {
		t.Fatalf("Transcript asked with %+v, want the row's cwd %s", asked, home)
	}
}

// TestBadRowsGetNoTranscriptRead holds a row whose cwd isn't absolute and
// clean, or whose session id isn't a bare name, to no transcript read and no
// alert text from one.
func TestBadRowsGetNoTranscriptRead(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	rows := []runner.Row{
		alertPromptRow(sessU, "relative/dir"),
		alertPromptRow("eeeeeeee-5555-4555-8555-555555555555", "/a/../b"),
		{ID: "ffffffff", SessionID: "../escape", PID: 4243, Status: "waiting", WaitingFor: "input needed", Cwd: "/p"},
	}
	w, _ := alertWatcher(t, home, rows, send, nil)
	asked := 0
	w.cfg.Transcript = func(Marker) string { asked++; return "/planted.jsonl" }
	runPasses(t, w, 2)
	if asked != 0 {
		t.Errorf("Transcript was asked %d times for rows with no usable cwd", asked)
	}
	for _, l := range recordLines(t, home) {
		if l["session"] == "../escape" {
			t.Errorf("a session id that isn't a bare name was recorded: %v", l)
		}
	}
}

// TestASymlinkedTranscriptIsNotRead plants the transcript as a symlink to a
// real one: nothing it holds reaches an alert.
func TestASymlinkedTranscriptIsNotRead(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "")}, send, nil)
	dir := t.TempDir()
	real := filepath.Join(dir, "real.jsonl")
	if err := os.WriteFile(real, []byte(questionTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	w.cfg.Transcript = func(Marker) string { return link }
	runPasses(t, w, 1)
	for _, a := range send.sent() {
		if strings.Contains(a.Body, "Ship the release") {
			t.Errorf("a symlinked transcript was read: %q", a.Body)
		}
	}
}

// TestPassLineCountsWatchedOnlyAndListsUnwatchedUnchanged holds the pass
// line's counts to dispatched sessions and its unchanged list to both.
func TestPassLineCountsWatchedOnlyAndListsUnwatchedUnchanged(t *testing.T) {
	home := testHome(t, sessA)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{busy(sessA, "aaaaaaaa"), questionRow(sessU, "/p", "")}, send,
		map[string]string{sessU: questionTranscript})
	runPasses(t, w, 2)
	var last map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == "pass" {
			last = l
		}
	}
	counts, _ := last["counts"].(map[string]any)
	if !reflect.DeepEqual(counts, map[string]any{string(ClassWorking): float64(1)}) {
		t.Errorf("counts = %v, want only the dispatched session", counts)
	}
	unchanged, _ := last["unchanged"].([]any)
	var ids []string
	for _, u := range unchanged {
		ids = append(ids, u.(string))
	}
	if !reflect.DeepEqual(ids, []string{"aaaaaaaa", "dddddddd"}) {
		t.Errorf("unchanged = %v", ids)
	}
}

// TestSummaryIsTheSameWithUnwatchedLines holds niwa observe summary's
// figures to the dispatched sessions' lines alone.
func TestSummaryIsTheSameWithUnwatchedLines(t *testing.T) {
	run := func(route bool) Summary {
		home := testHome(t, sessA)
		if route {
			setTestRoute(t, home, false)
		}
		send := &recordingSend{}
		r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), questionRow(sessU, "/p", "")}}}
		w := NewWatcher(Config{Home: home, Reader: r, PID: 77, Now: (&fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}).now, Send: send.send}, "v")
		runPasses(t, w, 1)
		r.set(runner.Listing{Rows: []runner.Row{{ID: "aaaaaaaa", SessionID: sessA, State: "done"}, {ID: "dddddddd", SessionID: sessU, State: "done"}}}, nil)
		w.cfg.Trees = func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeQuiet}}
		}
		runPasses(t, w, 2)
		s, err := ReadSummary(home)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if with, without := run(true), run(false); !reflect.DeepEqual(with, without) {
		t.Errorf("summary with unwatched lines %+v, without %+v", with, without)
	}
}

// TestArmedHostNeverDecidesForAnUndispatchedSession holds an armed host with
// a route to no decision line and no act for an undispatched session, and to
// the same decision lines for a dispatched one as without a route.
func TestArmedHostNeverDecidesForAnUndispatchedSession(t *testing.T) {
	run := func(route bool) []string {
		h := newActHarness(t, func(UnstickRequest) UnstickResult { return UnstickResult{State: "refused"} }, nil)
		var mu sync.Mutex
		var acted []string
		h.w.cfg.Unstick = func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult {
			mu.Lock()
			acted = append(acted, m.SessionID)
			mu.Unlock()
			return h.f.unstick(ctx, m, req)
		}
		if route {
			setTestRoute(t, h.home, false)
			h.w.cfg.Send = (&recordingSend{}).send
		}
		h.r.listing.Rows = append(h.r.listing.Rows, waitingRowFor(sessU, "sandbox request"))
		runPasses(t, h.w, 1)
		h.waitAct(t)
		runPasses(t, h.w, 1)
		// The refused act waits RefusedWait before it is tried again.
		h.w.cfg.Now = (&fakeClock{t: armAt.Add(time.Hour)}).now
		runPasses(t, h.w, 1)
		h.waitAct(t)
		runPasses(t, h.w, 1)
		var decisions []string
		for _, l := range recordLines(t, h.home) {
			if l["kind"] != "decision" {
				continue
			}
			if l["session"] == sessU {
				t.Errorf("a decision line names an undispatched session: %v", l)
			}
			delete(l, "t")
			raw, _ := json.Marshal(l)
			decisions = append(decisions, string(raw))
		}
		mu.Lock()
		defer mu.Unlock()
		for _, id := range acted {
			if id == sessU {
				t.Error("Unstick was called for an undispatched session")
			}
		}
		return decisions
	}
	withD := run(true)
	withoutD := run(false)
	if !reflect.DeepEqual(withD, withoutD) {
		t.Errorf("decision lines with a route %v, without %v", withD, withoutD)
	}
}

func alertPromptRowsFor(session, cwd string) []runner.Row {
	return []runner.Row{alertPromptRow(session, cwd)}
}
