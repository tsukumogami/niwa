package observe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

const sessC = "cccccccc-3333-4333-8333-333333333333"

// jobsWith writes a job state for each session, keyed by its id's first
// eight characters as the runner names them, and returns the jobs directory.
func jobsWith(t *testing.T, states map[string]string) string {
	t.Helper()
	jobs := t.TempDir()
	for session, fields := range states {
		dir := filepath.Join(jobs, session[:8])
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := `{"sessionId":"` + session + `"` + fields + `}`
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return jobs
}

func waitingOn(session, id, waitingFor string) runner.Row {
	return runner.Row{ID: id, SessionID: session, PID: 4243, Status: "waiting", State: "working", WaitingFor: waitingFor}
}

// sessionLines is the session lines among lines, from index from on.
func sessionLines(lines []map[string]any, from int) []map[string]any {
	var out []map[string]any
	for _, l := range lines[from:] {
		if l["kind"] == "session" {
			out = append(out, l)
		}
	}
	return out
}

func lineFor(lines []map[string]any, session string) map[string]any {
	for _, l := range lines {
		if l["session"] == session {
			return l
		}
	}
	return nil
}

func personWatcher(home, jobs string, r runner.Reader) *Watcher {
	return NewWatcher(Config{Home: home, Reader: r, RunnerPath: "/bin/claude", PID: 77, JobsDir: jobs,
		Now: (&fakeClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}).now}, "v")
}

