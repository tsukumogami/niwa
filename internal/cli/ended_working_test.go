package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The tests of a session whose turn is over while its job state still reads
// working (niwa#1136). It is idle only when the job state otherwise says the
// turn ended and Claude Code's listing says the same of a running process.

// endedWorkingJob is that job state.
const endedWorkingJob = `"state":"working","tempo":"idle","inFlight":{"tasks":0,"queued":0,"kinds":[]}`

// endedWorking gives a stub session that job state, with a real process behind
// its idle row.
func endedWorking(s *claudestub.Session) {
	s.Status, s.State, s.Tempo = "idle", "working", "idle"
	s.NothingInFlight, s.Process = true, true
}

func endedWorkingWorker(_ *retaskFixture, s *retaskSetup) { endedWorking(s.Session) }

func endedWorkingReview(_ *watchContinueFixture, s *watchContinueSetup) { endedWorking(&s.Session) }

// beforeListing calls fn right before the nth listing is read.
func beforeListing(t *testing.T, n int, fn func()) {
	t.Helper()
	prev, calls := removalpass.ListClaudeSessionsFunc, 0
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		calls++
		if calls == n {
			fn()
		}
		return prev(ctx)
	}
}

// decodeActivity is the activity niwa reads from a job state body.
func decodeActivity(t *testing.T, fields string) watch.JobActivity {
	t.Helper()
	var js sessionlist.JobState
	if err := json.Unmarshal([]byte(observeJobBody(fields)), &js); err != nil {
		t.Fatal(err)
	}
	return jobActivityFromState(js)
}

// noProcessPID is the pid of no process: above any pid_max.
const noProcessPID = 2000004242

// TestActivityOfEndedWorking: each signal that disagrees, alone, keeps the
// session from reading as idle, both through activityOf and through the review
// checks' reviewSessionIdle.
func TestActivityOfEndedWorking(t *testing.T) {
	live := os.Getpid()
	for _, tc := range []struct {
		name   string
		status string
		pid    int
		job    string
		want   workerActivity
	}{
		{"every signal agrees", "idle", live, endedWorkingJob, activityIdle},

		{"status busy", "busy", live, endedWorkingJob, activityBusy},
		{"status shell", "shell", live, endedWorkingJob, activityUnknownStatus},
		{"status waiting", "waiting", live, endedWorkingJob, activityAwaitingInput},
		{"status unknown to niwa", "compacting", live, endedWorkingJob, activityUnknownStatus},
		{"no status", "", live, endedWorkingJob, activityBusy},
		{"no pid", "idle", 0, endedWorkingJob, activityBusy},
		{"a pid with no process", "idle", noProcessPID, endedWorkingJob, activityBusy},

		{"tempo active", "idle", live, `"state":"working","tempo":"active","inFlight":{"tasks":0,"queued":0}`, activityBusy},
		{"tempo blocked", "idle", live, `"state":"working","tempo":"blocked","inFlight":{"tasks":0,"queued":0}`, activityAttached},
		{"no tempo", "idle", live, `"state":"working","inFlight":{"tasks":0,"queued":0}`, activityBusy},
		{"a task", "idle", live, `"state":"working","tempo":"idle","inFlight":{"tasks":1,"queued":0,"kinds":["local_bash"]}`, activityBusy},
		{"a queued message", "idle", live, `"state":"working","tempo":"idle","inFlight":{"tasks":0,"queued":1}`, activityBusy},
		{"no queued count", "idle", live, `"state":"working","tempo":"idle","inFlight":{"tasks":0}`, activityBusy},
		{"no inFlight", "idle", live, `"state":"working","tempo":"idle"`, activityBusy},
		{"needs", "idle", live, endedWorkingJob + `,"needs":"an answer"`, activityAwaitingInput},
		{"a block", "idle", live, endedWorkingJob + `,"block":{"questions":[]}`, activityAwaitingInput},
		{"a question in prose", "idle", live, endedWorkingJob + `,"needsAsk":{"text":"?"}`, activityBusy},

		// A null needsAsk is no question.
		{"a null needsAsk", "idle", live, endedWorkingJob + `,"needsAsk":null`, activityIdle},
		// The rule for a worker whose only task is a timer is as it was: the
		// job state alone answers, with no process needed.
		{"only a timer, no process", "", 0, `"state":"working","tempo":"idle","inFlight":{"tasks":1,"kinds":["session_cron"]}`, activityIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			act := decodeActivity(t, tc.job)
			row := removalpass.ClaudeSessionRow{ID: observeTestShort, SessionID: observeTestSID, PID: tc.pid, Status: tc.status}
			if got := activityOf(row, act); got != tc.want {
				t.Errorf("activityOf = %d, want %d", got, tc.want)
			}
			if got := reviewSessionIdle(act, func() removalpass.ClaudeSessionRow { return row }); got != (tc.want == activityIdle) {
				t.Errorf("reviewSessionIdle = %v, want %v", got, tc.want == activityIdle)
			}
		})
	}

	t.Run("not listed", func(t *testing.T) {
		if reviewSessionIdle(decodeActivity(t, endedWorkingJob), func() removalpass.ClaudeSessionRow { return removalpass.ClaudeSessionRow{} }) {
			t.Error("a session with no row of its own reads as idle")
		}
	})
	t.Run("unreadable job state", func(t *testing.T) {
		act := decodeActivity(t, endedWorkingJob)
		act.Readable = false
		if got := activityOf(removalpass.ClaudeSessionRow{PID: live, Status: "idle"}, act); got == activityIdle {
			t.Error("an unreadable job state reads as idle")
		}
	})
}

