package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
)

// The wake's side of retask: the caller the pass hands retaskCore, and its
// hooks. Every write to a wake record happens here, in a hook, so under the
// instance lock retaskCore holds while it runs them; the pass itself only
// calls retaskCore and writes none. A test (wake_hooks_test.go) fails if any
// other file builds the lock proof a write takes.
//
// PreStop reads the switch, the session's state, the wait and the record
// again before anything is stopped or sent. PreDeliver makes the final reads
// of the switch and the wait and then claims the wait, as its last step, so a
// refusal anywhere before the claim leaves no record. PostCommit settles the
// claim: delivered when the turn was taken, sent-unconfirmed when a wake ran
// whose outcome couldn't be confirmed, and back to the record as it was
// before the claim when nothing was sent, so a later pass may try again.

// The reason words a wake refusal carries.
const (
	wakeReasonSwitchOff    = "switch-off"
	wakeReasonRunning      = "running"
	wakeReasonAlreadyWoken = "already-woken"
	wakeReasonWaitChanged  = "wait-changed"
	wakeReasonNotMet       = "not-met"
	wakeReasonCantTell     = "cant-tell"
	wakeReasonRecord       = "record-unreadable"
)

// wakeTarget is what the pass read about one session before calling
// retaskCore: the workspace it is in and the wait it found met.
type wakeTarget struct {
	Root       string
	SessionID  string // the launch session id, which keys the record
	DispatchID string
	WaitID     string
}

// wakeRun is one wake's hooks and what they did. outcome is the log event
// the hooks wrote for the run, empty when they wrote none, so the pass logs
// only a refusal the hooks didn't.
type wakeRun struct {
	home    string
	target  wakeTarget
	now     func() time.Time
	readSw  func(home string) (wake.Switch, error)
	asks    func(m observe.Marker) wake.Answer
	claimed bool
	prior   *wake.Record // the record before the claim, nil when none
	met     []string
	logged  string
}

// newWakeRun is the hooks for one wake of t.
func newWakeRun(home string, t wakeTarget) *wakeRun {
	return &wakeRun{
		home:   home,
		target: t,
		now:    time.Now,
		readSw: wake.ReadSwitch,
		asks: func(m observe.Marker) wake.Answer {
			return newAnswerGate(home, answerActBudget).waits(m)
		},
	}
}

// caller is the retask caller for the wake, with the turn for answer.
func (w *wakeRun) caller(answer wake.Answer) retaskCaller {
	return retaskCaller{
		Kind:       retaskCallerWake,
		Prompt:     wake.TurnText(answer.WaitID, answer.MetItems()),
		Target:     w.target.SessionID,
		PreStop:    w.preStop,
		PreDeliver: w.preDeliver,
		PostCommit: w.postCommit,
	}
}

