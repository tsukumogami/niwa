package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// newLeftoverFixture is a worker whose turn is over, whose process is gone and
// whose job state still counts helpers in flight, and the directory of Claude
// Code's process records beside it.
func newLeftoverFixture(t *testing.T) (*retaskFixture, string) {
	t.Helper()
	rf := newRetaskFixture(t, leftoverWorker)
	dir := claudeSessionsDir(t)
	rf.setJobFields(t, map[string]any{"inFlight": leftoverHelpers()})
	return rf, dir
}

// assertBusyWithNoProcess checks that err refuses the worker in word with the
// message for one that has no process: it names the step that works, and no
// --interrupt.
func assertBusyWithNoProcess(t *testing.T, err error, word string) {
	t.Helper()
	msg := assertRefusal(t, err, resumeTestInstance, word)
	for _, want := range []string{
		"Claude Code shows no running process",
		"niwa stop " + resumeTestInstance + ", then niwa retask " + resumeTestInstance,
		"background shell",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "--interrupt") {
		t.Errorf("refusal names --interrupt with no process to interrupt: %s", msg)
	}
}

// assertOneWake checks that the stub was asked for one wake and nothing else.
func assertOneWake(t *testing.T, rf *retaskFixture) {
	t.Helper()
	calls := rf.stubCalls(t)
	if stops, rms, wakes := actionCount(calls); stops != 0 || rms != 0 || wakes != 1 {
		t.Errorf("%d stops, %d removals and %d wakes, want one wake alone:\n%s", stops, rms, wakes, claudestub.Quote(calls))
	}
}

// TestRetaskSetsAsideOnlyLeftoverHelpers: every condition for setting a count
// aside is needed. With any one of them missing the worker still reads busy,
// under that word, since a program may hold its message on it. With
// --interrupt the word is state-unknown, as before.
func TestRetaskSetsAsideOnlyLeftoverHelpers(t *testing.T) {
	inFlight := func(tasks int, queued any, kinds any) map[string]any {
		doc := map[string]any{"tasks": tasks}
		if queued != nil {
			doc["queued"] = queued
		}
		if kinds != nil {
			doc["kinds"] = kinds
		}
		return map[string]any{"inFlight": doc}
	}
	const teammate = "in_process_teammate"
	for _, c := range []struct {
		name   string
		fields map[string]any
		// asks leaves a question to a person open in the transcript.
		asks bool
		wake bool
	}{
		{name: "helpers alone", wake: true},
		{name: "helpers and a self-wake", fields: inFlight(3, 0, []string{"session_cron", teammate}), wake: true},

		{name: "a job that reads working", fields: map[string]any{"state": "working"}},
		{name: "a tempo that reads active", fields: map[string]any{"tempo": "active"}},
		{name: "a queued message", fields: inFlight(9, 1, []string{teammate})},
		{name: "no queued count", fields: inFlight(9, nil, []string{teammate})},
		{name: "a background shell beside the helpers", fields: inFlight(9, 0, []string{teammate, "local_bash"})},
		{name: "a background shell alone", fields: inFlight(1, 0, []string{"local_bash"})},
		{name: "a kind niwa doesn't know", fields: inFlight(9, 0, []string{teammate, "something_new"})},
		{name: "no kinds", fields: inFlight(9, 0, nil)},
		{name: "kinds that can't be read", fields: inFlight(9, 0, map[string]any{teammate: 9})},
		{name: "a question to a person still open", asks: true},
	} {
		for _, interrupt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, interrupt %v", c.name, interrupt), func(t *testing.T) {
				rf, _ := newLeftoverFixture(t)
				rf.setJobFields(t, c.fields)
				if c.asks {
					rf.writeTranscriptLines(t,
						`{"type":"assistant","uuid":"a-1","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_01ask","name":"AskUserQuestion","input":{}}]}}`)
				}
				run, word := rf.run, retaskBusy
				if interrupt {
					run, word = rf.runInterrupt, retaskStateUnknown
				}
				_, _, err := run(t, resumeTestInstance, retaskTestPrompt)
				if c.wake {
					if err != nil {
						t.Fatal(err)
					}
					assertOneWake(t, rf)
					return
				}
				assertBusyWithNoProcess(t, err, word)
				rf.assertNoAction(t)
			})
		}
	}
}