// TestReviewSessionIdleListsOnlyWhenNeeded: a job state that settles the
// answer by itself costs no listing, and a pass that needs one takes it once.
func TestReviewSessionIdleListsOnlyWhenNeeded(t *testing.T) {
	list, calls := scriptedListing(listAnswer{rows: []removalpass.ClaudeSessionRow{
		{ID: observeTestShort, SessionID: observeTestSID, PID: os.Getpid(), Status: "idle"},
	}})
	prev := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = list
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })

	rows := newSessionRows(t.Context(), t.TempDir())
	rowOf := func(sid string) func() removalpass.ClaudeSessionRow {
		return func() removalpass.ClaudeSessionRow { return rows.row(sid) }
	}
	if !reviewSessionIdle(decodeActivity(t, `"state":"done","tempo":"idle"`), rowOf(observeTestSID)) {
		t.Error("a done, idle job state doesn't read as idle")
	}
	if reviewSessionIdle(decodeActivity(t, `"state":"working","tempo":"active"`), rowOf(observeTestSID)) {
		t.Error("a busy job state reads as idle")
	}
	if *calls != 0 {
		t.Fatalf("%d listings for job states that need none", *calls)
	}
	if !reviewSessionIdle(decodeActivity(t, endedWorkingJob), rowOf(observeTestSID)) {
		t.Error("a session whose turn is over doesn't read as idle")
	}
	// Another session's row never answers for this one.
	if reviewSessionIdle(decodeActivity(t, endedWorkingJob), rowOf(observeTestOtherSID)) {
		t.Error("a session that isn't listed reads as idle")
	}
	if *calls != 1 {
		t.Errorf("%d listings, want 1 for the pass", *calls)
	}

	t.Run("a listing that fails", func(t *testing.T) {
		removalpass.ListClaudeSessionsFunc, _ = scriptedListing(listAnswer{err: errors.New("listing failed")})
		rows := newSessionRows(t.Context(), t.TempDir())
		if reviewSessionIdle(decodeActivity(t, endedWorkingJob), func() removalpass.ClaudeSessionRow { return rows.row(observeTestSID) }) {
			t.Error("a session reads as idle over a listing that failed")
		}
	})
}

