package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	observeTestSID      = "a1111111-1111-4111-8111-111111111111"
	observeTestShort    = "a1111111"
	observeTestOtherSID = "b2222222-2222-4222-8222-222222222222"
	observeTestStrayID  = "c3333333"
	observeTestTarget   = "w1"
)

// observeTestInstance makes an instance directory and returns its path.
func observeTestInstance(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "inst")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// observeTestMapping is the mapping of the observed worker, rooted at
// instance.
func observeTestMapping(instance string) workspace.SessionMapping {
	return workspace.SessionMapping{SessionID: observeTestSID, Handle: observeTestShort, InstancePath: instance}
}

// observeIdleJob is a job state read that reads detached and idle.
func observeIdleJob() jobStateRead {
	return jobStateRead{State: sessionlist.JobState{SessionID: observeTestSID, State: "done", Tempo: "idle"}}
}

func TestObserveWorkerListing(t *testing.T) {
	m := observeTestMapping(observeTestInstance(t))

	t.Run("not listed", func(t *testing.T) {
		obs := observeWorker(nil, observeIdleJob(), m)
		if obs.Listed || obs.ShortIDMatches || obs.LiveProcess || obs.SharedShortID {
			t.Errorf("observation = %+v, want nothing listed", obs)
		}
	})
	t.Run("listed under the mapped short id", func(t *testing.T) {
		rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID}}
		obs := observeWorker(rows, observeIdleJob(), m)
		if !obs.Listed || !obs.ShortIDMatches || obs.SharedShortID || obs.Row.SessionID != observeTestSID {
			t.Errorf("observation = %+v, want listed under the mapped short id", obs)
		}
	})
	t.Run("listed under another short id", func(t *testing.T) {
		rows := []removalpass.ClaudeSessionRow{{ID: "d4444444", SessionID: observeTestSID}}
		obs := observeWorker(rows, observeIdleJob(), m)
		if !obs.Listed || obs.ShortIDMatches || obs.SharedShortID {
			t.Errorf("observation = %+v, want listed with a short id that doesn't match", obs)
		}
	})
	t.Run("another session shares the short id", func(t *testing.T) {
		rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestOtherSID}}
		obs := observeWorker(rows, observeIdleJob(), m)
		if !obs.SharedShortID || obs.Listed {
			t.Errorf("observation = %+v, want the short id shared and the session not listed", obs)
		}
	})
	t.Run("live process", func(t *testing.T) {
		cases := []struct {
			name string
			row  removalpass.ClaudeSessionRow
			want bool
		}{
			{"a pid", removalpass.ClaudeSessionRow{ID: observeTestShort, SessionID: observeTestSID, PID: 42}, true},
			{"a status", removalpass.ClaudeSessionRow{ID: observeTestShort, SessionID: observeTestSID, Status: "idle"}, true},
			{"neither", removalpass.ClaudeSessionRow{ID: observeTestShort, SessionID: observeTestSID}, false},
		}
		for _, tc := range cases {
			obs := observeWorker([]removalpass.ClaudeSessionRow{tc.row}, observeIdleJob(), m)
			if obs.LiveProcess != tc.want {
				t.Errorf("%s: LiveProcess = %v, want %v", tc.name, obs.LiveProcess, tc.want)
			}
		}
	})
}

func TestObserveWorkerActivity(t *testing.T) {
	m := observeTestMapping(observeTestInstance(t))
	cases := []struct {
		name   string
		status string
		job    sessionlist.JobState
		want   workerActivity
	}{
		{"idle", "", sessionlist.JobState{State: "done", Tempo: "idle"}, activityIdle},
		{"idle with an idle status", "idle", sessionlist.JobState{State: "done", Tempo: "idle"}, activityIdle},
		{"busy by the job state", "", sessionlist.JobState{State: "working", Tempo: "active"}, activityBusy},
		{"busy by the listing status over an idle job state", "busy", sessionlist.JobState{State: "done", Tempo: "idle"}, activityBusy},
		{"awaiting input before the listing status", "busy", sessionlist.JobState{State: "done", Tempo: "idle", Needs: "an answer"}, activityAwaitingInput},
		{"attached", "", sessionlist.JobState{State: "blocked", Tempo: "idle"}, activityAttached},
		{"a status that is neither busy nor idle", "compacting", sessionlist.JobState{State: "working", Tempo: "active"}, activityUnknownStatus},
		{"a job state that reads as nothing known", "", sessionlist.JobState{State: "done"}, activityUnrecognized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.job.SessionID = observeTestSID
			rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID, Status: tc.status}}
			obs := observeWorker(rows, jobStateRead{State: tc.job}, m)
			if obs.Activity != tc.want {
				t.Errorf("Activity = %d, want %d", obs.Activity, tc.want)
			}
		})
	}
}

