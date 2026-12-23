package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The wake pass's own tests: which sessions it hands to retaskCore, and what
// the hooks it hands over leave behind when the switch is off. retaskCore is
// replaced by passCore, which runs the caller's hooks in retaskCore's order
// for a stopped worker and counts the turns it would send.

const (
	passWatchSession    = "4b1c0000-2222-4222-8222-222222222222"
	passNoRecordSession = "4b1c0000-3333-4333-8333-333333333333"
)

// wakePassFixture is an answer fixture whose workspace has a waits command
// answering one met time item of wait w-1 for answerTestSession, three
// session mappings (the dispatched worker, a watch review and a dispatched
// session with no launch record), and passCore in retaskCore's place.
type wakePassFixture struct {
	*answerFixture
	cores   []string // the session ids handed to retaskCore
	sent    int      // turns passCore would have sent
	refusal error    // when set, passCore refuses with it and runs no hook
	// refusalState is the refusal's state word, concurrency when empty.
	refusalState string
	// keptUp is what the kept-up read answers.
	keptUp  bool
	mu      sync.Mutex // guards cores, sent and prompts: the pass delivers at once
	prompts []string   // the turn each sent wake carried
	// state is the worker state passCore hands the hooks: stopped unless a
	// test sets it. A live idle worker refused by PreStop gets no stop.
	state workerState
}

const passWait = "w-1"

func newWakePassFixture(t *testing.T) *wakePassFixture {
	t.Helper()
	f := &wakePassFixture{answerFixture: newAnswerFixture(t, "")}
	f.writeConfig(t, answersTable("waits", f.script(t, "waits.sh", "cat >/dev/null\necho '"+waitsTestDoc(answerTestSession)+"'\n")))
	writeFillInMapping(t, f.root, answerTestSession, f.inst, workspace.MappingOriginDispatch)
	writeFillInMapping(t, f.root, passWatchSession, f.inst, "watch")
	writeFillInMapping(t, f.root, passNoRecordSession, f.inst, workspace.MappingOriginDispatch)

	oldResolve, oldCore, oldKeptUp := wakeResolve, wakeRetaskCore, wakeKeptUpRead
	t.Cleanup(func() { wakeResolve, wakeRetaskCore, wakeKeptUpRead = oldResolve, oldCore, oldKeptUp })
	// No session reads kept up unless a test says so.
	wakeKeptUpRead = func(context.Context, workerView) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.keptUp
	}
	// No limit applies unless a test sets one: nobody has typed in the
	// session, its unit isn't marked over and nobody stopped it.
	oldPerson, oldOver, oldPurpose := wakePersonTurn, wakeUnitOver, wakeStoppedOnPurpose
	t.Cleanup(func() { wakePersonTurn, wakeUnitOver, wakeStoppedOnPurpose = oldPerson, oldOver, oldPurpose })
	wakePersonTurn = func(workerSnapshot, time.Time) activity.Activity { return activity.Activity{State: activity.StateNone} }
	wakeUnitOver = func(workerSnapshot, time.Time) bool { return false }
	wakeStoppedOnPurpose = func(workerSnapshot) (bool, error) { return false, nil }
	wakeResolve = func(root, sid string) (workerView, error) {
		v := workerView{SessionID: sid, InstancePath: f.inst, Root: root}
		if sid != passNoRecordSession {
			v.Record = &workspace.LaunchRecord{DispatchID: "d-answer-test"}
		}
		return v, nil
	}
	wakeRetaskCore = func(ctx context.Context, v workerView, c retaskCaller) (retaskResult, error) {
		f.mu.Lock()
		f.cores = append(f.cores, v.SessionID)
		f.mu.Unlock()
		if f.refusal != nil {
			state := f.refusalState
			if state == "" {
				state = retaskConcurrency
			}
			return retaskResult{Outcome: retaskRefused, State: state}, f.refusal
		}
		f.mu.Lock()
		state := f.state
		f.mu.Unlock()
		if state == 0 {
			state = stoppedWithEntry
		}
		snap := workerSnapshot{View: v, State: state}
		var hr *retaskHookRefusal
		if err := c.PreStop(ctx, snap); err != nil {
			errors.As(err, &hr)
			return retaskResult{Outcome: retaskRefused, State: hr.Reason}, err
		}
		if state != stoppedWithEntry {
			// retaskCore's second guard: the wake never stops a live session.
			return retaskResult{Outcome: retaskRefused, State: wakeReasonRunning}, &retaskHookRefusal{Reason: wakeReasonRunning}
		}
		if err := c.PreDeliver(ctx, snap); err != nil {
			// The slot refusal inside the pass carries no reason word.
			res := retaskResult{Outcome: retaskRefused}
			if errors.As(err, &hr) {
				res.State = hr.Reason
			}
			_ = c.PostCommit(ctx, snap, res)
			return res, err
		}
		f.mu.Lock()
		f.sent++
		f.prompts = append(f.prompts, c.Prompt)
		f.mu.Unlock()
		res := retaskResult{Outcome: retaskDelivered}
		return res, c.PostCommit(ctx, snap, res)
	}
	return f
}