// TestPassRecordsEveryoneWaitingOnAPerson walks a session niwa didn't
// dispatch through waiting on a permission prompt and back, beside a watched
// one and an undispatched one that never waits: the waiting one gets its line
// on the first pass that sees it, nothing while it keeps waiting, and one line
// when it stops; the one that never waits gets none.
func TestPassRecordsEveryoneWaitingOnAPerson(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`, sessB: `,"state":"working"`, sessC: `,"state":"working"`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{
		busy(sessA, "aaaaaaaa"), waitingOn(sessB, "bbbbbbbb", "permission prompt"), busy(sessC, "cccccccc"),
	}}}
	w := personWatcher(home, jobs, r)
	ctx := context.Background()
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	first := recordLines(t, home)
	got := sessionLines(first, 0)
	if len(got) != 2 {
		t.Fatalf("first pass session lines = %v", got)
	}
	a, b := lineFor(got, sessA), lineFor(got, sessB)
	if a["watched"] != true || a["waiting_on_person"] != false || a["class"] != string(ClassWorking) {
		t.Fatalf("watched line = %v", a)
	}
	if b["watched"] != false || b["waiting_on_person"] != true || b["class"] != string(ClassWaitingOnPerson) ||
		b["reason"] != ReasonPersonPermission || b["would"] != string(WouldLeaveAlone) || b["workspace"] != "" || b["instance"] != "" {
		t.Fatalf("undispatched waiting line = %v", b)
	}
	if lineFor(got, sessC) != nil {
		t.Fatal("an undispatched session that waits on no one was recorded")
	}

	// Still waiting: no new line, and the pass line lists it unchanged.
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	second := recordLines(t, home)
	if got := sessionLines(second, len(first)); len(got) != 0 {
		t.Fatalf("an unchanged pass wrote %v", got)
	}
	pass := second[len(second)-1]
	if !containsString(pass["unchanged"], "bbbbbbbb") || pass["counts"].(map[string]any)[string(ClassWaitingOnPerson)] != float64(1) {
		t.Fatalf("pass line = %v", pass)
	}

	// It stops waiting: one line saying so, then nothing more.
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb"), busy(sessC, "cccccccc")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	third := recordLines(t, home)
	got = sessionLines(third, len(second))
	if len(got) != 1 || got[0]["session"] != sessB || got[0]["class"] != string(ClassNotWaitingOnPerson) ||
		got[0]["waiting_on_person"] != false || got[0]["watched"] != false || got[0]["reason"] != ReasonNotWaiting {
		t.Fatalf("stopped waiting lines = %v", got)
	}
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sessionLines(recordLines(t, home), len(third)); len(got) != 0 {
		t.Fatalf("a session no longer waiting was recorded again: %v", got)
	}

	// Only the dispatched session has a marker: the others never keep the
	// watcher running.
	markers, _ := os.ReadDir(hostdir.ObserverWatchedDir(home))
	if len(markers) != 1 {
		t.Fatalf("markers = %v", markers)
	}
}

// TestPassReadsTheJobStateForEveryLiveRow sets waiting_on_person from the job
// state, blocked or needs, for a watched session whose row says it works and
// for one niwa didn't dispatch.
func TestPassReadsTheJobStateForEveryLiveRow(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{
		sessA: `,"state":"blocked","block":{"reason":"approve the deploy"}`,
		sessB: `,"state":"working","needs":"a decision"`,
		sessC: `,"state":"working"`,
	})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb"), busy(sessC, "cccccccc")}}}
	w := personWatcher(home, jobs, r)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := sessionLines(recordLines(t, home), 0)
	a, b := lineFor(got, sessA), lineFor(got, sessB)
	if a == nil || a["class"] != string(ClassWorking) || a["waiting_on_person"] != true || a["sources"].(map[string]any)["job_block"] != "blocked" {
		t.Fatalf("watched blocked line = %v", a)
	}
	if b == nil || b["class"] != string(ClassWaitingOnPerson) || b["reason"] != ReasonPersonNeeds || b["waiting_on_person"] != true {
		t.Fatalf("undispatched needs line = %v", b)
	}
	if lineFor(got, sessC) != nil {
		t.Fatal("an undispatched working session was recorded")
	}
}

// TestDispatchedSessionWithTwoRowsGetsTheFlagFromEither records a dispatched
// session the listing holds two rows for as can't tell, duplicate rows, with
// the waiting-on-a-person flag set when either row waits on a permission
// prompt or the job state holds the session, and clear when neither does.
func TestDispatchedSessionWithTwoRowsGetsTheFlagFromEither(t *testing.T) {
	prompt := runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 4243, Status: "waiting", WaitingFor: "permission prompt"}
	for name, tc := range map[string]struct {
		rows  []runner.Row
		state string
		want  bool
	}{
		"prompt on the second row": {[]runner.Row{busy(sessA, "aaaaaaaa"), prompt}, `,"state":"working"`, true},
		"prompt on the first row":  {[]runner.Row{prompt, busy(sessA, "aaaaaaaa")}, `,"state":"working"`, true},
		"job state blocked":        {[]runner.Row{busy(sessA, "aaaaaaaa"), busy(sessA, "aaaaaaaa")}, `,"state":"blocked"`, true},
		"neither":                  {[]runner.Row{busy(sessA, "aaaaaaaa"), busy(sessA, "aaaaaaaa")}, `,"state":"working"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: tc.state})
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: tc.rows}})
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			a := lineFor(sessionLines(recordLines(t, home), 0), sessA)
			if a == nil || a["class"] != string(ClassCantTell) || a["reason"] != ReasonDuplicateRows || a["watched"] != true || a["waiting_on_person"] != tc.want {
				t.Fatalf("two-row line = %v, want waiting_on_person %v", a, tc.want)
			}
		})
	}
}

