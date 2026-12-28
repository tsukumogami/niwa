package observe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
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

// TestPassReadsNoUndispatchedSession lists, beside a dispatched session, one
// niwa didn't dispatch waiting on a permission prompt and one whose job state
// carries a block record. Every pass writes a line for the dispatched session
// alone: no line has watched false, the pass line counts only the dispatched
// session, and the watcher keeps no state for the other two.
func TestPassReadsNoUndispatchedSession(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{
		sessA: `,"state":"working"`,
		sessB: `,"state":"working"`,
		sessC: `,"state":"blocked","block":{"reason":"approve the deploy"}`,
	})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{
		busy(sessA, "aaaaaaaa"), waitingOn(sessB, "bbbbbbbb", "permission prompt"), busy(sessC, "cccccccc"),
	}}}
	w := personWatcher(home, jobs, r)
	ctx := context.Background()
	for range 2 {
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	lines := recordLines(t, home)
	got := sessionLines(lines, 0)
	if len(got) != 1 {
		t.Fatalf("session lines = %v, want the dispatched session's alone", got)
	}
	if a := got[0]; a["session"] != sessA || a["watched"] != true || a["waiting_on_person"] != false || a["class"] != string(ClassWorking) {
		t.Fatalf("dispatched line = %v", a)
	}
	for _, l := range lines {
		if l["kind"] == kindSession && l["watched"] == false {
			t.Fatalf("a line with watched false: %v", l)
		}
		if l["kind"] != kindPass {
			continue
		}
		counts := l["counts"].(map[string]any)
		if len(counts) != 1 || counts[string(ClassWorking)] != float64(1) {
			t.Fatalf("pass line counts = %v, want the dispatched session alone", counts)
		}
	}
	for id := range w.last {
		if id != sessA {
			t.Fatalf("the watcher keeps a reading for %s", id)
		}
	}
	for id := range w.sizes {
		if id != sessA {
			t.Fatalf("the watcher keeps a transcript size for %s", id)
		}
	}
	if markers, _ := os.ReadDir(hostdir.ObserverWatchedDir(home)); len(markers) != 1 {
		t.Fatalf("markers = %v", markers)
	}
}

// TestPassReadsTheJobStateForEveryLiveRow sets waiting_on_person from the job
// state's block record for a dispatched session whose row says it works.
func TestPassReadsTheJobStateForEveryLiveRow(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"blocked","block":{"reason":"approve the deploy"}`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	w := personWatcher(home, jobs, r)
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	a := lineFor(sessionLines(recordLines(t, home), 0), sessA)
	if a == nil || a["class"] != string(ClassWorking) || a["waiting_on_person"] != true || a["sources"].(map[string]any)["job_block"] != "block" {
		t.Fatalf("watched blocked line = %v", a)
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
		"job state block record":   {[]runner.Row{busy(sessA, "aaaaaaaa"), busy(sessA, "aaaaaaaa")}, `,"state":"blocked","block":{"reason":"r"}`, true},
		"state blocked alone":      {[]runner.Row{busy(sessA, "aaaaaaaa"), busy(sessA, "aaaaaaaa")}, `,"state":"blocked"`, false},
		"neither":                  {[]runner.Row{busy(sessA, "aaaaaaaa"), busy(sessA, "aaaaaaaa")}, `,"state":"working"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: tc.state})
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: tc.rows}})
			plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
			// The second pass has an earlier transcript size, unchanged,
			// so a prompt row is a real prompt.
			for range 2 {
				if err := w.Pass(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			a := lastLineFor(recordLines(t, home), sessA)
			if a == nil || a["class"] != string(ClassCantTell) || a["reason"] != ReasonDuplicateRows || a["watched"] != true || a["waiting_on_person"] != tc.want {
				t.Fatalf("two-row line = %v, want waiting_on_person %v", a, tc.want)
			}
		})
	}
}

