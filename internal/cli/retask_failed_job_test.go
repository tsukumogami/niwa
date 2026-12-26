package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// writeProcessRecord writes body as Claude Code's record of process pid.
func writeProcessRecord(t *testing.T, dir string, pid int, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// exitedPID is the pid of a process that ran and was reaped.
func exitedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// stoppedInPlace makes the fixture's worker one stopped with its job entry.
func stoppedInPlace(_ *retaskFixture, s *retaskSetup) {
	s.Session.Alive, s.Session.Status = false, ""
	s.Session.State = "stopped"
}

// TestRetaskWakesAJobThatFailedMidTurn: a crash leaves the job state saying
// what the worker was doing, and no process is left to be doing it.
func TestRetaskWakesAJobThatFailedMidTurn(t *testing.T) {
	for _, c := range []struct {
		name      string
		mod       func(*claudestub.Session)
		interrupt bool
	}{
		{name: "in the middle of a turn", mod: func(s *claudestub.Session) { s.Tempo = "active" }},
		{name: "with a task in flight", mod: func(s *claudestub.Session) { s.InFlight = []string{"bash"} }},
		{name: "waiting on a person", mod: func(s *claudestub.Session) { s.Tempo = "blocked" }},
		{name: "with --interrupt", mod: func(s *claudestub.Session) { s.Tempo = "active" }, interrupt: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
				failedWorker(rf, s)
				c.mod(s.Session)
			})
			claudeSessionsDir(t)
			run := rf.run
			if c.interrupt {
				run = rf.runInterrupt
			}
			if _, _, err := run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatal(err)
			}
			if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 0 || rms != 0 || wakes != 1 {
				t.Errorf("%d stops, %d removals and %d wakes, want one wake alone", stops, rms, wakes)
			}
		})
	}
}

// TestRetaskRefusesALiveFailedJob: a session Claude Code still lists with a
// process keeps its refusal, and resume doesn't send it to retask.
func TestRetaskRefusesALiveFailedJob(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) { s.Session.State = "failed" })
	claudeSessionsDir(t)
	for _, run := range []func(*testing.T, string, string) (string, string, error){rf.run, rf.runInterrupt} {
		_, _, err := run(t, resumeTestInstance, retaskTestPrompt)
		if msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown); !strings.Contains(msg, "doesn't read as idle") {
			t.Errorf("refusal: %s", msg)
		}
	}
	_, _, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("resume took a running session")
	}
	if msg := err.Error(); !strings.Contains(msg, "still running") || strings.Contains(msg, "with niwa retask") {
		t.Errorf("resume's refusal sends the caller to retask, which refuses the session too: %s", msg)
	}
	rf.assertNoAction(t)
}

// TestInstanceGoneWhileTheSessionRuns: neither command takes a running session
// whose instance is gone. retask names resume only for once the session isn't
// running, and resume doesn't name retask.
func TestInstanceGoneWhileTheSessionRuns(t *testing.T) {
	rf := newRetaskFixture(t, func(*retaskFixture, *retaskSetup) {})
	if err := os.RemoveAll(rf.instancePath()); err != nil {
		t.Fatal(err)
	}
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if msg := assertRefusal(t, err, resumeTestInstance, retaskInstanceGone); !strings.Contains(msg, "once the session isn't running, niwa resume ") {
		t.Errorf("retask's refusal sends the caller to resume, which refuses a running session: %s", msg)
	}
	_, _, err = runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("resume took a running session")
	}
	if msg := err.Error(); !strings.Contains(msg, "still running") || strings.Contains(msg, "niwa retask") {
		t.Errorf("resume's refusal: %s", msg)
	}
	rf.assertNoAction(t)
}