// TestLeftoverHelpersAreKeptWhenTheCallsCantBeRead: the open calls are what
// shows a question to a person that the job state doesn't. Unread, they leave
// the count standing, and the step the refusal names still works.
func TestLeftoverHelpersAreKeptWhenTheCallsCantBeRead(t *testing.T) {
	rf, _ := newLeftoverFixture(t)
	saved := readPendingCallsFunc
	t.Cleanup(func() { readPendingCallsFunc = saved })
	readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, sources.ErrPendingUnknown }
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertBusyWithNoProcess(t, err, retaskBusy)
	if want := "couldn't read which tool calls the session has open"; !strings.Contains(err.Error(), want) {
		t.Errorf("refusal doesn't say %q: %s", want, err)
	}
	rf.assertNoAction(t)
	stopThenRetask(t, rf)
}

// TestRetaskLeavesALiveWorkerWithHelpersBusy: with a process the count is the
// worker's own, so the worker is busy and --interrupt has a turn to stop.
func TestRetaskLeavesALiveWorkerWithHelpersBusy(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	claudeSessionsDir(t)
	rf.setJobFields(t, map[string]any{"state": "done", "tempo": "idle", "inFlight": leftoverHelpers()})
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if msg := assertRefusal(t, err, resumeTestInstance, retaskBusy); !strings.Contains(msg, "niwa retask --interrupt "+resumeTestInstance) {
		t.Errorf("refusal doesn't name --interrupt for a live worker: %s", msg)
	}
	rf.assertNoAction(t)
}

// TestLeftoverHelpersReadBusyToEveryoneElse: the observation the other
// commands read is as it was, with a process or without.
func TestLeftoverHelpersReadBusyToEveryoneElse(t *testing.T) {
	inst := observeTestInstance(t)
	_, jobs := observeTestRun(t, inst, false)
	writeObserveJob(t, jobs, observeJobBody(`"state":"done","tempo":"idle","inFlight":{"tasks":9,"queued":0,"kinds":["in_process_teammate"]}`))
	js, err := readJobStateChecked(jobs, observeTestSID)
	for _, pid := range []int{0, 42} {
		rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID, PID: pid}}
		if obs := observeWorker(rows, jobStateRead{State: js, Err: err}, observeTestMapping(inst)); obs.Activity != activityBusy {
			t.Errorf("pid %d: activity = %v, want busy", pid, obs.Activity)
		}
	}
}

// TestRetaskLooksForAProcessOfALeftoverWorker: the listing alone doesn't show
// that nothing runs the session. A process Claude Code recorded refuses the
// wake, and so does a look that can't tell; resume sends the caller to retask
// only where retask takes the worker.
func TestRetaskLooksForAProcessOfALeftoverWorker(t *testing.T) {
	me := os.Getpid()
	for _, c := range []struct {
		name  string
		setup func(*testing.T, string)
		// want is text the refusal holds; empty is a wake.
		want string
	}{
		{name: "no record", setup: func(*testing.T, string) {}},
		{name: "a record left by a process that ended", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, exitedPID(t), fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
		{name: "a running process", want: fmt.Sprintf("process %d still running", me), setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
		{name: "an unreadable record of a running process", want: "can't tell whether a process of it is still running", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, "{")
		}},
		{name: "no directory of records", want: "can't tell whether a process of it is still running", setup: func(t *testing.T, dir string) {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf, dir := newLeftoverFixture(t)
			c.setup(t, dir)
			_, _, rerr := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
			if rerr == nil {
				t.Fatal("resume took a session whose job entry is listed")
			}
			if sent := strings.Contains(rerr.Error(), "with niwa retask "+resumeTestInstance); sent != (c.want == "") {
				t.Errorf("resume sends the caller to retask: %v, and retask takes the worker: %v\n%v", sent, c.want == "", rerr)
			}
			rf.assertNoAction(t)

			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				assertOneWake(t, rf)
				return
			}
			msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
			if !strings.Contains(msg, c.want) || strings.Contains(msg, "reads failed") {
				t.Errorf("want a refusal that says %q, and nothing of a failed job: %s", c.want, msg)
			}
			rf.assertNoAction(t)
		})
	}
}