func TestObserveWorkerJobState(t *testing.T) {
	m := observeTestMapping(observeTestInstance(t))
	rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID}}

	t.Run("readable", func(t *testing.T) {
		obs := observeWorker(rows, observeIdleJob(), m)
		if obs.JobStateKind != jobStateReadable || obs.JobStateErr != nil || !obs.JobActivity.Readable || obs.JobStopped {
			t.Errorf("observation = %+v, want a readable job state that isn't stopped", obs)
		}
	})
	t.Run("missing", func(t *testing.T) {
		err := fmt.Errorf("no Claude Code job entry for session %s: %w", observeTestSID, fs.ErrNotExist)
		obs := observeWorker(rows, jobStateRead{Err: err}, m)
		if obs.JobStateKind != jobStateMissing || obs.JobStateErr != err || obs.Activity != activityUnread {
			t.Errorf("observation = %+v, want a missing job state and no activity", obs)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		err := errors.New("state.json is not a valid job state")
		obs := observeWorker(rows, jobStateRead{Err: err}, m)
		if obs.JobStateKind != jobStateUnreadable || obs.JobStateErr != err || obs.Activity != activityUnread || obs.JobActivity.Readable {
			t.Errorf("observation = %+v, want an unreadable job state and no activity", obs)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		obs := observeWorker(rows, jobStateRead{State: sessionlist.JobState{SessionID: observeTestSID, State: "stopped"}}, m)
		if obs.JobStateKind != jobStateReadable || !obs.JobStopped {
			t.Errorf("observation = %+v, want a readable job state that reads stopped", obs)
		}
	})
}

func TestObserveWorkerStrays(t *testing.T) {
	inst := observeTestInstance(t)
	sub := filepath.Join(inst, "repo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := observeTestInstance(t)
	rows := []removalpass.ClaudeSessionRow{
		{ID: observeTestShort, SessionID: observeTestSID, Cwd: inst},
		{ID: observeTestStrayID, SessionID: observeTestOtherSID, Cwd: sub},
		{ID: "d4444444", SessionID: "d4444444-4444-4444-8444-444444444444", Cwd: elsewhere},
	}
	obs := observeWorker(rows, observeIdleJob(), observeTestMapping(inst))
	if len(obs.Strays) != 1 || obs.Strays[0].ID != observeTestStrayID {
		t.Errorf("Strays = %+v, want only %s", obs.Strays, observeTestStrayID)
	}
}

// observeTestRun is a CLI retask run over a job store in a temporary
// directory, enough to call classify. It returns the run and the job store.
func observeTestRun(t *testing.T, inst string, interrupt bool) (*retaskRun, string) {
	t.Helper()
	jobs := t.TempDir()
	root := t.TempDir()
	r := &retaskRun{
		ctx:     context.Background(),
		v:       workerView{SessionID: observeTestSID, ShortID: observeTestShort, InstancePath: inst, Root: root},
		c:       retaskCaller{Kind: retaskCallerCLI, Interrupt: interrupt},
		target:  observeTestTarget,
		jobsDir: jobs,
		// A transcript whose last turn ended cleanly, so the person-prompt
		// guard passes unless a test writes another.
		transcript: writeObserveTranscript(t, tAssistantEnd("claude-opus-5-5")),
	}
	return r, jobs
}

// writeObserveTranscript writes lines as a transcript in a fresh directory
// and returns its path.
func writeObserveTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), observeTestSID+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// writeObserveJob writes body as the observed session's job state in jobs.
func writeObserveJob(t *testing.T, jobs, body string) {
	t.Helper()
	dir := filepath.Join(jobs, observeTestShort)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// observeJobBody is a job state file for the observed session with the given
// extra fields.
func observeJobBody(fields string) string {
	return `{"sessionId":"` + observeTestSID + `",` + fields + `}`
}

// assertRetaskRefusal checks that err is retask's refusal of the test target
// in state with exactly detail.
func assertRetaskRefusal(t *testing.T, err error, state, detail string) {
	t.Helper()
	var wr *workerRefusal
	if !errors.As(err, &wr) {
		t.Fatalf("error = %v, want a retask refusal", err)
	}
	if wr.Verb != verbRetask || wr.Target != observeTestTarget {
		t.Errorf("refusal names %s %q, want %s %q", wr.Verb, wr.Target, verbRetask, observeTestTarget)
	}
	if wr.State != state {
		t.Errorf("state = %q, want %q", wr.State, state)
	}
	if wr.Detail != detail {
		t.Errorf("detail = %q\nwant      %q", wr.Detail, detail)
	}
}

// TestRetaskClassifyRefusals feeds classify one input per refusal, in the
// order the policy checks them. Where it matters, an input also meets a
// later refusal's condition, so a reordered check gives the wrong word.
func TestRetaskClassifyRefusals(t *testing.T) {
	sid, short := observeTestSID, observeTestShort
	idle := observeJobBody(`"state":"done","tempo":"idle"`)
	busy := observeJobBody(`"state":"working","tempo":"active"`)
	needs := observeJobBody(`"state":"done","tempo":"idle","needs":"an answer"`)
	unknown := observeJobBody(`"state":"done"`)
	busyNoProcess := fmt.Sprintf("the job state of session %s reads as in the middle of a turn, but Claude Code shows no running process for it. To wake it anyway, run niwa stop %s, then niwa retask %s <prompt>; if the session left a background shell running, neither command ends it", sid, observeTestTarget, observeTestTarget)
	listed := func(id string, pid int, status string) removalpass.ClaudeSessionRow {
		return removalpass.ClaudeSessionRow{ID: id, SessionID: sid, PID: pid, Status: status}
	}

	cases := []struct {
		name       string
		rows       []removalpass.ClaudeSessionRow
		job        string // empty writes no job state
		interrupt  bool
		state      string
		detail     string
		unreadable bool // detail is the job state read's own error
		stray      bool // a session rooted in the instance is listed too
	}{
		{
			name:   "shared short id before an unlisted session",
			rows:   []removalpass.ClaudeSessionRow{{ID: short, SessionID: observeTestOtherSID}},
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("Claude Code lists short id %s for a session other than %s, so a stop by that id could reach the wrong session", short, sid),
		},
		{
			name:   "unlisted with no job entry",
			state:  retaskJobEntryGone,
			detail: fmt.Sprintf("Claude Code no longer lists session %s; a worker whose job entry is gone is niwa resume's: niwa resume %s <prompt>", sid, observeTestTarget),
		},
		{
			name:   "unlisted with a job state",
			job:    idle,
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("Claude Code doesn't list session %s, but its job state is still there", sid),
		},
		{
			name:   "listed with no job state",
			rows:   []removalpass.ClaudeSessionRow{listed(short, 0, "")},
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("Claude Code lists session %s but holds no job state for it", sid),
		},
		{
			name:       "unreadable job state before a short-id mismatch",
			rows:       []removalpass.ClaudeSessionRow{listed("d4444444", 0, "")},
			job:        "{not json",
			state:      retaskStateUnknown,
			unreadable: true,
		},
		{
			name:   "short-id mismatch before awaiting input",
			rows:   []removalpass.ClaudeSessionRow{listed("d4444444", 42, "")},
			job:    needs,
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("Claude Code lists session %s under a short id other than the mapped %s", sid, short),
		},
		{
			name:   "unknown status before busy",
			rows:   []removalpass.ClaudeSessionRow{listed(short, 42, "compacting")},
			job:    busy,
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("Claude Code reports session %s as %s, which retask doesn't act on", sid, `"compacting"`),
		},
		{
			name:   "a job state that doesn't read as idle",
			rows:   []removalpass.ClaudeSessionRow{listed(short, 42, "")},
			job:    unknown,
			state:  retaskStateUnknown,
			detail: fmt.Sprintf("the job state of session %s doesn't read as idle", sid),
		},
		{
			name:   "busy before no process and strays",
			rows:   []removalpass.ClaudeSessionRow{listed(short, 0, "")},
			stray:  true,
			job:    busy,
			state:  retaskBusy,
			detail: busyNoProcess,
		},
		{
			name:      "busy without a process before strays",
			rows:      []removalpass.ClaudeSessionRow{listed(short, 0, "")},
			stray:     true,
			job:       busy,
			interrupt: true,
			state:     retaskStateUnknown,
			detail:    busyNoProcess,
		},
		{
			name:   "strays",
			rows:   []removalpass.ClaudeSessionRow{listed(short, 42, "")},
			stray:  true,
			job:    idle,
			state:  retaskStraySession,
			detail: fmt.Sprintf("another Claude Code session is rooted in the instance (%s); retask doesn't act on an instance holding a session it didn't dispatch, and leaves that session alone", observeTestStrayID),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := observeTestInstance(t)
			r, jobs := observeTestRun(t, inst, tc.interrupt)
			if tc.job != "" {
				writeObserveJob(t, jobs, tc.job)
			}
			detail := tc.detail
			if tc.unreadable {
				_, readErr := readJobStateChecked(jobs, sid)
				if readErr == nil || errors.Is(readErr, fs.ErrNotExist) {
					t.Fatalf("job state read = %v, want an unreadable job state", readErr)
				}
				detail = fmt.Sprintf("the job state of session %s can't be used: %v", sid, readErr)
			}
			rows := tc.rows
			if tc.stray {
				rows = append(rows, removalpass.ClaudeSessionRow{ID: observeTestStrayID, SessionID: observeTestOtherSID, Cwd: inst})
			}
			_, res, err := r.classify(rows)
			assertRetaskRefusal(t, err, tc.state, detail)
			if res.State != tc.state || res.Outcome != retaskRefused {
				t.Errorf("result = %+v, want refused in %s", res, tc.state)
			}
		})
	}
}

// TestRetaskClassifyActedStates checks the states retask acts on come out of
// classify, a worker waiting on a person among them: it is declined, never
// refused.
func TestRetaskClassifyActedStates(t *testing.T) {
	sid, short := observeTestSID, observeTestShort
	idle := observeJobBody(`"state":"done","tempo":"idle"`)
	busy := observeJobBody(`"state":"working","tempo":"active"`)
	needs := observeJobBody(`"state":"done","tempo":"idle","needs":"an answer"`)
	blocked := observeJobBody(`"state":"blocked","tempo":"idle"`)
	cases := []struct {
		name      string
		row       removalpass.ClaudeSessionRow
		job       string
		interrupt bool
		want      workerState
	}{
		{"busy with --interrupt", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42}, busy, true, liveBusy},
		{"busy by the listing status with --interrupt", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, Status: "busy"}, idle, true, liveBusy},
		{"idle with a process", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42, Status: "idle"}, idle, false, liveIdle},
		{"stopped with an entry", removalpass.ClaudeSessionRow{ID: short, SessionID: sid}, idle, false, stoppedWithEntry},
		{"a job state with needs", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42}, needs, false, liveWaiting},
		{"a job state that reads blocked", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42}, blocked, false, liveWaiting},
		{"a waiting row with a busy job state", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42, Status: "waiting"}, busy, false, liveWaiting},
		{"a waiting row with an idle job state", removalpass.ClaudeSessionRow{ID: short, SessionID: sid, PID: 42, Status: "waiting"}, idle, false, liveWaiting},
		{"needs on a stopped worker", removalpass.ClaudeSessionRow{ID: short, SessionID: sid}, needs, false, stoppedWithEntry},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, jobs := observeTestRun(t, observeTestInstance(t), tc.interrupt)
			writeObserveJob(t, jobs, tc.job)
			snap, _, err := r.classify([]removalpass.ClaudeSessionRow{tc.row})
			if err != nil {
				t.Fatalf("classify: %v", err)
			}
			if snap.State != tc.want {
				t.Errorf("state = %s, want %s", snap.State, tc.want)
			}
			if snap.Row != tc.row || !snap.Activity.Readable {
				t.Errorf("snapshot row = %+v, activity = %+v, want the listed row and a readable activity", snap.Row, snap.Activity)
			}
		})
	}
}