// TestIdleDispatchedSessionKeepsItsClassWithTheFlag keeps an idle dispatched
// session's turn-ended class when its job state gains a block record, and writes a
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
	if err := os.WriteFile(statePath, []byte(`{"sessionId":"`+sessA+`","state":"blocked","block":{"reason":"approve"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	got := sessionLines(recordLines(t, home), len(before))
	if len(got) != 1 || got[0]["class"] != string(ClassTurnEndedIdle) || got[0]["waiting_on_person"] != true {
		t.Fatalf("after the job state gained a block record: %v", got)
	}
}

// TestDispatchedJobBlockAndAskOnFirstPass plants one dispatched session per
// case and reads its line from the observer's first pass. A job state whose
// state or tempo only reads blocked keeps the row's class with no flag and
// job_block state-blocked; a block record, a non-empty needs, a needsAsk on a
// busy row and a question-dialog row are each flagged on that first pass, and
// a job state that can't be read sets nothing.
func TestDispatchedJobBlockAndAskOnFirstPass(t *testing.T) {
	question := waitingOn(sessA, "aaaaaaaa", "input needed")
	for name, tc := range map[string]struct {
		state string // the job state's fields; "-" plants an unreadable one
		row   runner.Row
		class Class
		flag  bool
		block string
		ask   string
	}{
		"state blocked alone":         {`,"state":"blocked"`, busy(sessA, "aaaaaaaa"), ClassWorking, false, "state-blocked", "none"},
		"tempo blocked alone":         {`,"state":"working","tempo":"blocked"`, busy(sessA, "aaaaaaaa"), ClassWorking, false, "state-blocked", "none"},
		"empty needs, state blocked":  {`,"state":"blocked","needs":""`, busy(sessA, "aaaaaaaa"), ClassWorking, false, "state-blocked", "none"},
		"block record":                {`,"state":"working","block":{"reason":"approve"}`, busy(sessA, "aaaaaaaa"), ClassWorking, true, "block", "none"},
		"block record, state blocked": {`,"state":"blocked","block":{"reason":"approve"}`, busy(sessA, "aaaaaaaa"), ClassWorking, true, "block", "none"},
		"needs":                       {`,"state":"working","needs":"a decision"`, busy(sessA, "aaaaaaaa"), ClassWorking, true, "needs", "none"},
		"needs, tempo blocked":        {`,"state":"working","tempo":"blocked","needs":"a decision"`, busy(sessA, "aaaaaaaa"), ClassWorking, true, "needs", "none"},
		"ask on a busy row":           {`,"state":"working","needsAsk":{"id":"q1"}`, busy(sessA, "aaaaaaaa"), ClassWorking, true, "none", "asked"},
		"question dialog row":         {`,"state":"working"`, question, ClassQuestionDialog, true, "none", "none"},
		"unreadable job state":        {"-", busy(sessA, "aaaaaaaa"), ClassWorking, false, "unreadable", "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: tc.state})
			if tc.state == "-" {
				path := filepath.Join(jobs, sessA[:8], "state.json")
				if err := os.WriteFile(path, []byte(`{"sessionId":`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{tc.row}}})
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			a := lineFor(sessionLines(recordLines(t, home), 0), sessA)
			t.Logf("record line: %v", a)
			if a == nil {
				t.Fatal("no line on the first pass")
			}
			src, _ := a["sources"].(map[string]any)
			if a["class"] != string(tc.class) || a["waiting_on_person"] != tc.flag || src["job_block"] != tc.block || src["ask"] != tc.ask {
				t.Fatalf("line = %v, want class %q waiting_on_person %v job_block %q ask %q", a, tc.class, tc.flag, tc.block, tc.ask)
			}
		})
	}
}

// TestPassWithAnUnreadableListingCantTellTheWaiting records the dispatched
// session last seen waiting as can't tell when the listing can't be read. A
// session niwa didn't dispatch, waiting beside it, gets no line before,
// during or after.
func TestPassWithAnUnreadableListingCantTellTheWaiting(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`, sessB: `,"state":"working"`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{waitingOn(sessA, "aaaaaaaa", "permission prompt"), waitingOn(sessB, "bbbbbbbb", "permission prompt")}}}
	w := personWatcher(home, jobs, r)
	plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
	ctx := context.Background()
	// The first pass has no earlier transcript size for A; the second finds
	// it unchanged and reads the prompt as real.
	for range 2 {
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	before := recordLines(t, home)
	if a := lastLineFor(before, sessA); a["class"] != string(ClassPermissionPrompt) || a["waiting_on_person"] != true {
		t.Fatalf("watched waiting line = %v", a)
	}

	r.set(runner.Listing{}, errors.New("claude agents: exit status 1"))
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	during := recordLines(t, home)
	got := sessionLines(during, len(before))
	if len(got) != 1 {
		t.Fatalf("unreadable pass lines = %v", got)
	}
	if l := got[0]; l["session"] != sessA || l["class"] != string(ClassCantTell) || l["reason"] != ReasonListingUnreadable || l["waiting_on_person"] != false || l["watched"] != true {
		t.Fatalf("line = %v", l)
	}

	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if lineFor(sessionLines(recordLines(t, home), 0), sessB) != nil {
		t.Fatal("the undispatched session was recorded")
	}
}

// TestRestartedWatcherIgnoresUndispatchedInTheRecord starts a watcher over a
// record an older watcher left, whose last line for a session niwa didn't
// dispatch says it waits on a person. The new watcher writes no line for that
// session on any pass, whether it still waits, stops or leaves the listing,
// and keeps no state for it.
func TestRestartedWatcherIgnoresUndispatchedInTheRecord(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`, sessB: `,"state":"working"`})
	old := `{"t":"2026-12-02T09:00:00Z","kind":"session","session":"` + sessB + `","workspace":"","instance":"","watched":false,"waiting_on_person":true,` +
		`"sources":{},"class":"waiting on a person","state":"stopped at a prompt for a person","reason":"permission-prompt","would":"leave-alone"}` + "\n" +
		`{"t":"2026-12-02T09:00:00Z","kind":"pass","pid":5,"runner":"v","runner_path":"/bin/claude","counts":{"waiting on a person":1},"unchanged":[]}` + "\n"
	if err := appendRecord(hostdir.ObserverRecordDir(home), time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), []byte(old)); err != nil {
		t.Fatal(err)
	}
	before := recordLines(t, home)
	if lastLineFor(before, sessB) == nil {
		t.Fatalf("the old line wasn't read back: %v", before)
	}

	r := &fakeReader{}
	w := personWatcher(home, jobs, r)
	ctx := context.Background()
	for _, l := range []runner.Listing{
		{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), waitingOn(sessB, "bbbbbbbb", "permission prompt")}},
		{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}},
		{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}},
	} {
		r.set(l, nil)
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range recordLines(t, home)[len(before):] {
		if l["session"] == sessB || (l["kind"] == kindPass && containsString(l["unchanged"], "bbbbbbbb")) {
			t.Fatalf("a line for the undispatched session: %v", l)
		}
	}
	if _, ok := w.last[sessB]; ok {
		t.Fatal("the watcher keeps a reading for the undispatched session")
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

// lastLineFor is the last session line the record holds for session.
func lastLineFor(lines []map[string]any, session string) map[string]any {
	var out map[string]any
	for _, l := range lines {
		if l["kind"] == "session" && l["session"] == session {
			out = l
		}
	}
	return out
}

// The transcripts the prompt tests plant: a turn that ends on a tool call
// with no result yet, and the lines that grow it with or without leaving a
// call pending.
const (
	transcriptWithCall = `{"type":"user","message":{"role":"user","content":"run the tests"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"call-1","name":"Bash","input":{}}]}}` + "\n"
	// growAnswered answers call-1: the transcript grows and nothing is
	// pending.
	growAnswered = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-1","content":"ok"}]}}` + "\n"
	// growNextCall answers call-1 and makes call-2: the transcript grows
	// and a call is pending.
	growNextCall = growAnswered +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","id":"call-2","name":"Bash","input":{}}]}}` + "\n"
)