// TestNoWakeWhenALeftoverWorkerChangesLate: what retask read first has to hold
// right before the wake too.
func TestNoWakeWhenALeftoverWorkerChangesLate(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*testing.T, *retaskFixture, string)
		want   string
	}{
		{name: "nothing", change: func(*testing.T, *retaskFixture, string) {}},
		{name: "a turn started", want: "changed while retask was checking it", change: func(t *testing.T, rf *retaskFixture, _ string) {
			rf.setJobFields(t, map[string]any{"state": "working", "tempo": "active"})
		}},
		{name: "one helper fewer", want: "changed while retask was checking it", change: func(t *testing.T, rf *retaskFixture, _ string) {
			left := leftoverHelpers()
			left["tasks"] = 8
			rf.setJobFields(t, map[string]any{"inFlight": left})
		}},
		{name: "a process started", want: "still running it", change: func(t *testing.T, _ *retaskFixture, dir string) {
			writeProcessRecord(t, dir, os.Getpid(), fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf, dir := newLeftoverFixture(t)
			res, err := retaskCore(context.Background(), observeView(t, rf), retaskCaller{
				Kind: retaskCallerCLI, Prompt: retaskTestPrompt,
				PreWake: func(context.Context, workerSnapshot) error {
					c.change(t, rf, dir)
					return nil
				},
			})
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				assertOneWake(t, rf)
				return
			}
			if err == nil || res.State != retaskStateUnknown || !strings.Contains(err.Error(), c.want) {
				t.Errorf("refused %s: %v; want %s with %q", res.State, err, retaskStateUnknown, c.want)
			}
			rf.assertNoAction(t)
		})
	}
}

// newNotedFixture is a worker with no process whose job state reads as in the
// middle of a turn, and a stop note retask wrote. It returns the directory
// Claude Code's process records are read from too.
func newNotedFixture(t *testing.T) (*retaskFixture, string) {
	t.Helper()
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Alive, s.Session.Status = false, ""
		s.Session.State, s.Session.Tempo = "working", "active"
	})
	dir := claudeSessionsDir(t)
	if err := workspace.WriteStopNote(rf.root, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: "busy"}); err != nil {
		t.Fatal(err)
	}
	return rf, dir
}