// TestObserveWorkerStoppedJobState checks that a job state reading stopped is
// observed as stopped, and that retask classifies a worker stopped in place,
// with no live process, as one to wake (niwa#602): the job state Claude Code
// leaves after a stop (state stopped, tempo idle) is no longer refused as
// state-unknown.
func TestObserveWorkerStoppedJobState(t *testing.T) {
	inst := observeTestInstance(t)
	r, jobs := observeTestRun(t, inst, false)
	writeObserveJob(t, jobs, observeJobBody(`"state":"stopped","tempo":"idle"`))
	rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID}}

	js, err := readJobStateChecked(jobs, observeTestSID)
	obs := observeWorker(rows, jobStateRead{State: js, Err: err}, observeTestMapping(inst))
	if obs.JobStateKind != jobStateReadable || !obs.JobStopped {
		t.Fatalf("observation = %+v, want a readable job state that reads stopped", obs)
	}

	snap, _, cerr := r.classify(rows)
	if cerr != nil {
		t.Fatalf("classify: %v", cerr)
	}
	if snap.State != stoppedWithEntry {
		t.Errorf("state = %s, want %s", snap.State, stoppedWithEntry)
	}
}

// TestObserveWorkerStoppedJobStateWithProcess checks that a job state reading
// stopped while the listing still shows a live process is not taken for a
// worker stopped in place: the stop hasn't settled, so retask refuses.
func TestObserveWorkerStoppedJobStateWithProcess(t *testing.T) {
	r, jobs := observeTestRun(t, observeTestInstance(t), false)
	writeObserveJob(t, jobs, observeJobBody(`"state":"stopped","tempo":"idle"`))
	rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID, PID: 42}}
	_, _, cerr := r.classify(rows)
	assertRetaskRefusal(t, cerr, retaskStateUnknown, fmt.Sprintf("the job state of session %s doesn't read as idle", observeTestSID))
}