// plantTranscript gives each session a transcript outside its instance with
// the given body, and points w's Transcript at it. It returns the paths.
func plantTranscript(t *testing.T, w *Watcher, bodies map[string]string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{}
	for session, body := range bodies {
		p := filepath.Join(dir, session+".jsonl")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		paths[session] = p
	}
	w.cfg.Transcript = func(m Marker) string { return paths[m.SessionID] }
	return paths
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// promptPass runs one pass and returns A's reading as the record now holds
// it: the line this pass wrote, or the last line before it when the reading
// didn't change. It logs the line the pass wrote.
func promptPass(t *testing.T, w *Watcher, home string) map[string]any {
	t.Helper()
	before := len(recordLines(t, home))
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := recordLines(t, home)
	if l := lastLineFor(lines[before:], sessA); l != nil {
		t.Logf("record line: class %q reason %q waiting_on_person %v", l["class"], l["reason"], l["waiting_on_person"])
		return l
	}
	t.Logf("no new line: the reading is unchanged")
	return lastLineFor(lines, sessA)
}

func wantReading(t *testing.T, l map[string]any, class Class, reason string, flag bool) {
	t.Helper()
	if l == nil || l["class"] != string(class) || l["reason"] != reason || l["waiting_on_person"] != flag {
		t.Fatalf("line = %v, want class %q reason %q waiting_on_person %v", l, class, reason, flag)
	}
}

func promptRow() runner.Row { return waitingOn(sessA, "aaaaaaaa", "permission prompt") }

// TestPromptCallFarBack reads a session at a permission prompt whose pending
// call lies further back than the transcript's last 64 KiB: the call is
// found, and only one past the reader's limit is unreadable. The answer is
// remembered from pass to pass while the transcript is unchanged.
func TestPromptCallFarBack(t *testing.T) {
	startup := func(n int) string {
		return `{"type":"attachment","content":"` + strings.Repeat("s", n) + `"}` + "\n"
	}
	for name, tc := range map[string]struct {
		behind int
		want   Pending
		callID string
	}{
		"within the limit": {4 * sources.TailBytes, PendingYes, "call-1"},
		"past the limit":   {sources.PendingMaxBytes, PendingUnreadable, ""},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
			paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall + startup(tc.behind)})
			got, _, callID := w.readPending(testMarker(sessA), paths[sessA], nil)
			if got != tc.want || callID != tc.callID {
				t.Fatalf("pending = %v, call %q; want %v, %q", got, callID, tc.want, tc.callID)
			}
			if tc.want == PendingUnreadable {
				wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonTranscriptUnreadable, false)
				wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonTranscriptUnreadable, false)
				return
			}
			wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)
			wantReading(t, promptPass(t, w, home), ClassPermissionPrompt, ReasonWaitingPermission, true)
		})
	}
}