// TestIdleDispatchedSessionKeepsItsClassWithTheFlag keeps an idle dispatched
// session's turn-ended class when its job state turns blocked, and writes a
// line for the flag's flip alone.
func TestIdleDispatchedSessionKeepsItsClassWithTheFlag(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	statePath := filepath.Join(jobs, sessA[:8], "state.json")
	idle := runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 4242, Status: "idle", State: "working"}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{idle}}}
	w := personWatcher(home, jobs, r)
	ctx := context.Background()
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	before := recordLines(t, home)
	if a := lineFor(sessionLines(before, 0), sessA); a["class"] != string(ClassTurnEndedIdle) || a["waiting_on_person"] != false {
		t.Fatalf("idle line = %v", a)
	}
	if err := os.WriteFile(statePath, []byte(`{"sessionId":"`+sessA+`","state":"blocked"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	got := sessionLines(recordLines(t, home), len(before))
	if len(got) != 1 || got[0]["class"] != string(ClassTurnEndedIdle) || got[0]["waiting_on_person"] != true {
		t.Fatalf("after the job state turned blocked: %v", got)
	}
}

// TestPassWithAnUnreadableListingCantTellTheWaiting records every session
// last seen waiting, dispatched or not, as can't tell when the listing can't
// be read, and a session that left the listing once it can be read again.
func TestPassWithAnUnreadableListingCantTellTheWaiting(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`, sessB: `,"state":"working"`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{waitingOn(sessA, "aaaaaaaa", "permission prompt"), waitingOn(sessB, "bbbbbbbb", "permission prompt")}}}
	w := personWatcher(home, jobs, r)
	ctx := context.Background()
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	before := recordLines(t, home)
	if a := lineFor(sessionLines(before, 0), sessA); a["class"] != string(ClassPermissionPrompt) || a["waiting_on_person"] != true {
		t.Fatalf("watched waiting line = %v", a)
	}

	r.set(runner.Listing{}, errors.New("claude agents: exit status 1"))
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	during := recordLines(t, home)
	got := sessionLines(during, len(before))
	if len(got) != 2 {
		t.Fatalf("unreadable pass lines = %v", got)
	}
	for _, l := range got {
		if l["class"] != string(ClassCantTell) || l["reason"] != ReasonListingUnreadable || l["waiting_on_person"] != false {
			t.Fatalf("line = %v", l)
		}
	}
	if lineFor(got, sessB)["watched"] != false || lineFor(got, sessA)["watched"] != true {
		t.Fatalf("watched flags = %v", got)
	}

	// Readable again, with B gone from the listing: B's line says it isn't
	// listed, and it is dropped from then on.
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	after := recordLines(t, home)
	b := lineFor(sessionLines(after, len(during)), sessB)
	if b == nil || b["class"] != string(ClassNotWaitingOnPerson) || b["reason"] != ReasonNotListed {
		t.Fatalf("B after the listing came back = %v", b)
	}
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if lineFor(sessionLines(recordLines(t, home), len(after)), sessB) != nil {
		t.Fatal("B was recorded again")
	}
}

// TestWatcherTakesTheWaitingFromTheRecord holds a restarted watcher to the
// record: a session niwa didn't dispatch, last recorded waiting, gets the
// line that says it stopped, though this watcher never saw it wait.
func TestWatcherTakesTheWaitingFromTheRecord(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`, sessB: `,"state":"working"`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), waitingOn(sessB, "bbbbbbbb", "permission prompt")}}}
	if err := personWatcher(home, jobs, r).Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := recordLines(t, home)

	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}, nil)
	w := personWatcher(home, jobs, r)
	w.seedOthers()
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := lineFor(sessionLines(recordLines(t, home), len(before)), sessB)
	if b == nil || b["class"] != string(ClassNotWaitingOnPerson) {
		t.Fatalf("a restarted watcher missed B's stop: %v", b)
	}
}

// TestOldSessionLinesReadAsWatched reads a session line written before the
// watched and waiting_on_person fields as a dispatched session's.
func TestOldSessionLinesReadAsWatched(t *testing.T) {
	l, ok := parseRecordLine([]byte(`{"t":"2026-11-29T00:00:00Z","kind":"session","session":"` + sessA + `","class":"working"}`))
	if !ok || !l.session.Watched || l.session.WaitingOnPerson {
		t.Fatalf("old line = %+v, %v", l.session, ok)
	}
	l, ok = parseRecordLine([]byte(`{"t":"2026-11-29T00:00:00Z","kind":"session","session":"` + sessA + `","watched":false,"class":"working"}`))
	if !ok || l.session.Watched {
		t.Fatalf("an undispatched line read as watched: %+v", l.session)
	}
}

func containsString(v any, s string) bool {
	list, _ := v.([]any)
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
