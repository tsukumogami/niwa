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
// PreStop reads the record, the switch, the session's state and the wait
// again before anything is stopped or sent. A claim it finds for the wait
// was left by a claimer that died, since a live one would still hold the
// lock: it marks the record spent and refuses, so that wait is never woken.
// With the switch off it records the wake held and refuses. PreDeliver makes
// the final reads of the switch and the wait and then claims the wait, as its
// last step, so a refusal anywhere before the claim leaves no claim.
// PostCommit settles the claim: delivered when the turn was taken,
// sent-unconfirmed when a wake ran whose outcome couldn't be confirmed, and
// back to the record as it was before the claim when nothing was sent, so a
// later pass may try again.

// The reason words a wake refusal carries.
const (
	wakeReasonSwitchOff    = "switch-off"
	wakeReasonRunning      = "running"
	wakeReasonAlreadyWoken = "already-woken"
	wakeReasonOutcomeLost  = "outcome-lost"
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

// wakeRun is one wake's hooks and what they did. logged is the log event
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

// newWakeRun is the hooks for one wake of t. checks is the pass's checks
// evaluator: the hooks' re-reads of the wait decide its checks items from
// the pass's cache only, never with a new forge request, so a wait woken for
// a finished checks item still has it met under the lock. A nil checks
// leaves every checks item not met.
func newWakeRun(home string, t wakeTarget, checks *wakeChecks) *wakeRun {
	return &wakeRun{
		home:   home,
		target: t,
		now:    time.Now,
		readSw: wake.ReadSwitch,
		asks: func(m observe.Marker) wake.Answer {
			a := newAnswerGate(home, answerActBudget).waits(m)
			checks.applyCached(m.WorkspaceRoot, &a)
			return a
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

// switchOn reports whether the switch reads on.
func (w *wakeRun) switchOn() bool {
	_, err := w.readSw(w.home)
	return err == nil
}

// hold records the wake held with reason switch-off, the wait read again
// and its met items, and refuses switch-off. A wait that can't be read
// again, or no longer has a met item, refuses with that instead and writes
// nothing. rec is the session's record read under the lock: a record already
// held for this wait and reason keeps the time it was first held, and one
// that shows the wait woken is never replaced (the callers refuse that case
// before they hold). A claimed record is never replaced whatever its wait:
// overwriting it would drop the claim before a pass could mark it spent.
func (w *wakeRun) hold(s workerSnapshot, rec *wake.Record) error {
	met, err := w.checkWait(s)
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	if rec != nil && rec.State == wake.StateClaimed {
		return wakeRefusal(wakeReasonSwitchOff, "the wake pass is off on this host; wait %s still has a claim recorded, so nothing is held", rec.WaitID)
	}
	now := w.now().UTC()
	since := &now
	if rec != nil && rec.State == wake.StateHeld && rec.WaitID == w.target.WaitID && rec.Reason == wakeReasonSwitchOff && rec.HeldSince != nil {
		since = rec.HeldSince
	}
	held := wake.Record{
		SessionID:        w.target.SessionID,
		WaitID:           w.target.WaitID,
		RunningSessionID: s.View.running(),
		Instance:         s.View.InstancePath,
		State:            wake.StateHeld,
		Reason:           wakeReasonSwitchOff,
		Met:              met,
		HeldSince:        since,
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(s.View.InstancePath), held); err != nil {
		return wakeRefusal(wakeReasonRecord, "the held wake couldn't be recorded (%v)", err)
	}
	w.logChanged(wake.Entry{At: now, Event: wake.EventHeld, Reason: wakeReasonSwitchOff, Met: met})
	return wakeRefusal(wakeReasonSwitchOff, "the wake pass is off on this host; the wake is held")
}

// spend marks a claim a dead claimer left as spent and logs outcome-lost for
// the claim's own wait, then refuses: that wait's one wake may have been
// sent, so none is sent now, and this pass sends nothing either.
func (w *wakeRun) spend(s workerSnapshot, rec wake.Record) error {
	now := w.now().UTC()
	rec.State, rec.Reason, rec.SettledAt = wake.StateSpent, wakeReasonOutcomeLost, &now
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(s.View.InstancePath), rec); err != nil {
		return wakeRefusal(wakeReasonRecord, "the dead claim couldn't be marked spent (%v)", err)
	}
	w.log(wake.Entry{At: now, Event: wake.EventOutcomeLost, WaitID: rec.WaitID, Met: rec.Met, Outcome: wake.StateSpent})
	return wakeRefusal(wakeReasonOutcomeLost, "wait %s was claimed by a run that ended before it settled; it is spent and gets no wake", rec.WaitID)
}

// log appends e for this run's session and wait, and remembers its event so
// the pass doesn't log the run's refusal again.
func (w *wakeRun) log(e wake.Entry) {
	w.fill(&e)
	w.logged = e.Event
	if err := wake.AppendLog(w.home, e); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: %v\n", err)
	}
}

// logChanged appends e as log does, unless the session's last line has the
// same wait id and reason.
func (w *wakeRun) logChanged(e wake.Entry) {
	w.fill(&e)
	w.logged = e.Event
	if _, err := wake.AppendLogChanged(w.home, e); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: %v\n", err)
	}
}

// fill sets the run's session and workspace, and its wait unless the entry
// names one (an outcome-lost line names the dead claim's own wait).
func (w *wakeRun) fill(e *wake.Entry) {
	if e.WaitID == "" {
		e.WaitID = w.target.WaitID
	}
	e.SessionID, e.Workspace = w.target.SessionID, w.target.Root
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

// preStop runs under the lock before any stop: the record, the session's
// state, the switch and the wait, in that order. A session that isn't
// stopped is refused before the switch is read, so only a stopped session's
// wake is ever held.
func (w *wakeRun) preStop(_ context.Context, s workerSnapshot) error {
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	// Under the instance lock any claim is a dead one, whatever its wait id:
	// a live run claims and settles inside one hold of the lock.
	if rec != nil && rec.State == wake.StateClaimed {
		return w.spend(s, *rec)
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Settled(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	if s.State != stoppedWithEntry {
		return wakeRefusal(wakeReasonRunning, "the session is %s; the wake pass wakes only a stopped session", s.State)
	}
	if !w.switchOn() {
		return w.hold(s, rec)
	}
	_, err = w.checkWait(s)
	return err
}

// preDeliver runs under the lock after the final re-read and before the
// ledger entry: the record, the switch and the wait once more, then the
// claim.
func (w *wakeRun) preDeliver(_ context.Context, s workerSnapshot) error {
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	if !w.switchOn() {
		return w.hold(s, rec)
	}
	met, err := w.checkWait(s)
	if err != nil {
		return err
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
	entry := wake.Entry{At: now, Met: w.met}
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
		w.logChanged(entry)
		return err
	}
	w.log(entry)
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