// TestMovedTranscriptIsReadAfresh: the answer remembered for a transcript is
// kept by path, so a session whose transcript moves to a worktree's folder is
// read there. Only the path tells the two apart here: the moved file is the
// same file, with the same size and modification time, and holds another call.
func TestMovedTranscriptIsReadAfresh(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
	paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
	wantCall := func(want string) {
		t.Helper()
		calls, err := w.pendingCalls(testMarker(sessA))
		if err != nil || len(calls) != 1 || calls[0].ID != want {
			t.Fatalf("pending calls = %+v, %v; want %s", calls, err, want)
		}
	}
	old := paths[sessA]
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Replace(transcriptWithCall, "call-1", "call-9", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}

	promptPass(t, w, home)
	wantCall("call-1")
	// At the old path the rewrite goes unseen: this is the remembered answer
	// the move has to get past.
	rewrite(old)
	wantCall("call-1")

	moved := filepath.Join(t.TempDir(), filepath.Base(old))
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	rewrite(moved)
	paths[sessA] = moved
	promptPass(t, w, home)
	wantCall("call-9")
}

// TestPromptRowAgainstTheTranscript walks a dispatched session at a
// permission prompt through two passes for each row of the R1 table: the
// first pass has no earlier transcript size and can't tell, and the second
// is decided by how the transcript changed in between.
func TestPromptRowAgainstTheTranscript(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		grow   string
		class  Class
		reason string
		flag   bool
	}{
		"grew with a call pending":  {transcriptWithCall, growNextCall, ClassWorking, ReasonPromptCallRunning, false},
		"same with a call pending":  {transcriptWithCall, "", ClassPermissionPrompt, ReasonWaitingPermission, true},
		"grew with nothing pending": {transcriptWithCall, growAnswered, ClassCantTell, ReasonListingTranscriptDisagree, false},
		"same with nothing pending": {transcriptWithCall + growAnswered, "", ClassPermissionPrompt, ReasonWaitingPermission, true},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
			paths := plantTranscript(t, w, map[string]string{sessA: tc.body})
			wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)
			if tc.grow != "" {
				appendTo(t, paths[sessA], tc.grow)
			}
			wantReading(t, promptPass(t, w, home), tc.class, tc.reason, tc.flag)
		})
	}
}