// TestRetaskLooksForAProcessAfterAStopNote: the command looks for a running
// process before it wakes a worker with a stop note that still reads busy. A
// refusal says what it found and what to do next, which isn't another niwa
// stop, and resume sends nobody to a retask that would refuse.
func TestRetaskLooksForAProcessAfterAStopNote(t *testing.T) {
	me := os.Getpid()
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *retaskFixture, string)
		// want is text the refusal holds; none is a wake.
		want []string
	}{
		{name: "no record", setup: func(*testing.T, *retaskFixture, string) {}},
		{name: "a running process", want: []string{fmt.Sprintf("process %d still running", me), "once that process has ended"}, setup: func(t *testing.T, _ *retaskFixture, dir string) {
			writeProcessRecord(t, dir, me, fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
		{name: "an unreadable record of a running process", want: []string{"can't tell whether a process of it is still running", "once Claude Code's records of its processes can be read"}, setup: func(t *testing.T, _ *retaskFixture, dir string) {
			writeProcessRecord(t, dir, me, "{")
		}},
		{name: "no directory of records", want: []string{"can't tell whether a process of it is still running", "once Claude Code's records of its processes can be read"}, setup: func(t *testing.T, _ *retaskFixture, dir string) {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a running process and helpers counted", want: []string{fmt.Sprintf("process %d still running", me)}, setup: func(t *testing.T, rf *retaskFixture, dir string) {
			rf.setJobFields(t, map[string]any{"state": "done", "tempo": "idle", "inFlight": leftoverHelpers()})
			writeProcessRecord(t, dir, me, fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
	} {
		for _, interrupt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, interrupt %v", c.name, interrupt), func(t *testing.T) {
				rf, dir := newNotedFixture(t)
				c.setup(t, rf, dir)
				_, _, rerr := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
				if rerr == nil {
					t.Fatal("resume took a session whose job entry is listed")
				}
				if sent := strings.Contains(rerr.Error(), "with niwa retask "+resumeTestInstance); sent != (c.want == nil) {
					t.Errorf("resume sends the caller to retask: %v, and retask takes the worker: %v\n%v", sent, c.want == nil, rerr)
				}
				run := rf.run
				if interrupt {
					run = rf.runInterrupt
				}
				_, _, err := run(t, resumeTestInstance, retaskTestPrompt)
				if c.want == nil {
					if err != nil {
						t.Fatal(err)
					}
					assertOneWake(t, rf)
					return
				}
				msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
				for _, want := range c.want {
					if !strings.Contains(msg, want) {
						t.Errorf("refusal doesn't say %q: %s", want, msg)
					}
				}
				if strings.Contains(msg, "niwa stop") || strings.Contains(msg, "--interrupt") {
					t.Errorf("refusal sends the caller back to niwa stop or --interrupt: %s", msg)
				}
				rf.assertNoAction(t)
			})
		}
	}
}

// TestNoWakeWhenANotedWorkerChangesLate: a process or a turn that starts after
// the first read refuses the wake of a worker with a stop note too.
func TestNoWakeWhenANotedWorkerChangesLate(t *testing.T) {
	for _, c := range []struct {
		name, want string
		change     func(*testing.T, *retaskFixture, string)
	}{
		{name: "the job state changed", want: "changed while retask was checking it", change: func(t *testing.T, rf *retaskFixture, _ string) {
			rf.setJobFields(t, map[string]any{"inFlight": leftoverHelpers()})
		}},
		{name: "a process started", want: "still running it", change: func(t *testing.T, _ *retaskFixture, dir string) {
			writeProcessRecord(t, dir, os.Getpid(), fmt.Sprintf(`{"sessionId":%q}`, resumeTestSessionID))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf, dir := newNotedFixture(t)
			res, err := retaskCore(context.Background(), observeView(t, rf), retaskCaller{
				Kind: retaskCallerCLI, Prompt: retaskTestPrompt,
				PreWake: func(context.Context, workerSnapshot) error {
					c.change(t, rf, dir)
					return nil
				},
			})
			if err == nil || res.State != retaskStateUnknown || !strings.Contains(err.Error(), c.want) {
				t.Errorf("refused %s: %v; want %s with %q", res.State, err, retaskStateUnknown, c.want)
			}
			rf.assertNoAction(t)
		})
	}
}

// TestOwnWakesOfANotedWorkerAreUnchanged: the look after a stop note is the
// command's. A wake niwa makes by itself takes such a worker as it did.
func TestOwnWakesOfANotedWorkerAreUnchanged(t *testing.T) {
	for _, c := range []struct {
		kind string
		view func(*testing.T, *retaskFixture) workerView
	}{
		{kind: retaskCallerWatch, view: func(_ *testing.T, rf *retaskFixture) workerView { return ledgerWatchView(rf) }},
		{kind: retaskCallerObserve, view: observeView},
		{kind: retaskCallerWake, view: observeView},
		{kind: retaskCallerAuthorityChange, view: func(t *testing.T, rf *retaskFixture) workerView {
			writeChangedRecord(t, rf)
			return observeView(t, rf)
		}},
	} {
		t.Run(c.kind, func(t *testing.T) {
			rf, dir := newNotedFixture(t)
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if _, err := retaskCore(context.Background(), c.view(t, rf), retaskCaller{Kind: c.kind, Prompt: retaskTestPrompt}); err != nil {
				t.Fatal(err)
			}
			assertOneWake(t, rf)
		})
	}
}

// TestOnlyTheCommandWakesALeftoverWorker: no wake niwa makes by itself takes
// such a worker, the wake pass's among them. Each keeps the word it had.
func TestOnlyTheCommandWakesALeftoverWorker(t *testing.T) {
	for _, c := range []struct {
		kind string
		view func(*testing.T, *retaskFixture) workerView
	}{
		{kind: retaskCallerWatch, view: func(_ *testing.T, rf *retaskFixture) workerView { return ledgerWatchView(rf) }},
		{kind: retaskCallerObserve, view: observeView},
		{kind: retaskCallerWake, view: observeView},
		{kind: retaskCallerAuthorityChange, view: func(t *testing.T, rf *retaskFixture) workerView {
			writeChangedRecord(t, rf)
			return observeView(t, rf)
		}},
	} {
		t.Run(c.kind, func(t *testing.T) {
			rf, _ := newLeftoverFixture(t)
			res, err := retaskCore(context.Background(), c.view(t, rf), retaskCaller{Kind: c.kind, Prompt: retaskTestPrompt})
			if err == nil || res.State != retaskBusy {
				t.Errorf("state %q, err %v; want a refusal as %s", res.State, err, retaskBusy)
			}
			rf.assertNoAction(t)
		})
	}
	t.Run(retaskCallerReviewFollowup, func(t *testing.T) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Alive, s.Session.Status = false, ""
			s.Session.State, s.Session.Tempo = "done", "idle"
		})
		if err := f.stub.SetHelpersLeft(f.loadRecord(t).ShortID, 9); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(statusRecordsDirBeside(defaultJobsDir()), 0o700); err != nil {
			t.Fatal(err)
		}
		view := reviewFollowupView(reviewMatch{Root: f.root, Record: f.loadRecord(t)})
		res, err := retaskCore(context.Background(), view, retaskCaller{Kind: retaskCallerReviewFollowup, Prompt: retaskTestPrompt})
		if err == nil || res.State != retaskReviewWorking {
			t.Errorf("state %q, err %v; want a refusal as %s", res.State, err, retaskReviewWorking)
		}
		if stops, rms, wakes := actionCount(f.calls(t)); stops+rms+wakes != 0 {
			t.Errorf("%d stops, %d removals and %d wakes, want none", stops, rms, wakes)
		}
	})
}

