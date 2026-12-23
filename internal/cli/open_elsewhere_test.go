package cli

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

func TestSessionOpenElsewhere(t *testing.T) {
	const sid, job = "sid", "job"
	stopped := claudeSessionRow{ID: job, SessionID: sid}
	running := claudeSessionRow{ID: job, SessionID: sid, PID: 1}
	other := claudeSessionRow{SessionID: sid, PID: 2}
	foreign := claudeSessionRow{ID: "copy", SessionID: sid, PID: 3, Status: "idle"}
	cases := []struct {
		name string
		rows []claudeSessionRow
		want bool
	}{
		{"no rows", nil, false},
		{"stopped job alone", []claudeSessionRow{stopped}, false},
		{"running job alone", []claudeSessionRow{running}, false},
		{"stopped job and another program's row", []claudeSessionRow{stopped, other}, true},
		{"stopped job and a running row under another short id", []claudeSessionRow{stopped, foreign}, true},
		{"another program's row alone", []claudeSessionRow{other}, true},
		{"a running row under another short id alone", []claudeSessionRow{foreign}, false},
		{"running job and another program's row", []claudeSessionRow{running, other}, false},
		{"stopped job and a copy under its own session id", []claudeSessionRow{stopped, {ID: "copy", SessionID: "copy-sid", PID: 4}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reversed := slices.Clone(c.rows)
			slices.Reverse(reversed)
			for _, rows := range [][]claudeSessionRow{c.rows, reversed} {
				if got := sessionOpenElsewhere(rows, sid, job); got != c.want {
					t.Errorf("rows %+v: open elsewhere = %v, want %v", rows, got, c.want)
				}
			}
		})
	}
	if sessionOpenElsewhere([]claudeSessionRow{{}, {PID: 1}}, "", "") {
		t.Error("a session with no id reads as open elsewhere")
	}
}

// Nothing was sent to a session open elsewhere, so the observer still owes it
// a wake it owed and a review's continuation isn't halted.
func TestOpenElsewhereIsNotASentWake(t *testing.T) {
	if retaskWakeSent[retaskOpenElsewhere] {
		t.Error("the observer counts open-elsewhere as a wake that was sent")
	}
	if watchHaltStates[retaskOpenElsewhere] {
		t.Error("a watch continuation halts on open-elsewhere")
	}
}

// A session opened in another program between the stop and the wake is
// refused before the wake, and the refusal says the job was stopped. The same
// call on one nobody opened wakes it.
func TestRetaskRefusesASessionOpenedAfterTheStop(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		run := func(opened bool) (*retaskFixture, retaskResult, int, error) {
			rf := newRetaskFixture(t, nil)
			calls, _ := installLedgerDeliverer(t, rf, nil)
			res, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{
				Kind:   retaskCallerWatch,
				Prompt: retaskTestPrompt,
				PreWake: func(context.Context, workerSnapshot) error {
					if opened {
						openElsewhere(t, resumeTestSessionID, rf.instancePath(), otherFirst)
					}
					return nil
				},
			})
			return rf, res, *calls, err
		}

		rf, res, calls, err := run(true)
		msg := assertRefusal(t, err, resumeTestSessionID, retaskOpenElsewhere)
		if !res.Stopped || !strings.Contains(msg, "already stopped the session's background job") {
			t.Errorf("stopped = %v, refusal %q; want it to say the job was stopped", res.Stopped, msg)
		}
		if calls != 0 || ledgerOf(t, rf.root, resumeTestSessionID) != nil {
			t.Errorf("Deliver ran %d times, ledger %+v; want neither", calls, ledgerOf(t, rf.root, resumeTestSessionID))
		}

		if _, res, calls, err := run(false); err != nil || res.Outcome != retaskDelivered || calls != 1 {
			t.Errorf("a session nobody opened: outcome %v, %d wakes, %v; want delivered once", res.Outcome, calls, err)
		}
	})
}

// With the job's own row running first, retask can't tell the other row from
// the job's process until it stopped the job. It refuses then, and says what
// it did.
func TestRetaskStopsThenRefusesWhenTheJobAndAnotherProgramBothRun(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	openElsewhere(t, resumeTestSessionID, rf.instancePath(), false)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskOpenElsewhere)
	for _, want := range []string{"niwa had already stopped the session's background job", "still open in the other program"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q doesn't say %q", msg, want)
		}
	}
	if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 1 || rms != 0 || wakes != 0 {
		t.Errorf("%d stops, %d removals, %d wakes; want one stop only", stops, rms, wakes)
	}
}

// With the other program's row first, the listing and the job state disagree
// and retask refuses before it stops anything.
func TestRetaskLeavesARunningJobAloneWhenAnotherProgramIsListedFirst(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	openElsewhere(t, resumeTestSessionID, rf.instancePath(), true)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
	rf.assertNoAction(t)
}

func TestResumeRefusesASessionOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		f := newResumeFixture(t, "")
		f.writeRecord(t, f.record())
		f.writeTranscript(t, resumeTestSessionID)
		f.presentInstance(t)
		f.sessions = []claudeSessionRow{{ID: "11111111", SessionID: resumeTestSessionID, Cwd: f.instancePath()}}
		openElsewhere(t, resumeTestSessionID, f.instancePath(), otherFirst)

		_, _, err := runResumeCmd(t, resumeTestInstance, "BRAVO")
		assertResumeRefusedOpenElsewhere(t, f, err)
	})
}

// Resume's own case is a session whose job entry is gone. Another program's
// row can then be the only one: resume refuses it, and launches the same
// session once that program closed it.
func TestResumeRefusesASessionOnlyAnotherProgramLists(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	closeIt := openElsewhere(t, resumeTestSessionID, f.instancePath(), true)

	_, _, err := runResumeCmd(t, resumeTestInstance, "BRAVO")
	assertResumeRefusedOpenElsewhere(t, f, err)

	closeIt()
	if _, stderr, err := runResumeCmd(t, resumeTestInstance, "BRAVO"); err != nil {
		t.Fatalf("resume of the session nobody has open: %v\nstderr:\n%s", err, stderr)
	}
	if got := resumeLaunches(t, f); got != 1 {
		t.Errorf("%d launches, want one", got)
	}
}

func resumeLaunches(t *testing.T, f *resumeFixture) int {
	t.Helper()
	n := 0
	for _, c := range f.calls(t) {
		if args := argsOf(c); len(args) > 0 && args[0] == "--bg" {
			n++
		}
	}
	return n
}

func assertResumeRefusedOpenElsewhere(t *testing.T, f *resumeFixture, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("resume launched a session another program has open")
	}
	if word, _ := refusalReasonAndDetail(err); word != retaskOpenElsewhere {
		t.Errorf("refusal word %q (%v), want %s", word, err, retaskOpenElsewhere)
	}
	if got := resumeLaunches(t, f); got != 0 {
		t.Errorf("%d launches, want none", got)
	}
}

// niwa watch discard keeps a review another program has open, whole, with its
// job stopped or not listed as running. The same command removes the same
// review once nobody has it open.
func TestDiscardKeepsAReviewOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		d, rec, jobDir := judgeFirstReview(t)
		d.destroyForReal()
		d.claude.setState(t, rec.ShortID, "done")
		closeIt := openElsewhere(t, rec.SessionID, rec.InstancePath, otherFirst)

		out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
		if discardExit(err) != 1 {
			t.Fatalf("exit %d (%v), want 1\n%s", discardExit(err), err, errOut)
		}
		doc := decodeDiscard(t, out)
		if len(doc.Reviews) != 1 || doc.Reviews[0].Outcome != "kept" || doc.Reviews[0].Answer != "held" || !strings.HasPrefix(doc.Reviews[0].Reason, "open-elsewhere: ") {
			t.Fatalf("reviews = %+v, want one kept, held, open-elsewhere", doc.Reviews)
		}
		if len(d.claude.stops) != 0 {
			t.Errorf("claude stop ran for %v", d.claude.stops)
		}
		assertReviewWhole(t, d, rec, jobDir, errOut)
		if _, err := os.Stat(rec.InstancePath); err != nil {
			t.Errorf("the instance is gone: %v", err)
		}

		closeIt()
		if out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
			t.Fatalf("discard of the review nobody has open: %v\n%s%s", err, out, errOut)
		}
		if !slices.Contains(*d.destroyed, rec.InstancePath) || !slices.Contains(d.claude.rms, rec.ShortID) {
			t.Errorf("destroyed %v, removed %v; want the review's instance and session", *d.destroyed, d.claude.rms)
		}
	})
}

// With the review's own job running too, its row first, discard stops the
// job, sees the other program still has the session, and keeps the rest,
// saying so. With the other row first the listing doesn't show the session
// under its recorded short id, and discard keeps it before any stop.
func TestDiscardKeepsARunningReviewOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		d, rec, jobDir := judgeFirstReview(t)
		d.destroyForReal()
		openElsewhere(t, rec.SessionID, rec.InstancePath, otherFirst)

		out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
		if discardExit(err) != 1 {
			t.Fatalf("exit %d (%v), want 1\n%s", discardExit(err), err, errOut)
		}
		doc := decodeDiscard(t, out)
		if len(doc.Reviews) != 1 || doc.Reviews[0].Outcome != "kept" {
			t.Fatalf("reviews = %+v, want one kept", doc.Reviews)
		}
		var wantStops []string
		if !otherFirst {
			wantStops = []string{rec.ShortID}
			if r := doc.Reviews[0].Reason; !strings.HasPrefix(r, "open-elsewhere: ") || !strings.Contains(r, "already stopped the session's background job") {
				t.Errorf("reason %q, want open-elsewhere that says its job was stopped", r)
			}
		}
		if !slices.Equal(d.claude.stops, wantStops) {
			t.Errorf("claude stop ran for %v, want %v", d.claude.stops, wantStops)
		}
		assertReviewWhole(t, d, rec, jobDir, errOut)
	})
}