// writeRecord writes Claude Code's status record for pid under a sessions
// directory and returns the directory.
func writeRecord(t *testing.T, dir string, pid int, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestPromptFirstPassFromTheStatusRecord reads a dispatched session at a
// permission prompt on the watcher's first pass over it, with no earlier
// transcript size and no hold in its job state, from Claude Code's status
// record: a record naming the session and reading waiting on a permission
// prompt records the prompt with the flag set, the record kept in the
// sources. A record of another session, another wait, or none leaves the
// pass can't tell. Through a second pass where the transcript grew with
// nothing pending, the record still decides.
func TestPromptFirstPassFromTheStatusRecord(t *testing.T) {
	waiting := `{"pid":4243,"sessionId":"` + sessA + `","status":"waiting","waitingFor":"permission prompt"}`
	for name, tc := range map[string]struct {
		body   string
		class  Class
		reason string
		flag   bool
		record string
	}{
		"waiting on a permission prompt": {waiting, ClassPermissionPrompt, ReasonRecordPermission, true, "waiting-permission"},
		"another session's record":       {`{"sessionId":"` + sessB + `","status":"waiting","waitingFor":"permission prompt"}`, ClassCantTell, ReasonNoEarlierSize, false, "unreadable"},
		"busy":                           {`{"sessionId":"` + sessA + `","status":"busy","waitingFor":"permission prompt"}`, ClassCantTell, ReasonNoEarlierSize, false, "other"},
		"no record":                      {"", ClassCantTell, ReasonNoEarlierSize, false, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
			w.cfg.SessionsDir = t.TempDir()
			if tc.body != "" {
				writeRecord(t, w.cfg.SessionsDir, 4243, tc.body)
			}
			paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
			l := promptPass(t, w, home)
			wantReading(t, l, tc.class, tc.reason, tc.flag)
			if src, _ := l["sources"].(map[string]any); src["record"] != tc.record {
				t.Fatalf("sources = %v, want record %q", l["sources"], tc.record)
			}
			if tc.class != ClassPermissionPrompt {
				return
			}
			appendTo(t, paths[sessA], growAnswered)
			l = promptPass(t, w, home)
			wantReading(t, l, ClassPermissionPrompt, ReasonRecordPermission, true)
			if src, _ := l["sources"].(map[string]any); src["transcript"] != ReasonListingTranscriptDisagree {
				t.Fatalf("sources = %v, want the transcript's %q kept", l["sources"], ReasonListingTranscriptDisagree)
			}
		})
	}
}

// TestTheStatusRecordIsReadUnderTheRunningID reads a continued session at a
// permission prompt on the pass that moves it. Claude Code's status record
// names the id the session runs under, so one that names the id niwa's records
// keep isn't this session's.
func TestTheStatusRecordIsReadUnderTheRunningID(t *testing.T) {
	for name, tc := range map[string]struct {
		names  string
		class  Class
		reason string
		record string
	}{
		"the running id":  {sessB, ClassPermissionPrompt, ReasonRecordPermission, "waiting-permission"},
		"the recorded id": {sessA, ClassCantTell, ReasonNoEarlierSize, "unreadable"},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: `,"resumeSessionId":"` + sessB + `","state":"working"`})
			row := waitingOn(sessB, sessA[:8], "permission prompt")
			w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{row}}})
			w.cfg.CurrentID = func(Marker) CurrentIDs { return continued }
			w.cfg.SessionsDir = writeRecord(t, t.TempDir(), 4243, `{"pid":4243,"sessionId":"`+tc.names+`","status":"waiting","waitingFor":"permission prompt"}`)
			plantTranscript(t, w, map[string]string{sessB: transcriptWithCall})
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			l := lastLineFor(recordLines(t, home), sessB)
			wantReading(t, l, tc.class, tc.reason, tc.class == ClassPermissionPrompt)
			if src, _ := l["sources"].(map[string]any); src["record"] != tc.record {
				t.Fatalf("sources = %v, want record %q", l["sources"], tc.record)
			}
		})
	}
}