func (f *wakePassFixture) run(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	if err := runWakePass(context.Background(), f.home, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func (f *wakePassFixture) turnOn(t *testing.T) {
	t.Helper()
	by := wake.OnBy{User: "pat", Principal: "pat@example.com", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "test"}}
	if _, err := wake.TurnOn(f.home, by, nil, time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

func (f *wakePassFixture) record(t *testing.T) wake.Record {
	t.Helper()
	rec, err := wake.ReadRecord(f.home, answerTestSession)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// wakeCandidates keeps the sessions dispatch started and the niwa watch
// reviews, each review marked with the instance its watch mapping names.
func TestWakeCandidatesFindAWatchReview(t *testing.T) {
	f := newWakePassFixture(t)
	cands, err := wakeCandidates(f.home, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]wakeCandidate{}
	for _, c := range cands {
		got[c.SessionID] = c
	}
	if r, ok := got[passWatchSession]; !ok || !r.Review || r.Instance != f.inst {
		t.Errorf("the watch review's candidate = %+v (found %v), want a review naming %s", r, ok, f.inst)
	}
	for _, sid := range []string{answerTestSession, passNoRecordSession} {
		if c, ok := got[sid]; !ok || c.Review {
			t.Errorf("dispatched session %s: candidate %+v (found %v), want one that isn't a review", sid, c, ok)
		}
	}
}

// With the switch off, the pass hands only the dispatched worker with a
// launch record to retaskCore; its hooks hold the wake and nothing is sent.
// A second pass keeps the hold and logs nothing new, and the first pass after
// the switch is turned on sends the turn.
func TestWakePassWithTheSwitchOffHolds(t *testing.T) {
	f := newWakePassFixture(t)
	out := f.run(t)
	if len(f.cores) != 1 || f.cores[0] != answerTestSession {
		t.Fatalf("retaskCore was handed %v, want only %s", f.cores, answerTestSession)
	}
	if f.sent != 0 {
		t.Fatalf("%d turns sent with the switch off", f.sent)
	}
	if !strings.Contains(out, "not woken for wait w-1: switch-off") {
		t.Fatalf("pass output = %q", out)
	}
	rec := f.record(t)
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonSwitchOff || rec.WaitID != passWait || len(rec.Met) != 1 {
		t.Fatalf("record = %+v", rec)
	}
	if _, err := wake.ReadRecord(f.home, passNoRecordSession); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the session with no launch record has a wake record: %v", err)
	}

	f.run(t)
	if got := logEvents(t, f.home); len(got) != 1 || got[0] != "held:switch-off" {
		t.Fatalf("log after two passes = %v", got)
	}

	f.turnOn(t)
	f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent after the switch went on, want 1", f.sent)
	}
	if got := f.record(t).State; got != wake.StateDelivered {
		t.Fatalf("state = %q", got)
	}
}

// A claimed record isn't skipped before the lock: the pass hands it to the
// hooks, which mark it spent, and no later pass sends that wait.
func TestWakePassHandsADeadClaimToTheHooks(t *testing.T) {
	f := newWakePassFixture(t)
	f.turnOn(t)
	at := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	claim := wake.Record{SessionID: answerTestSession, WaitID: passWait, Instance: f.inst, State: wake.StateClaimed, ClaimedAt: &at}
	if err := wake.WriteRecord(f.home, wake.HeldInstanceLock(f.inst), claim); err != nil {
		t.Fatal(err)
	}
	f.run(t)
	if len(f.cores) != 1 || f.sent != 0 {
		t.Fatalf("cores %v, sent %d; want the claim handed over and nothing sent", f.cores, f.sent)
	}
	if got := f.record(t).State; got != wake.StateSpent {
		t.Fatalf("state = %q", got)
	}
	f.run(t)
	if len(f.cores) != 1 || f.sent != 0 {
		t.Fatalf("a spent wait was handed over again: cores %v, sent %d", f.cores, f.sent)
	}
	if got := logEvents(t, f.home); len(got) != 1 || got[0] != "outcome-lost:" {
		t.Fatalf("log = %v", got)
	}
}

// A refusal the hooks didn't log is logged by the pass once while its wait
// and reason stay the same.
func TestWakePassLogsTheSameRefusalOnce(t *testing.T) {
	f := newWakePassFixture(t)
	f.turnOn(t)
	f.refusal = errors.New("another niwa command holds the instance lock")
	f.run(t)
	f.run(t)
	if len(f.cores) != 2 {
		t.Fatalf("cores = %v", f.cores)
	}
	if got := logEvents(t, f.home); len(got) != 1 || got[0] != "refused:"+retaskConcurrency {
		t.Fatalf("log = %v", got)
	}
}

// niwa wake status names the switch and each dispatched session's record.
func TestWakeStatus(t *testing.T) {
	f := newWakePassFixture(t)
	var out strings.Builder
	if err := printWakeStatus(f.home, &out, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "switch: off; nobody has turned the wake pass on for this host\n" {
		t.Fatalf("status with no switch and no record = %q", got)
	}

	f.run(t)
	out.Reset()
	if err := printWakeStatus(f.home, &out, os.Stderr); err != nil {
		t.Fatal(err)
	}
	want := answerTestSession + ": held (switch-off) for wait w-1 since "
	if got := out.String(); !strings.Contains(got, want) || !strings.Contains(got, "sent once niwa wake on is run") {
		t.Fatalf("status = %q, want a line starting %q", got, want)
	}

	f.turnOn(t)
	out.Reset()
	if err := printWakeStatus(f.home, &out, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "switch: on, turned on by pat (principal pat@example.com) at 2026-12-18T09:00:00Z\n") {
		t.Fatalf("status = %q", got)
	}
}

// A live idle worker with a met item handed to retaskCore as a wake is held
// running, under the lock, with the wait and its met items, and nothing is
// stopped or sent.
func TestWakeRetaskCoreHoldsALiveIdleWorkerRunning(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	w := newWakeRun(rf.home, wakeTarget{Root: rf.root, SessionID: resumeTestSessionID, DispatchID: "d-1", WaitID: wakeTestWait}, nil)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, nil }
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(wakeTestWait) }
	noLimits(w)
	res, err := retaskCore(context.Background(), observeView(t, rf), w.caller(metTimeAnswer(wakeTestWait)))
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || hr.Reason != wakeReasonRunning {
		t.Fatalf("core = %+v, %v; want the running refusal", res, err)
	}
	if res.Outcome != retaskRefused || res.Stopped {
		t.Fatalf("result = %+v", res)
	}
	rf.assertNoAction(t)
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("ledger = %+v, want none", got)
	}
	rec, err := wake.ReadRecord(rf.home, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonRunning || rec.WaitID != wakeTestWait || len(rec.Met) != 1 {
		t.Fatalf("record = %+v, want held running for the wait", rec)
	}
}

// A busy worker is still refused busy by retaskCore, before any hook runs:
// nothing is held, stopped or sent.
func TestWakeRetaskCoreRefusesABusyWorkerBusy(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
	})
	w := newWakeRun(rf.home, wakeTarget{Root: rf.root, SessionID: resumeTestSessionID, DispatchID: "d-1", WaitID: wakeTestWait}, nil)
	w.readSw = func(string) (wake.Switch, error) { return wake.Switch{}, nil }
	w.asks = func(observe.Marker) wake.Answer { return metTimeAnswer(wakeTestWait) }
	noLimits(w)
	res, _ := retaskCore(context.Background(), observeView(t, rf), w.caller(metTimeAnswer(wakeTestWait)))
	if res.Outcome != retaskRefused || res.State != retaskBusy || res.Stopped {
		t.Fatalf("result = %+v, want refused busy with nothing stopped", res)
	}
	rf.assertNoAction(t)
	if _, err := wake.ReadRecord(rf.home, resumeTestSessionID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a wake record was written: %v", err)
	}
}