// TestRetaskClassifyEndedWorking: the transcript has a say too. A call with no
// result keeps the session busy, and one that waits on a person makes it
// waiting; a transcript that can't be read decides nothing.
func TestRetaskClassifyEndedWorking(t *testing.T) {
	const model = "claude-opus-5-5"
	row := removalpass.ClaudeSessionRow{ID: observeTestShort, SessionID: observeTestSID, PID: os.Getpid(), Status: "idle"}
	for _, tc := range []struct {
		name  string
		lines []string // nil removes the transcript
		want  workerState
		busy  bool
	}{
		{name: "the turn ended", lines: []string{tAssistantEnd(model)}, want: liveIdle},
		{name: "an open tool call", lines: []string{tUserPrompt("task"), tToolUse(model, "toolu_1", "Bash")}, busy: true},
		{name: "an open question", lines: []string{tUserPrompt("task"), tToolUse(model, "toolu_1", "AskUserQuestion")}, want: liveWaiting},
		{name: "no transcript", want: liveIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, jobs := observeTestRun(t, observeTestInstance(t), false)
			writeObserveJob(t, jobs, observeJobBody(endedWorkingJob))
			r.transcript = writeObserveTranscript(t, tc.lines...)
			if tc.lines == nil {
				if err := os.Remove(r.transcript); err != nil {
					t.Fatal(err)
				}
			}
			snap, res, err := r.classify([]removalpass.ClaudeSessionRow{row})
			if tc.busy {
				if err == nil || res.State != retaskBusy {
					t.Fatalf("classify = %+v, %v; want refused %s", res, err, retaskBusy)
				}
				return
			}
			if err != nil {
				t.Fatalf("classify: %v", err)
			}
			if snap.State != tc.want {
				t.Errorf("state = %s, want %s", snap.State, tc.want)
			}
		})
	}
}

// TestRetaskEndedWorking: retask hands such a worker its next task, for a
// person and for the session watcher alike: one stop, one wake in place.
func TestRetaskEndedWorking(t *testing.T) {
	check := func(t *testing.T, rf *retaskFixture) {
		t.Helper()
		if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 1 || rms != 0 || wakes != 1 {
			t.Errorf("%d stop, %d rm and %d wake calls, want 1, 0 and 1", stops, rms, wakes)
		}
	}
	t.Run("cli", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		check(t, rf)
	})
	t.Run("observe", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		res, err := retaskCore(context.Background(), observeView(t, rf), observeCaller())
		if err != nil || res.Outcome != retaskDelivered {
			t.Fatalf("core = %+v, %v; want delivered", res, err)
		}
		check(t, rf)
	})
}

// TestRetaskRechecksBeforeStop: a turn that starts after retask's first read
// isn't interrupted, and a session that changed in any other way isn't
// stopped either. It holds for a worker that reads done as well.
func TestRetaskRechecksBeforeStop(t *testing.T) {
	setAlive := func(status string) func(*testing.T, *retaskFixture) {
		return func(t *testing.T, rf *retaskFixture) {
			if err := rf.stub.SetAlive(retaskTestShort, true, status); err != nil {
				t.Error(err)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		mod    func(*retaskFixture, *retaskSetup)
		change func(*testing.T, *retaskFixture)
		word   string
	}{
		{"the row turns busy", endedWorkingWorker, setAlive("busy"), retaskBusy},
		{"a done worker's row turns busy", nil, setAlive("busy"), retaskBusy},
		{"the row turns unknown", endedWorkingWorker, setAlive("shell"), retaskStateUnknown},
		{"the row starts waiting", endedWorkingWorker, setAlive("waiting"), retaskStateUnknown},
		{"a message is queued", endedWorkingWorker, func(t *testing.T, rf *retaskFixture) {
			writeJob(t, rf, map[string]any{
				"sessionId": resumeTestSessionID, "state": "working", "tempo": "idle",
				"inFlight": map[string]any{"tasks": 0, "queued": 1}, "respawnFlags": recordRespawn(rf.rec),
			})
		}, retaskBusy},
		{"a call opens in the transcript", endedWorkingWorker, func(t *testing.T, rf *retaskFixture) {
			rf.writeTranscriptLines(t, tUserPrompt("task"), tToolUse("claude-opus-5-5", "toolu_1", "Bash"))
		}, retaskBusy},
		{"the process goes away", endedWorkingWorker, func(t *testing.T, rf *retaskFixture) {
			if err := rf.stub.SetAlive(retaskTestShort, false, ""); err != nil {
				t.Error(err)
			}
		}, retaskBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, tc.mod)
			beforeListing(t, 2, func() { tc.change(t, rf) })
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, tc.word)
			if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
				t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
			}
		})
	}

	t.Run("another process under the same pid", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		prev := observeWorkerProcessFunc
		t.Cleanup(func() { observeWorkerProcessFunc = prev })
		moved := false
		observeWorkerProcessFunc = func(pid int) workerProcess {
			p := prev(pid)
			if moved && p.pid > 0 {
				p.start++
			}
			return p
		}
		beforeListing(t, 2, func() { moved = true })
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
		if !strings.Contains(msg, "changed while retask was checking it") {
			t.Errorf("refusal %q doesn't say the session changed", msg)
		}
		if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
			t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
		}
	})

	t.Run("the second listing fails", func(t *testing.T) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		prev, calls := removalpass.ListClaudeSessionsFunc, 0
		t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
		removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
			calls++
			if calls == 2 {
				return nil, errors.New("listing failed")
			}
			return prev(ctx)
		}
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
		if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
			t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
		}
	})
}