// TestRecordDecidedPromptIsDecidedLikeTheTranscript holds the decision on a
// prompt the status record decided to the transcript's own reading. Over no
// earlier size (the first pass) it enters the table and is too soon. Ten
// minutes later, with facts the table would act on, a transcript that grew
// with nothing pending or that can't be read still records the prompt with
// the flag set, but the decision is cant-tell, transcript-undecided, and the
// session's kept state is left as it was, but for when it was last seen live.
func TestRecordDecidedPromptIsDecidedLikeTheTranscript(t *testing.T) {
	waiting := `{"sessionId":"` + sessA + `",` + atPrompt + `,` + firstTime + `,` + unwatched + `}`
	for name, spoil := range map[string]func(t *testing.T, path string){
		"listing-transcript-disagree": func(t *testing.T, path string) { appendTo(t, path, growAnswered) },
		"transcript-unreadable": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			jobs := jobsWith(t, map[string]string{sessA: `,"state":"working",` + noneInFlight})
			clock := &fakeClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
			w := NewWatcher(Config{Home: home, Reader: &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}},
				RunnerPath: "/bin/claude", PID: 77, JobsDir: jobs, Now: clock.now, SessionsDir: t.TempDir(),
				Facts: func(Marker, time.Time) SessionFacts { return readFacts() }}, "v")
			writeRecord(t, w.cfg.SessionsDir, 4243, waiting)
			paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})

			wantReading(t, promptPass(t, w, home), ClassPermissionPrompt, ReasonRecordPermission, true)
			lines := decisionLines(t, home, sessA)
			if len(lines) != 1 || lines[0]["decision"] != string(DecisionLeave) || lines[0]["reason"] != string(WhyTooSoon) {
				t.Fatalf("first pass decisions = %v, want leave too-soon", lines)
			}
			before := dialogState(t, home, sessA)

			clock.mu.Lock()
			clock.t = clock.t.Add(DialogWait)
			clock.mu.Unlock()
			spoil(t, paths[sessA])
			l := promptPass(t, w, home)
			wantReading(t, l, ClassPermissionPrompt, ReasonRecordPermission, true)
			if src, _ := l["sources"].(map[string]any); src["transcript"] != name {
				t.Fatalf("sources = %v, want transcript %q", l["sources"], name)
			}
			lines = decisionLines(t, home, sessA)
			if len(lines) != 2 {
				t.Fatalf("decision lines = %v", lines)
			}
			if d := lines[1]; d["decision"] != string(DecisionCantTell) || d["reason"] != string(WhyTranscriptUndecided) || d["class"] != string(ClassPermissionPrompt) {
				t.Fatalf("second pass decision = %v, want cant-tell transcript-undecided", d)
			}
			if after := dialogState(t, home, sessA); !reflect.DeepEqual(after, before) {
				t.Fatalf("kept state changed: %+v -> %+v", before, after)
			}
		})
	}
}

// TestPromptUnreadableTranscriptAfterARecordedSize reads a prompt row whose
// transcript can't be read as can't tell, transcript unreadable, though the
// pass before recorded a size for it.
func TestPromptUnreadableTranscriptAfterARecordedSize(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
	paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)
	wantReading(t, promptPass(t, w, home), ClassPermissionPrompt, ReasonWaitingPermission, true)
	if err := os.Remove(paths[sessA]); err != nil {
		t.Fatal(err)
	}
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonTranscriptUnreadable, false)
	// A transcript that isn't a regular file is no more readable.
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), paths[sessA]); err != nil {
		t.Fatal(err)
	}
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonTranscriptUnreadable, false)
}