func wakeRefusal(reason, format string, args ...any) error {
	return &retaskHookRefusal{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// marker is the request the waits command is asked with: the session's
// running id, the id koto records its wait under.
func (w *wakeRun) marker(s workerSnapshot) observe.Marker {
	return observe.Marker{
		SessionID:     s.View.running(),
		DispatchID:    w.target.DispatchID,
		WorkspaceRoot: w.target.Root,
		Instance:      s.View.InstancePath,
	}
}

// checkSwitch refuses switch-off unless the switch reads on.
func (w *wakeRun) checkSwitch() error {
	if _, err := w.readSw(w.home); err != nil {
		return wakeRefusal(wakeReasonSwitchOff, "the wake pass is off on this host")
	}
	return nil
}

// checkWait reads the wait again and refuses unless it is the wait the pass
// read, still in effect, with an item met. It returns the met items' labels.
func (w *wakeRun) checkWait(s workerSnapshot) ([]string, error) {
	a := w.asks(w.marker(s))
	switch {
	case a.Kind == wake.CantTell:
		return nil, wakeRefusal(wakeReasonCantTell, "the wait can't be read again (%s)", a.Reason)
	case a.Kind == wake.NoWait || a.WaitID != w.target.WaitID:
		return nil, wakeRefusal(wakeReasonWaitChanged, "the session's wait is no longer wait %s", w.target.WaitID)
	}
	met := a.MetItems()
	if len(met) == 0 {
		return nil, wakeRefusal(wakeReasonNotMet, "no item of wait %s is met now", w.target.WaitID)
	}
	labels := make([]string, 0, len(met))
	for _, it := range met {
		labels = append(labels, it.Kind)
	}
	return labels, nil
}

// readRecord is the session's record, nil when it has none. A record that
// can't be read refuses: niwa can't tell whether its wait was woken.
func (w *wakeRun) readRecord() (*wake.Record, error) {
	r, err := wake.ReadRecord(w.home, w.target.SessionID)
	switch {
	case err == nil:
		return &r, nil
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	}
	return nil, wakeRefusal(wakeReasonRecord, "the session's wake record can't be read (%v)", err)
}

// preStop runs under the lock before any stop: the switch, the session's
// state, the record and the wait, in that order.
func (w *wakeRun) preStop(_ context.Context, s workerSnapshot) error {
	if err := w.checkSwitch(); err != nil {
		return err
	}
	if s.State != stoppedWithEntry {
		return wakeRefusal(wakeReasonRunning, "the session is %s; the wake pass wakes only a stopped session", s.State)
	}
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	_, err = w.checkWait(s)
	return err
}

// preDeliver runs under the lock after the final re-read and before the
// ledger entry: the switch and the wait once more, then the claim.
func (w *wakeRun) preDeliver(_ context.Context, s workerSnapshot) error {
	if err := w.checkSwitch(); err != nil {
		return err
	}
	met, err := w.checkWait(s)
	if err != nil {
		return err
	}
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	now := w.now().UTC()
	claim := wake.Record{
		SessionID:        w.target.SessionID,
		WaitID:           w.target.WaitID,
		RunningSessionID: s.View.running(),
		Instance:         s.View.InstancePath,
		State:            wake.StateClaimed,
		Met:              met,
		ClaimedAt:        &now,
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(s.View.InstancePath), claim); err != nil {
		return wakeRefusal(wakeReasonRecord, "the claim couldn't be written (%v)", err)
	}
	w.claimed, w.prior, w.met = true, rec, met
	return nil
}

// postCommit settles this run's claim under the lock and logs the outcome. A
// run that claimed nothing writes nothing here.
func (w *wakeRun) postCommit(_ context.Context, s workerSnapshot, res retaskResult) error {
	if !w.claimed {
		return nil
	}
	lock := wake.HeldInstanceLock(s.View.InstancePath)
	now := w.now().UTC()
	entry := wake.Entry{
		At: now, WaitID: w.target.WaitID, SessionID: w.target.SessionID,
		Workspace: w.target.Root, Met: w.met,
	}
	sent := res.Outcome == retaskCopyRemoved || res.Outcome == retaskUnconfirmed || retaskWakeSent[res.State]
	var err error
	switch {
	case res.Outcome == retaskDelivered:
		err = w.settle(lock, wake.StateDelivered, "", now)
		entry.Event, entry.Outcome = wake.EventDelivered, wake.StateDelivered
	case sent:
		// A wake ran and niwa can't say it was taken: never send another
		// for this wait.
		err = w.settle(lock, wake.StateSentUnconfirmed, res.State, now)
		entry.Event, entry.Outcome, entry.Reason = wake.EventSentUnconfirmed, wake.StateSentUnconfirmed, res.State
	default:
		// Nothing was sent: the record goes back to what it was before the
		// claim, so a later pass may try again.
		if w.prior != nil {
			err = wake.WriteRecord(w.home, lock, *w.prior)
		} else {
			err = wake.RemoveRecord(w.home, lock, w.target.SessionID)
		}
		entry.Event, entry.Reason = wake.EventRefused, res.State
	}
	w.logged = entry.Event
	if lerr := wake.AppendLog(w.home, entry); lerr != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: %v\n", lerr)
	}
	return err
}

// settle writes the claim's outcome.
func (w *wakeRun) settle(lock wake.InstanceLock, state, reason string, now time.Time) error {
	rec, err := wake.ReadRecord(w.home, w.target.SessionID)
	if err != nil {
		return fmt.Errorf("reading the wake record back to settle it: %w", err)
	}
	rec.State, rec.Reason, rec.SettledAt = state, reason, &now
	return wake.WriteRecord(w.home, lock, rec)
}