// TestReviewFollowup_EndedWorking: a review whose turn ended this way takes a
// follow-up, and one whose next turn starts in between is refused untouched.
func TestReviewFollowup_EndedWorking(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		f := newFollowupFixture(t, true, endedWorkingReview)
		if _, stderr, err := f.followup(t, false, false); err != nil {
			t.Fatalf("follow-up: %v\n%s", err, stderr)
		}
		if stops, rms, wakes := actionCount(f.calls(t)); stops != 1 || rms != 0 || wakes != 1 {
			t.Errorf("%d stop, %d rm and %d wake calls, want 1, 0 and 1", stops, rms, wakes)
		}
	})
	t.Run("a turn starts in between", func(t *testing.T) {
		f := newFollowupFixture(t, true, endedWorkingReview)
		beforeListing(t, 2, func() {
			if err := f.stub.SetAlive(watchCharShortID, true, "busy"); err != nil {
				t.Error(err)
			}
		})
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskReviewWorking, before)
	})
}

// TestContinueReview_EndedWorking: the sweep nominates such a review, the
// continuation delivers to it, and a turn that starts in between defers it.
func TestContinueReview_EndedWorking(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		p := newWatchPassFixture(t, true, func(f *watchContinueFixture, s *watchContinueSetup) { endedWorkingReview(f, s) })
		_, continuable, err := liveStagedSessions(t.Context(), p.root, p.plan.sandbox)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := continuable[watch.HandledIdentity("acme", "widget", 7)]; !ok {
			t.Fatal("the sweep didn't nominate the review")
		}
		if recordContinuable(defaultJobsDir(), p.loadRecord(t), timeNow(), p.plan.sandbox, nil) {
			t.Error("the review is nominated without a listing to agree")
		}
		out, err := p.pass(t)
		p.assertDelivered(t, out, err, 1, watchCharHeadSHA)
	})
	t.Run("a turn starts in between", func(t *testing.T) {
		f := newWatchContinueFixture(t, true, endedWorkingReview)
		beforeListing(t, 2, func() {
			if err := f.stub.SetAlive(watchCharShortID, true, "busy"); err != nil {
				t.Error(err)
			}
		})
		before := f.recordBytes(t)
		out, _, err := f.run(t)
		if err != nil {
			t.Fatalf("continueReview: %v", err)
		}
		assertDeferLine(t, out, retaskBusy)
		f.assertNothingDone(t, before)
	})
}

// TestReviewFactsEndedWorking: a review with a draft counts as finished once
// the listing agrees its turn is over, and not before. The need of a finished
// review on an old koto is what shows it.
func TestReviewFactsEndedWorking(t *testing.T) {
	jobsDir, inst := t.TempDir(), t.TempDir()
	stubReviewKoto(t, false)
	writeReviewDraft(t, inst, "LGTM", time.Now())
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	need := func(status string, job map[string]any) string {
		writeJobStateFile(t, jobsDir, testConvID[:8], testConvID, inst, job)
		removalpass.ListClaudeSessionsFunc, _ = scriptedListing(listAnswer{rows: []removalpass.ClaudeSessionRow{
			{ID: testConvID[:8], SessionID: testConvID, PID: os.Getpid(), Status: status},
		}})
		got, _ := watch.RecordNeed(newReviewFactsPass(t.Context(), t.TempDir(), jobsDir).apply(reviewRowRecord(inst), ""))
		return got
	}
	ended := map[string]any{"state": "working", "tempo": "idle", "inFlight": map[string]any{"tasks": 0, "queued": 0}}
	done := need("idle", map[string]any{"state": "done", "tempo": "idle"})
	if done == watch.NeedNone {
		t.Fatal("precondition: an idle review with a finished draft must need something")
	}
	if got := need("idle", ended); got != done {
		t.Errorf("need = %q, want %q as for a review that reads done", got, done)
	}
	if got := need("busy", ended); got != watch.NeedNone {
		t.Errorf("need while the row reads busy = %q, want none", got)
	}
}