// TestPromptAfterWorkingPasses flags a session recorded working for two
// passes on the first pass it shows a permission prompt with its transcript
// unchanged, with no can't tell line in between: the working passes recorded
// its size.
func TestPromptAfterWorkingPasses(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	w := personWatcher(home, jobs, r)
	paths := plantTranscript(t, w, map[string]string{sessA: `{"type":"user","message":{"role":"user","content":"go"}}` + "\n"})
	wantReading(t, promptPass(t, w, home), ClassWorking, ReasonBusyLivePID, false)
	appendTo(t, paths[sessA], transcriptWithCall)
	wantReading(t, promptPass(t, w, home), ClassWorking, ReasonBusyLivePID, false)
	r.set(runner.Listing{Rows: []runner.Row{promptRow()}}, nil)
	wantReading(t, promptPass(t, w, home), ClassPermissionPrompt, ReasonWaitingPermission, true)
	for _, l := range sessionLines(recordLines(t, home), 0) {
		if l["class"] == string(ClassCantTell) {
			t.Fatalf("a can't tell line between working and the prompt: %v", l)
		}
	}
}

// TestPromptSizeDroppedWithTheMarker drops a session's transcript size when
// its marker goes: written again, its first prompt pass has no earlier size.
func TestPromptSizeDroppedWithTheMarker(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
	plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)
	wantReading(t, promptPass(t, w, home), ClassPermissionPrompt, ReasonWaitingPermission, true)
	if err := RemoveMarker(hostdir.ObserverWatchedDir(home), sessA); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := WriteMarker(hostdir.ObserverWatchedDir(home), testMarker(sessA)); err != nil {
		t.Fatal(err)
	}
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)
}

// TestPromptFailedWriteKeepsTheComparison holds the size baseline to recorded
// passes: a pass whose record write fails doesn't move it, so the next pass
// compares with the size of the last recorded one.
func TestPromptFailedWriteKeepsTheComparison(t *testing.T) {
	home := testHome(t, sessA)
	jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
	w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{promptRow()}}})
	paths := plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
	wantReading(t, promptPass(t, w, home), ClassCantTell, ReasonNoEarlierSize, false)

	// The transcript grows, and the pass that would see it can't write.
	appendTo(t, paths[sessA], growNextCall)
	day := dayFile(hostdir.ObserverRecordDir(home), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	if err := os.Chmod(day, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(context.Background()); err == nil {
		t.Fatal("a pass appended to a world-readable record")
	}
	if err := os.Chmod(day, 0o600); err != nil {
		t.Fatal(err)
	}
	// Unchanged since the failed pass, grown since the recorded one.
	wantReading(t, promptPass(t, w, home), ClassWorking, ReasonPromptCallRunning, false)
}

// TestPromptOtherRowsKeepTheirReading holds a row that isn't at a permission
// prompt to the class, reason and flag it got before the transcript was read
// for prompts: a watcher with a transcript gives what one without gives.
func TestPromptOtherRowsKeepTheirReading(t *testing.T) {
	idle := runner.Row{ID: "aaaaaaaa", SessionID: sessA, PID: 4242, Status: "idle", State: "working"}
	for name, row := range map[string]runner.Row{
		"working":         busy(sessA, "aaaaaaaa"),
		"question dialog": waitingOn(sessA, "aaaaaaaa", "input needed"),
		"sandbox request": waitingOn(sessA, "aaaaaaaa", "sandbox request"),
		"idle":            idle,
	} {
		t.Run(name, func(t *testing.T) {
			var got [2]map[string]any
			for i, transcript := range []bool{false, true} {
				home := testHome(t, sessA)
				jobs := jobsWith(t, map[string]string{sessA: `,"state":"working"`})
				w := personWatcher(home, jobs, &fakeReader{listing: runner.Listing{Rows: []runner.Row{row}}})
				if transcript {
					plantTranscript(t, w, map[string]string{sessA: transcriptWithCall})
				}
				for range 2 {
					got[i] = promptPass(t, w, home)
				}
			}
			for _, k := range []string{"class", "reason", "waiting_on_person"} {
				if got[0][k] != got[1][k] {
					t.Fatalf("%s: %v with a transcript, %v without", k, got[1][k], got[0][k])
				}
			}
		})
	}
}