// listAnswer is one answer of a scripted listing.
type listAnswer struct {
	rows []removalpass.ClaudeSessionRow
	err  error
}

// scriptedListing answers each call with the next answer, repeating the last
// one, and counts the calls.
func scriptedListing(answers ...listAnswer) (func(context.Context) ([]removalpass.ClaudeSessionRow, error), *int) {
	calls := 0
	return func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		a := answers[min(calls, len(answers)-1)]
		calls++
		return a.rows, a.err
	}, &calls
}

func TestWaitSessionStopped(t *testing.T) {
	sid, short := observeTestSID, observeTestShort
	running := listAnswer{rows: []removalpass.ClaudeSessionRow{{ID: short, SessionID: sid, PID: 42}}}
	settled := listAnswer{rows: []removalpass.ClaudeSessionRow{{ID: short, SessionID: sid}}}
	moved := listAnswer{rows: []removalpass.ClaudeSessionRow{{ID: "d4444444", SessionID: sid}}}
	gone := listAnswer{}
	failed := listAnswer{err: errors.New("listing failed")}

	cases := []struct {
		name      string
		answers   []listAnswer
		bound     time.Duration
		want      waitResult
		wantCalls int // 0 checks at least two calls
	}{
		{"settled", []listAnswer{running, settled}, time.Minute, waitSettled, 2},
		// The stop command and the job state can read stopped while the
		// listing still shows the session's pid. The settle reads only the
		// listing, so it keeps waiting until the pid is gone: a wake sent in
		// that gap would start a copy instead of waking the session.
		{"pid still live after the stop reads stopped", []listAnswer{running, running, running, settled}, time.Minute, waitSettled, 4},
		{"gone", []listAnswer{running, gone}, time.Minute, waitGone, 2},
		{"short id changed", []listAnswer{running, moved}, time.Minute, waitGone, 2},
		{"listing error then settled", []listAnswer{failed, settled}, time.Minute, waitSettled, 2},
		{"timeout", []listAnswer{running}, 20 * time.Millisecond, waitTimedOut, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list, calls := scriptedListing(tc.answers...)
			got := waitSessionStopped(context.Background(), list, sid, short, tc.bound, time.Millisecond)
			if got != tc.want {
				t.Errorf("waitSessionStopped = %d, want %d", got, tc.want)
			}
			switch {
			case tc.wantCalls > 0 && *calls != tc.wantCalls:
				t.Errorf("listed %d times, want %d", *calls, tc.wantCalls)
			case tc.wantCalls == 0 && *calls < 2:
				t.Errorf("listed %d times, want at least 2 before the bound passed", *calls)
			}
		})
	}

	t.Run("context ended", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		list, calls := scriptedListing(running)
		if got := waitSessionStopped(ctx, list, sid, short, time.Minute, time.Minute); got != waitTimedOut {
			t.Errorf("waitSessionStopped = %d, want %d", got, waitTimedOut)
		}
		if *calls != 1 {
			t.Errorf("listed %d times, want 1", *calls)
		}
	})
}

// TestRetaskWaitStoppedUsesSeam checks that retask's method waits through
// the listing seam with retask's settle bound.
func TestRetaskWaitStoppedUsesSeam(t *testing.T) {
	shortenRetaskBounds(t, 20*time.Millisecond, 20*time.Millisecond)
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })

	running := listAnswer{rows: []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID, PID: 42}}}
	settled := listAnswer{rows: []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID}}}
	r := &retaskRun{ctx: context.Background()}

	list, calls := scriptedListing(running, settled)
	removalpass.ListClaudeSessionsFunc = list
	if got := r.waitStopped(observeTestSID, observeTestShort); got != waitSettled || *calls != 2 {
		t.Errorf("waitStopped = %d after %d listings, want %d after 2", got, *calls, waitSettled)
	}

	list, _ = scriptedListing(running)
	removalpass.ListClaudeSessionsFunc = list
	if got := r.waitStopped(observeTestSID, observeTestShort); got != waitTimedOut {
		t.Errorf("waitStopped = %d, want %d once the settle bound passes", got, waitTimedOut)
	}
}