// TestPendingNoticeNamesInterruptOnlyWithAProcess: the line niwa authority
// change ends on takes from the refused wake whether there is a turn to stop.
// Without one it names what does wake the worker: niwa retask alone when only
// helpers are left, and niwa stop first for any other count.
func TestPendingNoticeNamesInterruptOnlyWithAProcess(t *testing.T) {
	for _, c := range []struct {
		name        string
		live, shell bool
	}{
		{name: "helpers left, no process"},
		{name: "a shell counted, no process", shell: true},
		{name: "a live process", live: true},
	} {
		live := c.live
		t.Run(c.name, func(t *testing.T) {
			rf, _ := newLeftoverFixture(t)
			if c.shell {
				rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 1, "queued": 0, "kinds": []string{"local_bash"}}})
			}
			if live {
				if err := rf.stub.SetAlive(retaskTestShort, true, "idle"); err != nil {
					t.Fatal(err)
				}
			}
			writeChangedRecord(t, rf)
			_, werr := authorityChangeWake(context.Background(), rf.root, resumeTestSessionID)
			if werr == nil {
				t.Fatal("the busy worker was woken")
			}
			line := noticePendingExit(resumeTestSessionID, werr).Error()
			if !strings.Contains(line, "wasn't told (busy)") {
				t.Errorf("the line doesn't say busy: %s", line)
			}
			if got := strings.Contains(line, "--interrupt"); got != live {
				t.Errorf("names --interrupt: %v, want %v: %s", got, live, line)
			}
			alone, first := "run niwa retask "+resumeTestSessionID, "run niwa stop "+resumeTestSessionID+", then niwa retask "+resumeTestSessionID
			if got, want := strings.Contains(line, alone), !live && !c.shell; got != want {
				t.Errorf("names niwa retask alone: %v, want %v: %s", got, want, line)
			}
			if got := strings.Contains(line, first); got != c.shell {
				t.Errorf("names niwa stop, then niwa retask: %v, want %v: %s", got, c.shell, line)
			}
			rf.assertNoAction(t)
		})
	}
}