// TestOnlyTheCommandWakesAFailedJob: no caller that acts by itself wakes one,
// whatever the job was doing. Each caller gets a worker it would wake if the
// job read stopped, so nothing but the failed job refuses it. A failed job
// left in the middle of a turn reads busy to them, since only the command
// reads past that.
func TestOnlyTheCommandWakesAFailedJob(t *testing.T) {
	// worker sets up a caller's worker, with a job in state and tempo, and
	// returns its view and the stub's calls.
	type worker func(t *testing.T, state, tempo string) (workerView, func() [][]string)
	dispatched := func(view func(*testing.T, *retaskFixture) workerView) worker {
		return func(t *testing.T, state, tempo string) (workerView, func() [][]string) {
			rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
				failedWorker(rf, s)
				s.Session.State, s.Session.Tempo = state, tempo
			})
			claudeSessionsDir(t)
			return view(t, rf), func() [][]string { return rf.stubCalls(t) }
		}
	}
	review := func(t *testing.T, state, tempo string) (workerView, func() [][]string) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Alive, s.Session.Status = false, ""
			s.Session.State, s.Session.Tempo = state, tempo
		})
		if err := os.MkdirAll(statusRecordsDirBeside(defaultJobsDir()), 0o700); err != nil {
			t.Fatal(err)
		}
		view := reviewFollowupView(reviewMatch{Root: f.root, Record: f.loadRecord(t)})
		return view, func() [][]string { return f.calls(t) }
	}
	for _, c := range []struct {
		kind   string
		worker worker
		// busy is the state word of a session in the middle of a turn.
		busy string
	}{
		{kind: retaskCallerWatch, busy: retaskBusy, worker: dispatched(func(_ *testing.T, rf *retaskFixture) workerView { return ledgerWatchView(rf) })},
		{kind: retaskCallerObserve, busy: retaskBusy, worker: dispatched(observeView)},
		{kind: retaskCallerWake, busy: retaskBusy, worker: dispatched(observeView)},
		{kind: retaskCallerAuthorityChange, busy: retaskBusy, worker: dispatched(func(t *testing.T, rf *retaskFixture) workerView {
			// It wakes only a session with a change to tell it of.
			writeChangedRecord(t, rf)
			return observeView(t, rf)
		})},
		{kind: retaskCallerReviewFollowup, busy: retaskReviewWorking, worker: review},
	} {
		run := func(t *testing.T, state, tempo string) (retaskResult, error, int) {
			v, calls := c.worker(t, state, tempo)
			res, err := retaskCore(context.Background(), v, retaskCaller{Kind: c.kind, Prompt: retaskTestPrompt})
			stops, rms, wakes := actionCount(calls())
			if stops != 0 || rms != 0 {
				t.Errorf("%d stops and %d removals, want none", stops, rms)
			}
			return res, err, wakes
		}
		t.Run(c.kind+" takes a stopped job", func(t *testing.T) {
			if _, err, wakes := run(t, "stopped", "idle"); err != nil || wakes != 1 {
				t.Errorf("%d wakes, err %v; want the worker woken, or the refusals below show nothing", wakes, err)
			}
		})
		for _, want := range []struct{ tempo, state, text string }{
			{"idle", retaskStateUnknown, "only for a niwa retask somebody runs"},
			{"active", c.busy, "in the middle of a turn"},
			{"blocked", retaskStateUnknown, "only for a niwa retask somebody runs"},
		} {
			t.Run(c.kind+" "+want.tempo, func(t *testing.T) {
				res, err, wakes := run(t, "failed", want.tempo)
				if wakes != 0 {
					t.Errorf("%d wakes, want none", wakes)
				}
				if err == nil {
					t.Fatalf("outcome %v, want a refusal", res.Outcome)
				}
				if res.State != want.state || !strings.Contains(err.Error(), want.text) {
					t.Errorf("refused %s: %v; want %s with %q", res.State, err, want.state, want.text)
				}
			})
		}
	}
}

