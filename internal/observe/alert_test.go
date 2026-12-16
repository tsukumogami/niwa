package observe

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

const (
	sessU    = "dddddddd-4444-4444-8444-444444444444"
	alertURL = "https://ntfy.example.test/niwa-alerts"
)

// recordingSend is a Send test double: it keeps every alert and answers
// with fault.
type recordingSend struct {
	mu     sync.Mutex
	alerts []Alert
	fault  Fault
}

func (s *recordingSend) send(_ context.Context, a Alert) Fault {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = append(s.alerts, a)
	return s.fault
}

func (s *recordingSend) sent() []Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Alert(nil), s.alerts...)
}

// setTestRoute writes a route for home.
func setTestRoute(t *testing.T, home string, withhold bool) {
	t.Helper()
	if err := WriteAlertRoute(home, AlertRoute{Kind: AlertKindNtfy, URL: alertURL, Token: "tk_secret", WithholdText: withhold}); err != nil {
		t.Fatal(err)
	}
}

// questionRow is a live row waiting on a question dialog.
func questionRow(session, cwd, name string) runner.Row {
	return runner.Row{ID: session[:8], SessionID: session, PID: 4243, Status: "waiting", State: "waiting", WaitingFor: "input needed", Cwd: cwd, Name: name}
}

// questionTranscript is a transcript whose last turn asks a question.
const questionTranscript = `{"type":"user","message":{"role":"user","content":"start"}}` + "\n" +
	`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"call-q","name":"AskUserQuestion","input":{"questions":[{"question":"Ship the release now?"}]}}]}}` + "\n"

// alertWatcher is a watcher over rows with send as its Send and transcripts
// keyed by session id, read through the cwd-carrying marker it is given.
func alertWatcher(t *testing.T, home string, rows []runner.Row, send *recordingSend, transcripts map[string]string) (*Watcher, *fakeReader) {
	t.Helper()
	r := &fakeReader{listing: runner.Listing{Rows: rows}}
	dir := t.TempDir()
	paths := map[string]string{}
	for session, body := range transcripts {
		p := filepath.Join(dir, session+".jsonl")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		paths[session] = p
	}
	cfg := Config{
		Home: home, Reader: r, RunnerPath: "/bin/claude", PID: 77, Host: "devbox",
		Now:        (&fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}).now,
		Transcript: func(m Marker) string { return paths[m.SessionID] },
		Send:       send.send,
	}
	return NewWatcher(cfg, "v"), r
}

func TestWriteAndReadAlertRoute(t *testing.T) {
	home := t.TempDir()
	if AlertRouteConfigured(home) {
		t.Fatal("a fresh home has a route")
	}
	setTestRoute(t, home, false)
	path := hostdir.ObserverAlertRoutePath(home)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("route mode = %04o, want 0600", info.Mode().Perm())
	}
	r, err := ReadAlertRoute(home)
	if err != nil {
		t.Fatal(err)
	}
	if r.Schema != AlertRouteSchema || r.URL != alertURL || r.Token != "tk_secret" || r.WithholdText {
		t.Errorf("route read back as %+v", r)
	}
	if err := RemoveAlertRoute(home); err != nil {
		t.Fatal(err)
	}
	if AlertRouteConfigured(home) {
		t.Error("the route outlived its removal")
	}
}