// TestTheStepForABusyWorkerWithNoProcessWorks: the refusal names niwa stop,
// then niwa retask. The stop leaves its note on a worker with no process, and
// with that note retask wakes the worker it refused.
func TestTheStepForABusyWorkerWithNoProcessWorks(t *testing.T) {
	rf, _ := newLeftoverFixture(t)
	rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 1, "queued": 0, "kinds": []string{"local_bash"}}})
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertBusyWithNoProcess(t, err, retaskBusy)
	stopThenRetask(t, rf)
}

// stopThenRetask follows the refusal's advice: niwa stop, then niwa retask,
// which has to wake the worker once.
func stopThenRetask(t *testing.T, rf *retaskFixture) {
	t.Helper()
	probeRegistry(t, probeEntry("ws", rf.root))
	savedPlace := stopPlace
	t.Cleanup(func() { stopPlace = savedPlace })
	stopPlace = func(string) attribution.Attribution { return testPerson }
	if _, err := runStopCommand(t, "--workspace", rf.root, resumeTestInstance); err != nil {
		t.Fatalf("niwa stop: %v", err)
	}
	if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask after niwa stop: %v", err)
	}
	assertOneWake(t, rf)
}

// TestRetaskWakeWithAnotherIDAndANote: Claude Code can print a note on a wake
// that continued the session, while it lists that session under another id for
// a moment. The wake counts as delivered, and nothing is stopped or removed.
//
// The check after a wake stops and removes a copy. A worker with leftover
// helpers now reaches that check too, so this holds that it takes neither the
// note nor the passing id for a copy and ends the session it just woke.
func TestRetaskWakeWithAnotherIDAndANote(t *testing.T) {
	for _, w := range []struct {
		name string
		mod  func(*retaskFixture, *retaskSetup)
		left bool
	}{
		{name: "helpers left", mod: leftoverWorker, left: true},
		{name: "stopped", mod: stoppedInPlace},
	} {
		t.Run(w.name, func(t *testing.T) {
			rf := newRetaskFixture(t, w.mod)
			claudeSessionsDir(t)
			if w.left {
				rf.setJobFields(t, map[string]any{"inFlight": leftoverHelpers()})
			}
			setKnob(t, rf, "WAKE_OTHER_ID", "2")
			setKnob(t, rf, "WAKE_NOTE", "--permission-mode, --model")
			var printed strings.Builder
			wake := retaskWakeFunc
			retaskWakeFunc = func(ctx context.Context, bin string, args []string, dir string, env []string, stderr io.Writer) error {
				return wake(ctx, bin, args, dir, env, io.MultiWriter(stderr, &printed))
			}
			t.Cleanup(func() { retaskWakeFunc = wake })
			if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatal(err)
			}
			if want := "note: woke session " + retaskTestShort + " with its saved options (--permission-mode, --model)\n"; printed.String() != want {
				t.Errorf("the wake printed %q, want %q", printed.String(), want)
			}
			if stops, rms, _ := actionCount(rf.callsAfterWake(t)); stops != 0 || rms != 0 {
				t.Errorf("%d stops and %d removals after the wake, want none", stops, rms)
			}
			if listed, running := rf.rowRunning(t, resumeTestSessionID); !listed || !running {
				t.Errorf("the worker is listed=%v running=%v, want running", listed, running)
			}
			if got := rf.transcriptPrompts(t, resumeTestSessionID); len(got) != 1 || got[0] != retaskTestPrompt {
				t.Errorf("the worker was sent %q, want the prompt once", got)
			}
			rf.assertStoresUnchanged(t)
		})
	}
}