// TestNoWakeWhenTheJobFailsLate: a job that comes to read failed after the
// first look is refused by the last one, for a caller that acts by itself.
func TestNoWakeWhenTheJobFailsLate(t *testing.T) {
	rf := newRetaskFixture(t, stoppedInPlace)
	claudeSessionsDir(t)
	_, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{
		Kind: retaskCallerWatch, Prompt: retaskTestPrompt,
		PreWake: func(context.Context, workerSnapshot) error {
			rf.setJobFields(t, map[string]any{"state": "failed"})
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "only for a niwa retask somebody runs") {
		t.Errorf("err = %v, want the refusal of a failed job", err)
	}
	rf.assertNoAction(t)
}

// TestRetaskLooksForAProcessOfAFailedJob: failed alone doesn't show that
// nothing runs the session. retask wakes it only when Claude Code's records
// of its running processes can be read and none names the session or its job,
// and resume names retask in those cases and no other.
func TestRetaskLooksForAProcessOfAFailedJob(t *testing.T) {
	me := os.Getpid()
	record := func(sessionID, jobID string) string {
		return fmt.Sprintf(`{"sessionId":%q,"jobId":%q}`, sessionID, jobID)
	}
	const cantTell = "can't tell whether a process of it is still running"
	running := fmt.Sprintf("process %d still running", me)
	for _, c := range []struct {
		name  string
		setup func(*testing.T, string)
		// want is text the refusal holds; empty is a wake.
		want string
	}{
		{name: "no record", setup: func(*testing.T, string) {}},
		{name: "a running process of the session", want: running, setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, record(resumeTestSessionID, ""))
		}},
		{name: "a running process of the job under another session", want: running, setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, record(retaskTestOtherSID, retaskTestShort))
		}},
		{name: "a running process of another session", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, record(retaskTestOtherSID, "0ddba115"))
		}},
		{name: "a record left by a process that ended", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, exitedPID(t), record(resumeTestSessionID, retaskTestShort))
		}},
		{name: "a record left by a process whose pid another has now", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, fmt.Sprintf(`{"sessionId":%q,"jobId":%q,"procStart":%q}`,
				resumeTestSessionID, retaskTestShort, callerplace.StubRecordProcStart()))
		}},
		{name: "an unreadable record left by a process that ended", setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, exitedPID(t), "{")
		}},
		{name: "an unreadable record of a running process", want: cantTell, setup: func(t *testing.T, dir string) {
			writeProcessRecord(t, dir, me, "{")
		}},
		{name: "no directory of records", want: cantTell, setup: func(t *testing.T, dir string) {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, failedWorker)
			dir := claudeSessionsDir(t)
			c.setup(t, dir)

			_, _, rerr := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
			if rerr == nil {
				t.Fatal("resume took a session whose job entry is listed")
			}
			if sent := strings.Contains(rerr.Error(), "with niwa retask "+resumeTestInstance); sent != (c.want == "") {
				t.Errorf("resume sends the caller to retask: %v, and retask takes the session: %v\n%v", sent, c.want == "", rerr)
			}
			rf.assertNoAction(t)

			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 0 || rms != 0 || wakes != 1 {
					t.Errorf("%d stops, %d removals and %d wakes, want one wake alone", stops, rms, wakes)
				}
				return
			}
			msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
			if !strings.Contains(msg, c.want) || !strings.Contains(rerr.Error(), c.want) {
				t.Errorf("want both refusals to say %q:\nretask: %s\nresume: %v", c.want, msg, rerr)
			}
			if strings.Contains(msg, "niwa resume") || strings.Contains(msg, dir) {
				t.Errorf("retask's refusal names resume or the records' path: %s", msg)
			}
			rf.assertNoAction(t)
		})
	}
}