func TestReadAlertRouteRefusesAFileOthersCanRead(t *testing.T) {
	home := t.TempDir()
	setTestRoute(t, home, false)
	if err := os.Chmod(hostdir.ObserverAlertRoutePath(home), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAlertRoute(home); err == nil {
		t.Fatal("a route others can read was read")
	}
}

func TestCheckTopicURL(t *testing.T) {
	for _, ok := range []string{alertURL, "https://ntfy.sh/a-b_c"} {
		if err := CheckTopicURL(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "http://ntfy.sh/topic", "https://ntfy.sh", "https://ntfy.sh/",
		"https://user:pw@ntfy.sh/topic", "https://ntfy.sh/topic?x=1", "https://ntfy.sh/topic#f",
		"ntfy.sh/topic",
	} {
		err := CheckTopicURL(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal of %q quotes it: %v", bad, err)
		}
	}
}

func TestHasMarkersCountsTheAlertRoute(t *testing.T) {
	home := testHome(t)
	if has, err := HasMarkers(hostdir.ObserverWatchedDir(home)); err != nil || has {
		t.Fatalf("HasMarkers with nothing = %v, %v", has, err)
	}
	setTestRoute(t, home, false)
	if has, err := HasMarkers(hostdir.ObserverWatchedDir(home)); err != nil || !has {
		t.Fatalf("HasMarkers with a route = %v, %v", has, err)
	}
	// The route never reads as a marker.
	markers, bad := ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(markers) != 0 || len(bad) != 0 {
		t.Errorf("ReadMarkers with only a route = %v, %v", markers, bad)
	}
}

// TestPassWithARouteReadsAnUndispatchedSession holds a host with a route and
// no marker to one listing read, one session line with watched false and no
// workspace or instance, pass counts left empty, and one alert naming the
// session's label, short id, host and question.
func TestPassWithARouteReadsAnUndispatchedSession(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, r := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/home/dev/proj", "")}, send, map[string]string{sessU: questionTranscript})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.listCalls() != 1 {
		t.Fatalf("listing read %d times, want 1", r.listCalls())
	}
	lines := recordLines(t, home)
	if len(lines) != 2 {
		t.Fatalf("record = %v, want a pass line and one session line", lines)
	}
	pass, sess := lines[0], lines[1]
	if pass["kind"] != "pass" {
		pass, sess = sess, pass
	}
	if counts, _ := pass["counts"].(map[string]any); len(counts) != 0 {
		t.Errorf("pass counts = %v, want none for an undispatched session", counts)
	}
	if sess["session"] != sessU || sess["watched"] != false || sess["class"] != string(ClassQuestionDialog) {
		t.Errorf("session line = %v", sess)
	}
	if sess["workspace"] != "" || sess["instance"] != "" {
		t.Errorf("session line names a workspace or instance: %v", sess)
	}
	for _, l := range lines {
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := parseRecordLine(raw); !ok {
			t.Errorf("line %v doesn't parse", l)
		}
	}
	got := send.sent()
	if len(got) != 1 {
		t.Fatalf("sent %d alerts, want 1", len(got))
	}
	a := got[0]
	for _, want := range []string{"/home/dev/proj", "dddddddd", "devbox", "question dialog"} {
		if !strings.Contains(a.Title+a.Body, want) {
			t.Errorf("alert %+v doesn't name %q", a, want)
		}
	}
	if !strings.Contains(a.Body, "Ship the release now?") {
		t.Errorf("alert body %q doesn't carry the question", a.Body)
	}
	if a.Kind != AlertFirst {
		t.Errorf("alert kind = %q", a.Kind)
	}
	// The record holds nothing the alert said beyond the session id.
	data := recordText(t, home)
	for _, leaked := range []string{"/home/dev/proj", "Ship the release", alertURL, "tk_secret"} {
		if strings.Contains(data, leaked) {
			t.Errorf("the record holds %q", leaked)
		}
	}
}

// TestFirstAlertIsSentOncePerWait holds an unchanged wait to one alert over
// three passes, and a wait whose first send failed to a retry.
func TestFirstAlertIsSentOncePerWait(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{fault: FaultUnreachable}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "proj")}, send, map[string]string{sessU: questionTranscript})
	for i := 0; i < 3; i++ {
		if i == 1 {
			send.mu.Lock()
			send.fault = FaultNone
			send.mu.Unlock()
		}
		if err := w.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(send.sent()); n != 2 {
		t.Fatalf("sent %d alerts, want the failed first and its accepted retry", n)
	}
}

// TestPassWithoutARouteReadsNoUndispatchedSession holds a host with no route
// to its old behaviour: no listing read without a marker, and no line or
// alert for an undispatched session beside a dispatched one.
func TestPassWithoutARouteReadsNoUndispatchedSession(t *testing.T) {
	home := testHome(t)
	send := &recordingSend{}
	w, r := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/p", "proj")}, send, nil)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.listCalls() != 0 {
		t.Errorf("listing read %d times with no marker and no route", r.listCalls())
	}

	home = testHome(t, sessA)
	w, _ = alertWatcher(t, home, []runner.Row{busy(sessA, "aaaaaaaa"), questionRow(sessU, "/p", "proj")}, send, nil)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, l := range recordLines(t, home) {
		if l["session"] == sessU {
			t.Errorf("an undispatched session was recorded with no route: %v", l)
		}
	}
	if n := len(send.sent()); n != 0 {
		t.Errorf("sent %d alerts with no route", n)
	}
}

// TestADispatchedSessionIsNeverAlsoUnwatched holds a session with a marker
// to one watched line even with a route set.
func TestADispatchedSessionIsNeverAlsoUnwatched(t *testing.T) {
	home := testHome(t, sessA)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessA, "/ws/inst-1", "")}, send, map[string]string{sessA: questionTranscript})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range recordLines(t, home) {
		if l["session"] == sessA && l["kind"] == "session" {
			n++
			if l["watched"] != true {
				t.Errorf("a dispatched session's line = %v", l)
			}
		}
	}
	if n != 1 {
		t.Errorf("the dispatched session has %d lines, want 1", n)
	}
	if got := len(send.sent()); got != 1 {
		t.Errorf("sent %d alerts for a dispatched session waiting on a question, want 1", got)
	}
}

// TestUnwatchedSessionWithNoCwdReadsNoTranscript holds a row with no usable
// working directory to an alert with an unreadable detail.
func TestUnwatchedSessionWithNoCwdReadsNoTranscript(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, false)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "", "")}, send, map[string]string{sessU: questionTranscript})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := send.sent()
	if len(got) != 1 || !strings.Contains(got[0].Body, detailUnreadable) {
		t.Fatalf("alerts = %+v, want one with an unreadable detail", got)
	}
}

func TestWithheldTextNamesOnlyIdHostAndWait(t *testing.T) {
	home := testHome(t)
	setTestRoute(t, home, true)
	send := &recordingSend{}
	w, _ := alertWatcher(t, home, []runner.Row{questionRow(sessU, "/home/dev/proj", "proj")}, send, map[string]string{sessU: questionTranscript})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := send.sent()
	if len(got) != 1 {
		t.Fatalf("sent %d alerts", len(got))
	}
	text := got[0].Title + got[0].Body
	for _, leaked := range []string{"proj", "Ship the release"} {
		if strings.Contains(text, leaked) {
			t.Errorf("a withheld alert carries %q: %q", leaked, text)
		}
	}
	for _, want := range []string{"dddddddd", "devbox", "question dialog"} {
		if !strings.Contains(text, want) {
			t.Errorf("a withheld alert doesn't name %q: %q", want, text)
		}
	}
}