// A run whose wake failed returns its own error, and says the PostCommit
// error it doesn't return on stderr rather than dropping it.
func TestRetaskCoreSaysAPostCommitErrorAfterAFailedWake(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	installLedgerDeliverer(t, rf, errors.New("wake failed"))
	var errOut strings.Builder
	old := retaskHookErrOut
	retaskHookErrOut = &errOut
	t.Cleanup(func() { retaskHookErrOut = old })
	c := observeCaller()
	c.PostCommit = func(context.Context, workerSnapshot, retaskResult) error { return errors.New("the settle failed") }
	_, err := retaskCore(context.Background(), observeView(t, rf), c)
	if err == nil || strings.Contains(err.Error(), "the settle failed") {
		t.Fatalf("core error = %v, want the run's own error", err)
	}
	got := errOut.String()
	for _, w := range []string{resumeTestSessionID, "caller " + retaskCallerObserve, "the settle failed"} {
		if !strings.Contains(got, w) {
			t.Errorf("stderr %q doesn't name %q", got, w)
		}
	}
}

// retaskCore says a refused run's PostCommit error on stderr, naming the
// session and the caller kind, and returns the refusal unchanged.
func TestRetaskCoreSaysAPostCommitError(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	var errOut strings.Builder
	old := retaskHookErrOut
	retaskHookErrOut = &errOut
	t.Cleanup(func() { retaskHookErrOut = old })
	c := observeCaller()
	c.PreDeliver = func(context.Context, workerSnapshot) error {
		return &retaskHookRefusal{Reason: "interactive", Detail: "refused at the last read"}
	}
	c.PostCommit = func(context.Context, workerSnapshot, retaskResult) error { return errors.New("the undo failed") }
	res, err := retaskCore(context.Background(), observeView(t, rf), c)
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || hr.Reason != "interactive" || res.State != "interactive" || res.Outcome != retaskRefused {
		t.Fatalf("core = %+v, %v; want the PreDeliver refusal unchanged", res, err)
	}
	got := errOut.String()
	for _, w := range []string{resumeTestSessionID, "caller " + retaskCallerObserve, "the undo failed"} {
		if !strings.Contains(got, w) {
			t.Errorf("stderr %q doesn't name %q", got, w)
		}
	}
}