// TestResumeNamesRetaskOnlyWhereItTakesTheSession: for a listed worker,
// stopped or running, resume sends the caller to retask when retask takes it
// and otherwise gives retask's reason.
func TestResumeNamesRetaskOnlyWhereItTakesTheSession(t *testing.T) {
	for _, c := range []struct {
		name  string
		mod   func(*retaskFixture, *retaskSetup)
		after func(*testing.T, *retaskFixture)
		takes bool
	}{
		{name: "stopped", mod: stoppedInPlace, takes: true},
		{name: "failed", mod: failedWorker, takes: true},
		{name: "a job state retask doesn't act on", mod: func(rf *retaskFixture, s *retaskSetup) {
			stoppedInPlace(rf, s)
			s.Session.State = "starting"
		}},
		{name: "held for a person", mod: stoppedInPlace, after: func(t *testing.T, rf *retaskFixture) {
			writeHoldRecord(t, rf.root, resumeTestSessionID, "need the API key", holdTestSetAt)
		}},
		{name: "saved options that drifted", mod: func(rf *retaskFixture, s *retaskSetup) {
			stoppedInPlace(rf, s)
			s.Session.Respawn = []string{"--permission-mode", "plan", "--model", "opus"}
		}},
		{name: "a build that forks", mod: stoppedInPlace, after: func(t *testing.T, rf *retaskFixture) {
			setKnob(t, rf, "VERSION", "2.1.300")
		}},
		{name: "running", mod: func(*retaskFixture, *retaskSetup) {}, takes: true},
		{name: "running, failed", mod: func(_ *retaskFixture, s *retaskSetup) { s.Session.State = "failed" }},
		{name: "running, in a status niwa doesn't know", mod: func(_ *retaskFixture, s *retaskSetup) { s.Session.Status = "napping" }},
		{name: "running, held for a person", mod: func(*retaskFixture, *retaskSetup) {}, after: func(t *testing.T, rf *retaskFixture) {
			writeHoldRecord(t, rf.root, resumeTestSessionID, "need the API key", holdTestSetAt)
		}},
		{name: "running, with a job state that can't be read", mod: func(*retaskFixture, *retaskSetup) {}, after: func(t *testing.T, rf *retaskFixture) {
			if err := os.WriteFile(rf.jobStatePath(), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "running, with no job state", mod: func(*retaskFixture, *retaskSetup) {}, after: func(t *testing.T, rf *retaskFixture) {
			if err := os.Remove(rf.jobStatePath()); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.mod)
			claudeSessionsDir(t)
			if c.after != nil {
				c.after(t, rf)
			}
			rf.before = rf.storeBytes(t)
			_, _, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
			if err == nil {
				t.Fatal("resume took a session whose job entry is listed")
			}
			if sent := strings.Contains(err.Error(), "with niwa retask "+resumeTestInstance); sent != c.takes {
				t.Errorf("resume sends the caller to retask: %v, want %v: %v", sent, c.takes, err)
			}
			rf.assertNoAction(t)
			rf.assertStoresUnchanged(t)
			_, _, rerr := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if (rerr == nil) != c.takes {
				t.Errorf("retask: %v, want it to take the session: %v", rerr, c.takes)
			}
		})
	}
}

// TestObserveWorkerFailedJobState: a job state that reads failed is observed
// as failed and not as stopped, with a process or without, so niwa stop and
// the other readers of JobStopped see what they saw before.
func TestObserveWorkerFailedJobState(t *testing.T) {
	inst := observeTestInstance(t)
	_, jobs := observeTestRun(t, inst, false)
	writeObserveJob(t, jobs, observeJobBody(`"state":"failed","tempo":"idle"`))
	js, err := readJobStateChecked(jobs, observeTestSID)
	for _, pid := range []int{0, 42} {
		rows := []removalpass.ClaudeSessionRow{{ID: observeTestShort, SessionID: observeTestSID, PID: pid}}
		obs := observeWorker(rows, jobStateRead{State: js, Err: err}, observeTestMapping(inst))
		if obs.JobStateKind != jobStateReadable || !obs.JobFailed || obs.JobStopped {
			t.Errorf("pid %d: observation = %+v, want a readable job state that reads failed alone", pid, obs)
		}
	}
}

// TestResumeNamesRetaskForAWorkerInATurn: retask takes a live worker once its
// turn ends, so resume names it for one still in the middle of a turn.
func TestResumeNamesRetaskForAWorkerInATurn(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
	})
	_, _, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
	if want := "with niwa retask " + resumeTestInstance + " <prompt> once its turn ends"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("resume: %v; want it to say %q", err, want)
	}
	rf.assertNoAction(t)
}