// The wake pass leaves the met wait of a session open elsewhere unspent, over
// two passes, and wakes the session on the pass after it was closed.
func TestWakePassLeavesAWaitOpenElsewhereUnspent(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		f := newReviewWakeFixture(t, false, nil)
		f.turnOn(t)
		closeIt := openElsewhere(t, watchCharSessionID, f.inst, otherFirst)
		f.pass(t)
		f.pass(t)
		f.assertNothingSent(t)
		if rec, err := wake.ReadRecord(f.home, watchCharSessionID); err == nil && (rec.State == wake.StateClaimed || rec.State == wake.StateSpent || rec.State == wake.StateDelivered || rec.Wakes != 0) {
			t.Errorf("record = %+v, want the wait unspent", rec)
		}
		if got := logEvents(t, f.home); !slices.Equal(got, []string{"refused:" + retaskOpenElsewhere}) {
			t.Errorf("wake log = %q, want one refused line", got)
		}

		closeIt()
		f.pass(t)
		f.assertDelivered(t)
	})
}

func TestWatchContinuationStartsNothingOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		f := newWatchContinueFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Alive, s.Session.Status = false, ""
		})
		closeIt := openElsewhere(t, watchCharSessionID, f.inst, otherFirst)
		before := f.recordBytes(t)
		out, _, err := f.run(t)
		f.assertGateRefused(t, out, err, retaskOpenElsewhere, before)
		f.assertNothingDone(t, before)

		closeIt()
		out, _, err = f.run(t)
		if err != nil || len(wakeCalls(f.calls(t))) != 1 {
			t.Errorf("the review nobody has open: %v, wakes %q; want one\n%s", err, wakeCalls(f.calls(t)), out)
		}
	})
}

func TestReviewFollowupStartsNothingOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
			s.Session.Alive, s.Session.Status = false, ""
		})
		closeIt := openElsewhere(t, watchCharSessionID, f.inst, otherFirst)
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskOpenElsewhere, before)
		f.assertNothingDone(t, before)

		closeIt()
		if _, _, err := f.followup(t, false, false); err != nil || len(wakeCalls(f.calls(t))) != 1 {
			t.Errorf("the review nobody has open: %v, wakes %q; want one", err, wakeCalls(f.calls(t)))
		}
	})
}

// The observer finishing a wake it owes is refused with retask's word, sends
// nothing and doesn't say it did. The same request goes out once the session
// is closed in the other program.
func TestObserverStartsNothingOpenElsewhere(t *testing.T) {
	bothRowOrders(t, func(t *testing.T, otherFirst bool) {
		rf := newRetaskFixture(t, stoppedWorker)
		withAuthority(t, rf, authority.Autonomous)
		withFacts(t, autoFacts)
		req := observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: lastTurn(t, rf)}
		closeIt := openElsewhere(t, resumeTestSessionID, rf.instancePath(), otherFirst)

		res := observerUnstick(context.Background(), unstickMarker(rf), req)
		if res.State != retaskOpenElsewhere || res.Sent || res.Stopped || res.Reason != "" {
			t.Fatalf("result = %+v, want open-elsewhere with nothing stopped or sent", res)
		}
		rf.assertNoAction(t)

		closeIt()
		if res := observerUnstick(context.Background(), unstickMarker(rf), req); res.State != observe.OutcomeDelivered || !res.Sent {
			t.Fatalf("result = %+v, want the owed wake delivered", res)
		}
	})
}

// An authority change stands when its notice can't be delivered because
// another program has the session open.
func TestAuthorityChangeStandsForASessionOpenElsewhere(t *testing.T) {
	f := newChangeFixture(t)
	f.setWake(t, workerRefuse(verbRetask, modeTestSession, retaskOpenElsewhere, "%s", openElsewhereReason(modeTestSession)))
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if code := exitCode(t, err); code != 9 {
		t.Fatalf("exit %d (%v), want 9", code, err)
	}
	if out != "added close-issue\nnotice pending: open-elsewhere\n" {
		t.Errorf("output = %q", out)
	}
	if msg := err.Error(); !strings.Contains(msg, "the change stands") || !strings.Contains(msg, "another program has session") {
		t.Errorf("message %q doesn't say the change stands and why the notice waits", msg)
	}
	if cp, _ := f.recordFiles(t); !strings.Contains(cp, `"added": [`) {
		t.Error("the change wasn't written")
	}
}
