package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The wake's side of retask: the caller the pass hands retaskCore, and its
// hooks. Every write to a wake record happens here, in a hook, so under the
// instance lock retaskCore holds while it runs them; the pass itself only
// calls retaskCore and writes none. A test (wake_hooks_test.go) fails if any
// other file builds the lock proof a write takes.
//
// PreStop reads the record, the session's state, the wait, the limits and
// the switch, in that order, before anything is stopped or sent. A claim it
// finds was left by a claimer that died, since a live one would still hold
// the lock: it marks the record spent and refuses, so that wait is never
// woken. A live idle session with a met item is held running, and marked
// running-overdue once that hold has stood for wakeRunningOverdue; the pass
// never stops it. A limit, or the switch off, records the wake held under
// its reason and refuses. A limit is named before the switch, since turning
// the switch on wouldn't release it. PreDeliver makes the final reads of the wait, the
// wake limit, the quiet period and the switch, and then claims the wait, so
// a refusal anywhere before the claim leaves no claim. For a niwa watch
// review one step follows the claim: the review's koto wait is ended, last,
// so the wait stands through every check that could still refuse the turn.
// A refusal after that step finds the claim on record, and PostCommit
// settles it from what the clear did: a wait still standing puts the record
// back as before the claim, while a wait that ended (wait-cleared-unsent) or
// that niwa can't tell about (wait-clear-unknown) is spent, since no wake
// can come for it.
// PostCommit settles the claim: delivered when the turn was taken,
// sent-unconfirmed when a wake ran whose outcome couldn't be confirmed, and
// back to the record as it was before the claim when nothing was sent, so a
// later pass may try again.

// The reason words a wake record, or a held, refused or deferred wake log
// line, carries beside retask's own refusal words. They are the closed set
// internal/clidoc's WakeHoldReasons records; a test fails when one isn't
// there.
const (
	wakeReasonSwitchOff = "switch-off"
	// wakeReasonRunning holds a session the listing shows live and idle with
	// a met item that the pass won't stop (wake_stopidle.go): a review, one
	// whose job state doesn't state both counts at 0, or any, on a host whose
	// switch was turned on under older terms. It wakes it once its process
	// ends. A session in any other live state is refused with it, holding
	// nothing.
	wakeReasonRunning = "running"
	// wakeReasonStopsBlocked holds a live idle session the pass would have
	// stopped, on a host where an earlier stop's turn wasn't confirmed: no
	// running session is stopped until a person runs niwa wake on again.
	wakeReasonStopsBlocked = "stops-blocked"
	// wakeReasonTurnUnconfirmed records the wake of a session the pass
	// stopped live whose turn it couldn't confirm before anything was sent:
	// a person is alerted, and the session, now stopped, is woken as an
	// ended one on a later pass.
	wakeReasonTurnUnconfirmed = "turn-unconfirmed"
	// wakeReasonAttached holds a live idle session the pass would have
	// stopped while a claude attach process for it runs (wake_attached.go):
	// a person typing there would lose text not yet sent.
	// wakeReasonAttachUnknown holds one with no attach process whose status
	// record doesn't read unwatched true, so niwa can't tell whether a
	// terminal is attached. Neither writes a stops block or alerts; each is
	// marked its overdue form once it has stood for the same wait for
	// wakeRunningOverdue, and that alerts a person once per hold.
	wakeReasonAttached             = "attached"
	wakeReasonAttachedOverdue      = "attached-overdue"
	wakeReasonAttachUnknown        = "attach-unknown"
	wakeReasonAttachUnknownOverdue = "attach-unknown-overdue"
	// The refusals retaskCore makes before any stop that no later pass
	// clears on its own (wakeStuckReasons): the wake is held with retask's
	// own word, and a person is alerted.
	wakeReasonTranscriptDirGone = retaskTranscriptDirGone
	wakeReasonHooksMissing      = retaskHooksMissing
	wakeReasonDirNotTrusted     = retaskDirNotTrusted
	// wakeReasonRunningOverdue marks a running hold that has stood for the
	// same wait for wakeRunningOverdue: a person is alerted.
	wakeReasonRunningOverdue = "running-overdue"
	// wakeReasonKeptUp holds a dispatched session whose turn is over and
	// that only a background shell or a Monitor keeps up (wake_keptup.go):
	// the pass never stops it, since the stop would kill that task.
	wakeReasonKeptUp = "kept-up"
	// wakeReasonKeptUpOverdue marks a kept-up hold that has stood for the
	// same wait for wakeRunningOverdue: a person is alerted.
	wakeReasonKeptUpOverdue = "kept-up-overdue"
	// wakeReasonNotArmed holds a live session waiting on a question dialog
	// whose need was settled, on a host no person armed: the wake clears such
	// a dialog only on an armed host, and retaskCore refuses the stop without
	// the arm whatever a hook decided.
	wakeReasonNotArmed = "not-armed"
	// wakeReasonOwnTask holds a live waiting session whose wait holds a task
	// item that hasn't ended: the stop would end the task.
	wakeReasonOwnTask = "own-task"
	// wakeReasonHeadMoved holds a niwa watch review whose pull request's head
	// is past the commit the review was dispatched for: niwa watch continues
	// it at the new head.
	wakeReasonHeadMoved = "head-moved"
	// wakeReasonPullClosed holds a niwa watch review whose pull request is
	// merged or closed, until it is open again.
	wakeReasonPullClosed   = "pull-closed"
	wakeReasonAlreadyWoken = "already-woken"
	wakeReasonOutcomeLost  = "outcome-lost"
	wakeReasonWaitChanged  = "wait-changed"
	wakeReasonNotMet       = "not-met"
	wakeReasonCantTell     = "cant-tell"
	wakeReasonRecord       = "record-unreadable"
	// wakeReasonStoppedOnPurpose holds a session stopped with niwa stop until
	// somebody takes it up again on purpose (stopStanding).
	wakeReasonStoppedOnPurpose = "stopped-on-purpose"
	// wakeReasonReleaseUnknown holds a session stopped with niwa stop when
	// niwa can't tell whether somebody has.
	wakeReasonReleaseUnknown = "release-unknown"
	// wakeReasonStopNoteUnreadable refuses the wake of a session whose stop
	// note is there and can't be read. It holds nothing: the note may not be
	// niwa stop's.
	wakeReasonStopNoteUnreadable = "stop-note-unreadable"
	// wakeReasonWakeLimit holds a session woken wakeLimit times since a
	// person last typed in it.
	wakeReasonWakeLimit = "wake-limit"
	// wakeReasonQuietPeriod holds a session a person typed in, or may have,
	// within the last wakeQuietPeriod.
	wakeReasonQuietPeriod = "quiet-period"
	// wakeReasonUnitOver holds a session whose instance carries a valid over
	// mark: the removal takes the unit from there.
	wakeReasonUnitOver = "unit-over"
	// wakeReasonPassFull defers a due wake past the pass's
	// wakeDeliveriesPerPass to the next pass.
	wakeReasonPassFull = "pass-full"
	// wakeReasonWaitClearedUnsent spends a niwa watch review's wait whose
	// koto wait was ended for a turn that wasn't sent: koto won't record a
	// wait on a settled need again, so no wake comes. It isn't counted
	// towards the wake limit, and a person is alerted.
	wakeReasonWaitClearedUnsent = "wait-cleared-unsent"
	// wakeReasonWaitClearUnknown spends a review's wait whose clear failed
	// with koto unable to say whether the wait still stands.
	wakeReasonWaitClearUnknown = "wait-clear-unknown"
	// wakeReasonOwnWords holds a review whose only met need a person
	// answered in their own words, which niwa doesn't pass on.
	wakeReasonOwnWords = "own-words"
	// wakeReasonAnswerMismatch holds a review whose only met need's question
	// or option isn't in the form niwa raised it.
	wakeReasonAnswerMismatch = "answer-mismatch"
	// wakeReasonKotoUnreadable holds a review whose needs koto couldn't list
	// when its wake was due: nothing is cleared or sent.
	wakeReasonKotoUnreadable = "koto-unreadable"
)

// The limits, constants with no configuration key.
const (
	// wakeLimit is how many wakes a session gets with no person's turn
	// between them.
	wakeLimit = 10
	// wakeQuietPeriod is how long after a person's turn, or an entry that may
	// be one, no wake is sent.
	wakeQuietPeriod = 15 * time.Minute
	// wakeRunningOverdue is how long a session may stay held running for one
	// wait before it is marked running-overdue: three of the pass's
	// two-minute intervals. Time decides it, not a count of passes, so two
	// passes run back to back can't mark a session overdue.
	wakeRunningOverdue = 3 * 2 * time.Minute
)

// The limits' reads, variables so a test can answer them: the person's last
// turn in the session, whether its instance carries a valid over mark, and
// whether a niwa stop of it stands.
var (
	wakePersonTurn = wakePersonTurnOf
	wakeUnitOver   = wakeUnitOverOf
	wakeStanding   = wakeStandingOf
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
	home     string
	target   wakeTarget
	now      func() time.Time
	readSw   func(home string) (wake.Switch, error)
	asks     func(m observe.Marker) wake.Answer
	person   func(s workerSnapshot, now time.Time) activity.Activity
	unitOver func(s workerSnapshot, now time.Time) bool
	standing func(s workerSnapshot, now time.Time) standingStop
	// needs and owner are the dialog-clearing reads: the workspace's needs
	// read, and whether a PermissionRequest hook owns the session's prompts.
	needs func(m observe.Marker) observe.Needs
	owner func(m observe.Marker) observe.PromptOwner
	// answer is the last waits read checkWait made. clearing says PreStop
	// let a live waiting session through to the stop, to clear the dialog of
	// the needs in tags; PreDeliver reads its conditions again.
	answer   wake.Answer
	clearing bool
	// stopIdle says PreStop let a live idle session through to the stop:
	// PreStopFinal reads its conditions again right before it, and a turn
	// that isn't confirmed after it blocks further stops on the host.
	stopIdle bool
	tags     []string
	claimed  bool
	prior    *wake.Record // the record before the claim, nil when none
	met      []string
	logged   string
	// review are the checks of a niwa watch review's own path, nil for a
	// dispatched session, and head the pass's read of its pull request's
	// state and head.
	review *reviewFollowup
	head   func() headAnswer
	// answers is the pass's read of a review's needs for its turn, nil when
	// the met items name none. cleared says PreDeliver ended the review's
	// koto wait after the claim; clearAfter is what the read after a failed
	// clear found (clearAfterSame, clearAfterOther or clearAfterUnknown).
	answers    *reviewWakeAnswers
	cleared    bool
	clearAfter string
	// reached says PreStop ran: a refusal without it came from retaskCore's
	// own steps before the hook, the review guard among them.
	reached bool
	// count is the session's wake count as the last limit read saw it: the
	// record's, started again at a person's turn newer than its start.
	count count
	// slots are the pass's sends left, nil for no bound; slotTaken says
	// this run took one. slotForce takes out of the pass's order, for a
	// re-run whose wait for the earlier wakes ran out. slotNotYet says
	// PreDeliver refused because a wake before this one hadn't settled its
	// slot, so the delivery waits outside the lock and runs again.
	slots      *wakeSlots
	slotIndex  int // the wake's place in the pass's order
	slotForce  bool
	slotTaken  bool
	slotNotYet bool
}

// errWakeSlotNotYet is PreDeliver's refusal while a wake before this one in
// the pass's order hasn't settled its slot. It isn't a reason word: it never
// leaves the pass, which runs the wake again once it has waited.
var errWakeSlotNotYet = errors.New("a wake before this one in the pass's order hasn't settled its send slot yet")

// count is a session's wake count and when it began.
type count struct {
	wakes int
	since *time.Time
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
			a := newAnswerGate(home, removalpass.AnswerActBudget).Waits(m)
			checks.applyCached(m.WorkspaceRoot, &a)
			return a
		},
		person:   wakePersonTurn,
		unitOver: wakeUnitOver,
		standing: wakeStanding,
		needs:    newAnswerGate(home, removalpass.AnswerActBudget).Needs,
		owner:    observerPromptOwner,
	}
}

// caller is the retask caller for the wake, with the turn for answer.
func (w *wakeRun) caller(answer wake.Answer) retaskCaller {
	prompt := wake.TurnText(answer.WaitID, answer.MetItems())
	if w.review != nil {
		// A review's turn says what niwa may pass on of each need.
		prompt = reviewWakeText(answer.WaitID, answer.MetItems(), w.answers)
	}
	c := retaskCaller{
		Kind:         retaskCallerWake,
		Prompt:       prompt,
		Target:       w.target.SessionID,
		PreStop:      w.preStop,
		PreStopFinal: w.preStopFinal,
		PreDeliver:   w.preDeliver,
		PostCommit:   w.postCommit,
	}
	if w.review != nil {
		// The review's settings are re-applied and checked from disk, as a
		// follow-up's and a continuation's are, before anything is sent.
		c.PreWake = w.review.preWake
	}
	return c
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

// heldFor is one hold: its reason, what the refusal says, for a
// quiet-period hold when the period ends, and for a running-overdue mark the
// time the running hold began, which the mark keeps.
type heldFor struct {
	reason     string
	detail     string
	quietUntil *time.Time
	since      *time.Time
	task       string // the own-task hold's task label
	attachRead string // what an attach-unknown hold read
}

// hold records the wake held for h with the wait's met items, and refuses
// with h's reason. rec is the session's record read under the lock: a record
// already held for this wait and reason keeps the time it was first held,
// while a new reason restarts it; one that shows the wait woken (claimed,
// delivered, sent-unconfirmed or spent) is never replaced, and refuses
// already-woken (the callers refuse that case before they hold). A claimed
// record is never replaced whatever its wait: overwriting it would drop the
// claim before a pass could mark it spent. The held record carries the
// session's wake count forward. A hold that names its own since (the
// running-overdue mark) keeps that time.
func (w *wakeRun) hold(s workerSnapshot, rec *wake.Record, met []string, h heldFor) error {
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	if rec != nil && rec.State == wake.StateClaimed {
		return wakeRefusal(h.reason, "%s; wait %s still has a claim recorded, so nothing is held", h.detail, rec.WaitID)
	}
	now := w.now().UTC()
	since := &now
	switch {
	case h.since != nil:
		since = h.since
	case rec != nil && rec.State == wake.StateHeld && rec.WaitID == w.target.WaitID && rec.Reason == h.reason && rec.HeldSince != nil:
		since = rec.HeldSince
	}
	held := wake.Record{
		SessionID:        w.target.SessionID,
		WaitID:           w.target.WaitID,
		RunningSessionID: s.View.running(),
		Instance:         s.View.InstancePath,
		State:            wake.StateHeld,
		Reason:           h.reason,
		Met:              met,
		HeldSince:        since,
		Wakes:            w.count.wakes,
		WakesSince:       w.count.since,
		QuietUntil:       h.quietUntil,
		Task:             h.task,
		AttachRead:       h.attachRead,
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(s.View.InstancePath), held); err != nil {
		return wakeRefusal(wakeReasonRecord, "the held wake couldn't be recorded (%v)", err)
	}
	w.logChanged(wake.Entry{At: now, Event: wake.EventHeld, Reason: h.reason, Met: met})
	return wakeRefusal(h.reason, "%s; the wake is held", h.detail)
}

// spend marks a claim a dead claimer left as spent and logs outcome-lost for
// the claim's own wait, then refuses: that wait's one wake may have been
// sent, so none is sent now, and this pass sends nothing either. The spent
// wake counts as one.
func (w *wakeRun) spend(s workerSnapshot, rec wake.Record) error {
	now := w.now().UTC()
	w.readCount(s, &rec, now)
	rec.State, rec.Reason, rec.SettledAt = wake.StateSpent, wakeReasonOutcomeLost, &now
	rec.Wakes, rec.WakesSince = w.count.wakes, w.count.since
	rec.AddWake(now)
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
	w.answer = a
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

// readCount reads the person's last turn at now and sets the run's wake
// count from rec: rec's count, started again from zero at a person's turn
// newer than the time it began. An activity read that can't tell leaves the
// count as rec has it. It returns the person's activity.
func (w *wakeRun) readCount(s workerSnapshot, rec *wake.Record, now time.Time) activity.Activity {
	person := w.person(s, now)
	w.count = wakeCount(rec, person)
	return person
}

// wakeCount is rec's wake count as person's activity reads it: started again
// from zero, at the person's turn, when that turn is newer than the count's
// start.
func wakeCount(rec *wake.Record, person activity.Activity) count {
	if rec == nil {
		return count{}
	}
	c := count{wakes: rec.Wakes, since: rec.WakesSince}
	if person.State == activity.StateAt && c.since != nil && person.At.After(*c.since) {
		at := person.At.UTC()
		return count{since: &at}
	}
	return c
}

// limits are the limits PreStop reads, in order: a unit marked over, a
// standing niwa stop, the wake limit and the quiet period. It
// returns the hold the first one that applies gives, nil when none does, or
// a cant-tell refusal when a read the limit needs can't tell. The person's
// last turn is read first, so every record the hooks write from here on,
// whichever hold it records, carries the count started again at a turn
// newer than the count's start.
func (w *wakeRun) limits(s workerSnapshot, rec *wake.Record, now time.Time) (*heldFor, error) {
	person := w.readCount(s, rec, now)
	if w.unitOver(s, now) {
		return &heldFor{reason: wakeReasonUnitOver, detail: "the session's unit is marked over; the removal takes it from here"}, nil
	}
	switch stop := w.standing(s, now); stop.Word {
	case "":
	case retaskStopNoteUnreadable:
		return nil, wakeRefusal(wakeReasonStopNoteUnreadable, "%s", stop.Detail)
	case retaskReleaseUnknown:
		return &heldFor{reason: wakeReasonReleaseUnknown, detail: stop.Detail}, nil
	default:
		return &heldFor{reason: wakeReasonStoppedOnPurpose, detail: stop.Detail}, nil
	}
	return w.turnLimits(person, now)
}

// turnLimits are the limits PreDeliver reads again: the wake limit, from
// the run's count, then the quiet period, from person, the read of the
// person's last turn the count was set from. When that read can't tell a
// person's turn from niwa's own prompt, the period runs from the later of them
// (Activity.DoubtAt), so the doubt ends with time. The period also runs from
// the latest time a person may have typed or answered in an entry that read
// couldn't count (Activity.MaybeAt), and the later end holds. Neither starts
// the count again, since neither is known to be a person's.
func (w *wakeRun) turnLimits(person activity.Activity, now time.Time) (*heldFor, error) {
	if w.count.wakes >= wakeLimit {
		return &heldFor{reason: wakeReasonWakeLimit, detail: fmt.Sprintf("the session has been woken %d times since a person last typed in it; their next turn releases the hold", w.count.wakes)}, nil
	}
	var last time.Time
	detail := "a person typed in the session within the last 15 minutes"
	switch {
	case person.State == activity.StateAt:
		last = person.At
	case person.State == activity.StateNone:
	case !person.DoubtAt.IsZero():
		last = person.DoubtAt
		detail = "a turn in the session within the last 15 minutes may be a person's or niwa's own prompt, and niwa can't tell which"
	default:
		return nil, wakeRefusal(wakeReasonCantTell, "niwa can't tell when a person last typed in the session (%s)", person.Reason)
	}
	if person.MaybeAt.After(last) {
		last = person.MaybeAt
		detail = "the session's transcript holds an entry that may be a person's, and niwa can't tell that it is older than 15 minutes"
	}
	if end := last.Add(wakeQuietPeriod).UTC(); now.Before(end) {
		return &heldFor{reason: wakeReasonQuietPeriod, detail: detail + "; it may be woken from " + end.Format(time.RFC3339), quietUntil: &end}, nil
	}
	return nil, nil
}

// stateFileUsable refuses state-unknown when the session's state file is
// damaged or a newer niwa's, before anything is stopped or sent, and leaves the
// file as it is. The wake writes its ledger entry there. That write is refused
// for a newer file, but only after the stop; a damaged one it sets aside and
// starts empty, which loses the mode a person set and the entries that tell
// niwa's own prompts from a person's.
func stateFileUsable(s workerSnapshot) error {
	root, id := s.View.Root, s.View.running()
	path, err := workspace.SessionStatePath(root, id)
	if err != nil {
		return wakeRefusal(retaskStateUnknown, "the session's state file can't be named: %v", err)
	}
	err = workspace.CheckSessionStateFile(root, id)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workspace.ErrSessionStateNewer):
		return wakeRefusal(retaskStateUnknown, "the session's state file %s is from a newer niwa, and the session isn't woken until niwa is upgraded: %v", path, err)
	}
	return wakeRefusal(retaskStateUnknown, "the session's state file %s is damaged, and the session isn't woken until it is repaired: %v", path, err)
}

// preStop runs under the lock before any stop: the record, the session's
// state, the wait, the limits, the switch and the session's state file
// (stateFileUsable), in that order. A live idle session with a met item is
// held running, or running-overdue, after its wait is read, and nothing past
// that is read; a live busy session is refused running before its wait is
// read and holds nothing. A live waiting session goes on only when its dialog
// is one the wake may clear (clearableDialog) and its wait holds no task item
// that hasn't ended (own-task); it then reaches the limits, the switch and the
// state file as a stopped one does, and last the arm (not-armed). So only a
// stopped session, or a live waiting one PreStop lets through to the stop,
// reaches the claim.
//
// A niwa watch review's dialog is never cleared: a live waiting review is
// refused running where a live busy session is, before its wait is read, and
// holds nothing. Any other review goes the way a session does, with two more
// checks: right after its wait is read, its pull request's head has to be the
// commit it was dispatched for, and last, after the switch, the checks a
// follow-up's own PreStop makes of its staged record, its idle state and its
// settings.
func (w *wakeRun) preStop(ctx context.Context, s workerSnapshot) error {
	w.reached = true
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
	if rec != nil && rec.WaitID == w.target.WaitID && w.unconfirmedStopStands(*rec) {
		return wakeRefusal(wakeReasonTurnUnconfirmed, "niwa stopped the session for wait %s and couldn't confirm its turn, which may have arrived; no pass sends it again until a person looks at the session and runs niwa wake on", w.target.WaitID)
	}
	switch s.State {
	case stoppedWithEntry, liveIdle:
	case liveWaiting:
		// Refused here, where a waiting session is first let through, so no
		// step below has to tell a review from a session.
		if w.review != nil {
			return wakeRefusal(wakeReasonRunning, "the session is a niwa watch review waiting on a person; the wake pass never stops a review")
		}
	default:
		return wakeRefusal(wakeReasonRunning, "the session is %s; the wake pass wakes only a stopped session", s.State)
	}
	met, err := w.checkWait(s)
	if err != nil {
		return err
	}
	if w.review != nil {
		if err := w.checkHead(s, rec, met); err != nil {
			return err
		}
	}
	if s.State == liveIdle {
		if h := w.idleStopHold(s, rec); h != nil {
			// The count is read first, so the hold carries it.
			w.readCount(s, rec, w.now().UTC())
			return w.hold(s, rec, met, *h)
		}
	}
	if s.State == liveWaiting {
		tags, err := w.clearableDialog(s, nil)
		if err != nil {
			return err
		}
		if task, ok := openTask(w.answer); ok {
			return w.hold(s, rec, met, ownTaskHold(task))
		}
		w.tags = tags
	}
	h, err := w.limits(s, rec, w.now())
	if err != nil {
		return err
	}
	if h != nil {
		return w.hold(s, rec, met, *h)
	}
	if !w.switchOn() {
		return w.hold(s, rec, met, switchOffHold)
	}
	if err := stateFileUsable(s); err != nil {
		return err
	}
	if s.State == liveWaiting {
		if !wakeStopArmed() {
			return w.hold(s, rec, met, notArmedHold)
		}
		w.clearing = true
	}
	if s.State == liveIdle {
		w.stopIdle = true
	}
	if w.review != nil {
		if err := w.review.preStop(ctx, s); err != nil {
			return err
		}
		return w.reviewAnswersHold(s, rec, met)
	}
	return nil
}

// reviewAnswersHold is a review's last PreStop step, from the pass's read of
// its needs: koto unreadable holds koto-unreadable, with nothing cleared or
// claimed, and the next pass reads again; a met need koto lists open refuses
// wait-changed. An answer niwa doesn't pass on is noted in the staged record,
// which the alert and niwa sessions read, and holds the wake under its own
// reason when nothing else in the turn would be passed on.
func (w *wakeRun) reviewAnswersHold(s workerSnapshot, rec *wake.Record, met []string) error {
	ra := w.answers
	if ra == nil {
		return nil
	}
	if ra.readErr != nil {
		return w.hold(s, rec, met, heldFor{reason: wakeReasonKotoUnreadable,
			detail: fmt.Sprintf("koto's list of the review's needs can't be read (%s), so nothing is cleared or sent; the next pass reads it again", safeText(watch.SanitizeErrorLine(ra.readErr.Error())))})
	}
	if ra.open {
		return wakeRefusal(wakeReasonWaitChanged, "%s for wait %s, which reads met; the next pass reads both again", errKotoNeedOpen, w.target.WaitID)
	}
	ans, ok := ra.unpassed()
	if !ok {
		return nil
	}
	if err := w.noteAnswer(ans); err != nil {
		return err
	}
	if ra.passed(ra.met) {
		return nil
	}
	h := heldFor{reason: wakeReasonOwnWords, detail: "a person answered the review's need in their own words, which niwa doesn't pass on; a follow-up with niwa retask is the review's turn"}
	if ans.Kind == watch.ReviewAnswerMismatch {
		h = heldFor{reason: wakeReasonAnswerMismatch, detail: "the review's need's question or the answer's option isn't in the form niwa raised it, so niwa doesn't pass the answer on; a follow-up with niwa retask is the review's turn"}
	}
	return w.hold(s, rec, met, h)
}

// noteAnswer writes the answer note for ans into the review's staged record,
// under the instance lock PreStop holds, unless the record already notes it
// for this wait. A note that can't be saved refuses: the person would hear
// nothing of an answer the review won't get.
func (w *wakeRun) noteAnswer(ans watch.ReviewAnswer) error {
	cur := w.review.rec.AnswerNote
	if cur != nil && cur.Cause == ans.Kind && cur.WaitID == w.target.WaitID && cur.Need == ans.Identity {
		return nil
	}
	nr := watch.CloneReviewNeedFields(w.review.rec)
	nr.AnswerNote = &watch.NeedNote{Cause: ans.Kind, WaitID: w.target.WaitID, Need: ans.Identity, At: reviewNeedStamp()}
	if err := saveStagedRecordFunc(w.review.root, nr); err != nil {
		return wakeRefusal(wakeReasonCantTell, "the note that the review didn't get a person's answer couldn't be saved in its staged record, so nothing is sent")
	}
	w.review.rec = nr
	return nil
}

// notArmedHold is the hold a live waiting session whose dialog could be
// cleared gets on a host no person armed.
var notArmedHold = heldFor{reason: wakeReasonNotArmed, detail: "the session waits on a question dialog whose need is settled, and the wake clears such a dialog only on a host a person armed with niwa observe arm"}

// ownTaskHold is the hold a live waiting session gets while its wait holds a
// task item not done: the stop would end the task.
func ownTaskHold(task string) heldFor {
	return heldFor{reason: wakeReasonOwnTask, task: task, detail: "the session's wait holds a task item that hasn't ended, and stopping the session would end it; the hold is released when the task ends"}
}

// openTask is the label of the first task item of a not done, and whether
// there is one. A task item with no label reads as "(unnamed task)".
func openTask(a wake.Answer) (string, bool) {
	for _, it := range a.Items {
		if it.Kind == "task" && !it.Done {
			if it.Task == "" {
				return "(unnamed task)", true
			}
			return it.Task, true
		}
	}
	return "", false
}

// needTagPattern finds the need identities a question dialog's text carries,
// in the `[need <identity>]` form observe.NeedTag writes.
var needTagPattern = regexp.MustCompile(`\[need ([^\]\s]+)\]`)

// clearableDialog decides whether a live waiting session's dialog is one the
// wake may clear, and returns the identities of the needs it asks. Every
// pending call must be an AskUserQuestion whose input carries at least one
// need tag; every need tagged must be named by a met need item of the wait,
// koto's word that the need is settled; the workspace's needs read, when one
// is configured, must not list any of them as non-blocking (an adapter that
// still lists a settled need may only list it blocking); and no
// PermissionRequest hook may own the session's prompts. A dialog that fails a
// condition is refused running and holds nothing; a read that fails is
// refused cant-tell. Neither stops anything.
//
// prior is nil in PreStop. In PreDeliver, after the stop, it is the needs
// PreStop found: the stop may have closed every pending call, and then the
// needs PreStop read are checked again; any call still pending is checked as
// in PreStop.
func (w *wakeRun) clearableDialog(s workerSnapshot, prior []string) ([]string, error) {
	path := sessionlist.TranscriptPath(enginebase.HomeDir(), s.View.InstancePath, s.View.running(), s.View.SessionID)
	calls, err := readPendingCallsFunc(path)
	if err != nil {
		return nil, wakeRefusal(wakeReasonCantTell, "the session's open dialog can't be read from its transcript (%v)", err)
	}
	if len(calls) == 0 && prior == nil {
		return nil, wakeRefusal(wakeReasonRunning, "the session is waiting on a person with no open question dialog; the wake pass doesn't stop it")
	}
	tags := append([]string(nil), prior...)
	for _, c := range calls {
		if c.Name != "AskUserQuestion" {
			return nil, wakeRefusal(wakeReasonRunning, "the session is waiting on a %s call, not a question dialog; the wake pass doesn't stop it", safeText(c.Name))
		}
		var v any
		if len(c.Input) == 0 || json.Unmarshal(c.Input, &v) != nil {
			return nil, wakeRefusal(wakeReasonCantTell, "the session's question dialog input can't be read")
		}
		found := needTags(v)
		if len(found) == 0 {
			return nil, wakeRefusal(wakeReasonRunning, "the session's question dialog carries no need tag; the wake pass doesn't stop it")
		}
		tags = appendNew(tags, found...)
	}
	settled := map[string]bool{}
	for _, it := range w.answer.Items {
		if it.Kind == "need" && it.Met {
			for _, id := range it.Needs {
				settled[id] = true
			}
		}
	}
	for _, id := range tags {
		if !settled[id] {
			return nil, wakeRefusal(wakeReasonRunning, "the session's question dialog asks need %s, which wait %s doesn't show settled; the wake pass doesn't stop it", safeText(id), w.target.WaitID)
		}
	}
	m := w.marker(s)
	n := w.needs(m)
	if n.Unreadable {
		return nil, wakeRefusal(wakeReasonCantTell, "the workspace's needs read can't be used (%s)", n.Detail)
	}
	for _, need := range n.List {
		if slices.Contains(tags, need.Identity) && !need.Blocking {
			return nil, wakeRefusal(wakeReasonRunning, "the needs read lists need %s as non-blocking; the wake pass doesn't stop its dialog", safeText(need.Identity))
		}
	}
	switch w.owner(m) {
	case observe.PromptOwnerNone:
	case observe.PromptOwnerOther:
		return nil, wakeRefusal(wakeReasonRunning, "a PermissionRequest hook in the session's plugin directories owns its dialogs; the wake pass doesn't stop it")
	default:
		return nil, wakeRefusal(wakeReasonCantTell, "niwa can't tell whether a PermissionRequest hook owns the session's dialogs")
	}
	return tags, nil
}

// needTags is every need identity tagged in the strings of the decoded JSON
// value v, in order, each once.
func needTags(v any) []string {
	var out []string
	switch x := v.(type) {
	case string:
		for _, m := range needTagPattern.FindAllStringSubmatch(x, -1) {
			out = appendNew(out, m[1])
		}
	case []any:
		for _, e := range x {
			out = appendNew(out, needTags(e)...)
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = appendNew(out, needTags(x[k])...)
		}
	}
	return out
}

// appendNew appends each of add not already in out.
func appendNew(out []string, add ...string) []string {
	for _, a := range add {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// checkHead holds a review whose pull request is merged or closed, since a
// review of it has nothing left to do, and one whose pull request's head has
// moved past the commit it was dispatched for: the turn would go to a review
// of an older head, and niwa watch continues it at the new one. niwa watch
// keeps a closed pull request's review until its job entry is gone, so one
// that stopped can still be due here. Both facts come from the one read the
// pass made before it took the lock; a failed one refuses cant-tell.
func (w *wakeRun) checkHead(s workerSnapshot, rec *wake.Record, met []string) error {
	h := w.head()
	if h.closed {
		w.readCount(s, rec, w.now().UTC())
		return w.hold(s, rec, met, heldFor{
			reason: wakeReasonPullClosed,
			detail: "the pull request is merged or closed, so its review has nothing left to do",
		})
	}
	if h.sha == "" {
		return wakeRefusal(wakeReasonCantTell, "the head of the review's pull request can't be read (%s)", h.reason)
	}
	if strings.EqualFold(h.sha, w.review.rec.DispatchedSHA) {
		return nil
	}
	w.readCount(s, rec, w.now().UTC())
	return w.hold(s, rec, met, heldFor{
		reason: wakeReasonHeadMoved,
		detail: fmt.Sprintf("the pull request's head is %s and the review was dispatched for %s; niwa watch continues it at the new head", shortSHA(h.sha), shortSHA(w.review.rec.DispatchedSHA)),
	})
}

// wakeReviewDrift are the retask refusal words a review's drift and its
// staged record give, each of which holds the review's wake under that word
// until what it names is put right.
var wakeReviewDrift = map[string]bool{
	retaskNoSessionID:   true,
	retaskInvalidRecord: true,
	retaskOptionsDrift:  true,
	retaskSettingsDrift: true,
}

// settleReviewRefusal records what a review's refused run says about its
// wake, when the hooks recorded nothing. It runs after retaskCore has let the
// instance lock go, or never took it (the review guard refuses before it), so
// it takes the lock itself, and a lock someone holds leaves the record for a
// later pass.
//
// A drift word holds the wake under it: one hold per wait and reason, as any
// hold is. A staged record that changed while the hook read it is also
// invalid-record, but says nothing lasting, so that word holds only a run
// PreStop never saw. A review found live past the guard is held running when
// its record still names a drift: the guard passed, so the drift is gone, and
// the old reason would mislead.
func (w *wakeRun) settleReviewRefusal(v workerView, reason string, refusal error) {
	if w.review == nil || w.logged != "" || w.claimed {
		return
	}
	var h heldFor
	// A busy review is refused before PreStop and a waiting one in it, as
	// running, with no hold either way.
	live := reason == retaskBusy || reason == retaskAgentUnsupported || reason == wakeReasonRunning
	switch {
	case reason == retaskOptionsDrift || reason == retaskSettingsDrift,
		wakeReviewDrift[reason] && !w.reached:
		_, detail := refusalReasonAndDetail(refusal)
		h = heldFor{reason: reason, detail: detail}
	case live:
		h = heldFor{reason: wakeReasonRunning, detail: "the review is live; the wake pass never stops it"}
	default:
		return
	}
	release, err := instancelock.TryFunc(v.InstancePath, retaskCaller{Kind: retaskCallerWake}.lockHolder())
	if err != nil {
		return
	}
	if release != nil {
		defer release()
	}
	s := workerSnapshot{View: v}
	rec, err := w.readRecord()
	if err != nil {
		return
	}
	if rec != nil && rec.State == wake.StateClaimed {
		// Under the lock a claim is a dead one, as PreStop has it.
		_ = w.spend(s, *rec)
		return
	}
	if live && (rec == nil || rec.State != wake.StateHeld || !wakeReviewDrift[rec.Reason]) {
		return
	}
	met, err := w.checkWait(s)
	if err != nil {
		return
	}
	w.readCount(s, rec, w.now().UTC())
	// hold's error is its refusal, which the run already has.
	_ = w.hold(s, rec, met, h)
}

// settleClearedReviewWait is the pass's step for a niwa watch review whose
// wait reads as no wait, or as another wait, before the pass decides it is
// due. It runs outside retaskCore, so it takes the instance lock itself; a
// lock someone holds leaves everything for a later pass.
//
// A claim found with no wait was left by a wake that died between its clear
// and PostCommit: the wait is gone, so no hook would ever run for it, and the
// claim is marked spent outcome-lost here, as PreStop marks any dead claim.
//
// A clear note a watch continuation wrote, whose wait is no longer the one in
// effect, says the continuation ended the wait and wasn't sent. When the
// review is idle and no pass can continue it, the wait is marked spent
// wait-cleared-unsent, which makes its alert due, keyed by the cleared wait's
// id. A record that already shows that wait woken (the wake's own spent
// record among them) is left as it is, so the alert isn't raised twice, and a
// claim is never replaced. A wait still in effect wins: nothing is written.
func settleClearedReviewWait(ctx context.Context, home string, c wakeCandidate, v workerView, a wake.Answer) {
	if v.Staged == nil {
		return
	}
	rec, err := wake.ReadRecord(home, c.SessionID)
	have := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	deadClaim := a.Kind == wake.NoWait && have && rec.State == wake.StateClaimed
	note := v.Staged.NeedNote
	unsent := note != nil && note.Cause == watch.NoteCauseClear && note.By == watch.NoteByWatch && note.WaitID != "" &&
		(a.Kind == wake.NoWait || a.WaitID != note.WaitID) &&
		!(have && rec.WaitID == note.WaitID && wake.Woken(rec.State))
	if unsent && !reviewUncontinuable(ctx, *v.Staged) {
		unsent = false
	}
	if !deadClaim && !unsent {
		return
	}
	release, err := instancelock.TryFunc(v.InstancePath, retaskCaller{Kind: retaskCallerWake}.lockHolder())
	if err != nil {
		return
	}
	if release != nil {
		defer release()
	}
	w := newWakeRun(home, wakeTarget{Root: c.Root, SessionID: c.SessionID}, nil)
	s := workerSnapshot{View: v}
	cur, err := w.readRecord()
	if err != nil {
		return
	}
	if cur != nil && cur.State == wake.StateClaimed {
		// Under the lock a claim is a dead one. Only a read of no wait spends
		// it here; any other read leaves it to PreStop.
		if deadClaim {
			w.target.WaitID = cur.WaitID
			_ = w.spend(s, *cur)
		}
		return
	}
	if !unsent {
		return
	}
	staged, err := watch.LoadStagedRecord(c.Root, v.Staged.Handle)
	if err != nil || staged.NeedNote == nil || *staged.NeedNote != *note {
		return
	}
	if cur != nil && cur.WaitID == note.WaitID && wake.Woken(cur.State) {
		return
	}
	w.target.WaitID = note.WaitID
	now := w.now().UTC()
	w.readCount(s, cur, now)
	spent := wake.Record{
		SessionID:        c.SessionID,
		WaitID:           note.WaitID,
		RunningSessionID: v.running(),
		Instance:         v.InstancePath,
		State:            wake.StateSpent,
		Reason:           wakeReasonWaitClearedUnsent,
		SettledAt:        &now,
		Wakes:            w.count.wakes,
		WakesSince:       w.count.since,
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(v.InstancePath), spent); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: the review's ended wait couldn't be recorded (%v)\n", err)
		return
	}
	w.logChanged(wake.Entry{At: now, Event: wake.EventRefused, Reason: wakeReasonWaitClearedUnsent, Outcome: wake.StateSpent})
}

// reviewUncontinuable reports whether rec's review reads idle and no watch
// pass can continue it. Anything niwa can't read answers false: no alert is
// raised on a guess.
func reviewUncontinuable(ctx context.Context, rec watch.StagedRecord) bool {
	plan, err := reviewFollowupPlanFunc(ctx)
	if err != nil {
		return false
	}
	jobsDir := defaultJobsDir()
	if !reviewSessionIdle(recordJobActivity(jobsDir, rec), func() removalpass.ClaudeSessionRow { return removalpass.ClaudeSessionRow{} }) {
		return false
	}
	return !recordContinuable(jobsDir, rec, timeNow(), plan.sandbox, nil)
}

// settleKeptUp records the kept-up hold for a dispatched session retaskCore
// refused busy, or state-unknown, before any hook ran, when the session's
// turn is over and only a background shell or a Monitor keeps it up. As
// settleReviewRefusal does, it takes the instance lock itself, reads the
// record and the wait again, and holds. It stops and sends nothing, and
// does nothing when the lock is taken, a read can't tell, or the session
// isn't kept up that way: the run's refusal stands and is logged as before.
// It returns the reason the hold recorded, or "" when it recorded none.
func (w *wakeRun) settleKeptUp(ctx context.Context, v workerView, reason string) string {
	if w.review != nil || w.logged != "" || w.claimed || w.reached {
		return ""
	}
	if reason != retaskBusy && reason != retaskStateUnknown {
		return ""
	}
	release, err := instancelock.TryFunc(v.InstancePath, retaskCaller{Kind: retaskCallerWake}.lockHolder())
	if err != nil {
		return ""
	}
	if release != nil {
		defer release()
	}
	if !wakeKeptUpRead(ctx, v) {
		return ""
	}
	s := workerSnapshot{View: v}
	rec, err := w.readRecord()
	if err != nil {
		return ""
	}
	if rec != nil && rec.State == wake.StateClaimed {
		// Under the lock a claim is a dead one, as PreStop has it.
		_ = w.spend(s, *rec)
		return ""
	}
	met, err := w.checkWait(s)
	if err != nil {
		return ""
	}
	now := w.now().UTC()
	w.readCount(s, rec, now)
	h := w.keptUpHold(rec, now)
	var hr *retaskHookRefusal
	if err := w.hold(s, rec, met, h); errors.As(err, &hr) && hr.Reason == h.reason {
		return h.reason
	}
	return ""
}

// keptUpHold is runningHold for a kept-up session: kept-up, marked
// kept-up-overdue once wakeRunningOverdue has passed since a kept-up hold
// for the same wait began, keeping that time.
func (w *wakeRun) keptUpHold(rec *wake.Record, now time.Time) heldFor {
	kept := heldFor{reason: wakeReasonKeptUp, detail: "the session's turn is over and a background shell or Monitor keeps it up; the wake pass never stops it, and wakes it once its process ends"}
	if rec == nil || rec.State != wake.StateHeld || rec.WaitID != w.target.WaitID || rec.HeldSince == nil {
		return kept
	}
	switch rec.Reason {
	case wakeReasonKeptUpOverdue:
	case wakeReasonKeptUp:
		if now.Sub(*rec.HeldSince) < wakeRunningOverdue {
			return kept
		}
	default:
		return kept
	}
	return heldFor{
		reason: wakeReasonKeptUpOverdue,
		detail: fmt.Sprintf("a background shell or Monitor has kept the session up past three passes with a met item of wait %s; the pass alerts a person over the alert route, when one is set", w.target.WaitID),
		since:  rec.HeldSince,
	}
}

// attachHold is the hold for a live idle session the attach check a holds:
// attached or attach-unknown, marked attached-overdue or
// attach-unknown-overdue once wakeRunningOverdue has passed since a hold of
// the same kind for the same wait began, keeping that time. A hold of the
// other kind, or a newer wait, starts again.
func (w *wakeRun) attachHold(rec *wake.Record, now time.Time, a attachRead) heldFor {
	overdue := wakeReasonAttachedOverdue
	if a.reason == wakeReasonAttachUnknown {
		overdue = wakeReasonAttachUnknownOverdue
	}
	h := heldFor{reason: a.reason, detail: attachDetail(a)}
	if a.reason == wakeReasonAttachUnknown {
		h.attachRead = a.read
	}
	if rec == nil || rec.State != wake.StateHeld || rec.WaitID != w.target.WaitID || rec.HeldSince == nil {
		return h
	}
	switch rec.Reason {
	case overdue:
	case a.reason:
		if now.Sub(*rec.HeldSince) < wakeRunningOverdue {
			return h
		}
	default:
		return h
	}
	h.reason, h.since = overdue, rec.HeldSince
	h.detail += fmt.Sprintf("; it has stood past three passes with a met item of wait %s, and the pass alerts a person over the alert route, when one is set", w.target.WaitID)
	return h
}

// switchOffHold is the hold the switch off gives.
var switchOffHold = heldFor{reason: wakeReasonSwitchOff, detail: "the wake pass is off on this host"}

// runningHold is the hold for a live idle session with a met item of the
// run's wait, at now. A record already held running or running-overdue for
// the same wait is marked running-overdue once wakeRunningOverdue has passed
// since its held_since, keeping that time, and one already running-overdue
// stays so. Any other record, or a newer wait, starts a running hold.
func (w *wakeRun) runningHold(rec *wake.Record, now time.Time) heldFor {
	running := heldFor{reason: wakeReasonRunning, detail: "the session is still running; the wake pass never stops it, and wakes it once its process ends"}
	if rec == nil || rec.State != wake.StateHeld || rec.WaitID != w.target.WaitID || rec.HeldSince == nil {
		return running
	}
	switch rec.Reason {
	case wakeReasonRunningOverdue:
	case wakeReasonRunning:
		if now.Sub(*rec.HeldSince) < wakeRunningOverdue {
			return running
		}
	default:
		return running
	}
	return heldFor{
		reason: wakeReasonRunningOverdue,
		detail: fmt.Sprintf("the session is still running past three passes with a met item of wait %s; the pass alerts a person over the alert route, when one is set", w.target.WaitID),
		since:  rec.HeldSince,
	}
}

// preDeliver runs under the lock after the final re-read and before the
// ledger entry: the record, the wait, the wake limit and the quiet period
// once more, the switch, a send slot, then the claim. A run that finds no
// slot left is refused pass-full, logs deferred and claims nothing; the
// next pass sends it first. A run that finds an earlier wake unsettled is
// refused errWakeSlotNotYet, writing nothing, and the delivery runs it again.
func (w *wakeRun) preDeliver(ctx context.Context, s workerSnapshot) error {
	rec, err := w.readRecord()
	if err != nil {
		return err
	}
	if rec != nil && rec.WaitID == w.target.WaitID && wake.Woken(rec.State) {
		return wakeRefusal(wakeReasonAlreadyWoken, "wait %s was %s already", w.target.WaitID, rec.State)
	}
	met, err := w.checkWait(s)
	if err != nil {
		return err
	}
	if w.review != nil && !metNeedsCovered(w.target.WaitID, w.answer.MetItems(), w.answers) {
		// A need settled since the pass read koto isn't in the turn, and the
		// clear would end its wait unsaid: the next pass reads it.
		return wakeRefusal(wakeReasonWaitChanged, "wait %s names a met need the pass's read of koto didn't, so the turn doesn't carry it; the next pass reads it", w.target.WaitID)
	}
	if w.clearing {
		// The session was stopped to clear its dialog: every condition is
		// read again before the claim, from fresh reads.
		if _, err := w.clearableDialog(s, w.tags); err != nil {
			return err
		}
		if task, ok := openTask(w.answer); ok {
			return w.hold(s, rec, met, ownTaskHold(task))
		}
		if !wakeStopArmed() {
			return w.hold(s, rec, met, notArmedHold)
		}
	}
	now := w.now().UTC()
	person := w.readCount(s, rec, now)
	// A live idle session this run stopped is resumed whatever the limits
	// and the switch read now: they were read right before the stop, and a
	// message that reached it since, which would start a quiet period, is
	// the turn the stop cut short, still in the transcript. Leaving it
	// stopped would be the worse outcome.
	if !w.stopIdle {
		h, err := w.turnLimits(person, now)
		if err != nil {
			return err
		}
		if h != nil {
			return w.hold(s, rec, met, *h)
		}
		if !w.switchOn() {
			return w.hold(s, rec, met, switchOffHold)
		}
	}
	if err := w.takeSlot(now, met); err != nil {
		return err
	}
	claim := wake.Record{
		SessionID:        w.target.SessionID,
		WaitID:           w.target.WaitID,
		RunningSessionID: s.View.running(),
		Instance:         s.View.InstancePath,
		State:            wake.StateClaimed,
		Met:              met,
		ClaimedAt:        &now,
		Wakes:            w.count.wakes,
		WakesSince:       w.count.since,
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(s.View.InstancePath), claim); err != nil {
		w.giveSlot()
		return wakeRefusal(wakeReasonRecord, "the claim couldn't be written (%v)", err)
	}
	w.claimed, w.prior, w.met = true, rec, met
	if w.review != nil {
		return w.clearReview(ctx)
	}
	return nil
}

// wakeClearHook runs right after a review's wait is ended, before PreDeliver
// returns: nil in production, a test's way to end the run there.
var wakeClearHook func()

// clearReview ends a review's koto wait right after the claim
// (clearReviewWaitBeforeTurn), and refuses with its word when it can't, so
// PostCommit settles the claim from what the clear did.
func (w *wakeRun) clearReview(ctx context.Context) error {
	rec, cleared, err := clearReviewWaitBeforeTurn(ctx, retaskCallerWake, w.review.root, w.review.rec)
	w.review.rec, w.cleared = rec, cleared
	if cleared && wakeClearHook != nil {
		wakeClearHook()
	}
	var cr *reviewClearRefusal
	if errors.As(err, &cr) {
		w.clearAfter = cr.After
		return wakeRefusal(cr.Word, "%s", cr.Detail)
	}
	return err
}

// postCommit settles this run's claim under the lock and logs the outcome. A
// run that claimed nothing writes nothing here.
func (w *wakeRun) postCommit(_ context.Context, s workerSnapshot, res retaskResult) error {
	if !w.claimed {
		return nil
	}
	lock := wake.HeldInstanceLock(s.View.InstancePath)
	now := w.now().UTC()
	stopped := w.stopIdle && res.Stopped
	entry := wake.Entry{At: now, Met: w.met, StoppedLive: stopped, CutShort: res.CutShort}
	sent := res.Outcome == retaskCopyRemoved || res.Outcome == retaskUnconfirmed || retaskWakeSent[res.State]
	var err error
	switch {
	case res.Outcome == retaskDelivered:
		err = w.settle(lock, wake.StateDelivered, "", now, stopped, res.CutShort)
		entry.Event, entry.Outcome = wake.EventDelivered, wake.StateDelivered
		w.dropReviewNote()
	case !sent && w.review != nil && (w.cleared || w.clearAfter == clearAfterOther || w.clearAfter == clearAfterUnknown):
		// The review's wait is gone, or niwa can't tell, and nothing was
		// sent: koto won't record a wait on a settled need again, so no wake
		// comes. Spent, not counted, and the slot goes back.
		w.giveSlot()
		reason := wakeReasonWaitClearedUnsent
		if !w.cleared && w.clearAfter == clearAfterUnknown {
			reason = wakeReasonWaitClearUnknown
		}
		err = w.spendUnsent(lock, reason, now)
		entry.Event, entry.Reason, entry.Outcome = wake.EventRefused, reason, wake.StateSpent
	case sent:
		// A wake ran and niwa can't say it was taken: never send another
		// for this wait.
		reason := res.State
		if res.TurnSaved && stopped {
			// Claude Code refused to start the session this run stopped in
			// a directory it doesn't trust: the turn is saved for its next
			// start.
			reason = retaskDirNotTrusted
		}
		err = w.settle(lock, wake.StateSentUnconfirmed, reason, now, stopped, res.CutShort)
		entry.Event, entry.Outcome, entry.Reason = wake.EventSentUnconfirmed, wake.StateSentUnconfirmed, reason
	default:
		// Nothing was sent: the record goes back to what it was before the
		// claim, so a later pass may try again, with the count as this run
		// read it, and the slot it took is handed back.
		w.giveSlot()
		if w.prior != nil {
			back := *w.prior
			back.Wakes, back.WakesSince = w.count.wakes, w.count.since
			err = wake.WriteRecord(w.home, lock, back)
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

// takeSlot takes one of the pass's sends for this run, unless it took one
// already (a live idle session's run takes it right before the stop, so a
// full pass never leaves a session it stopped unresumed). A run that finds
// no slot left is refused pass-full and logs deferred; one that finds an
// earlier wake unsettled is refused errWakeSlotNotYet, writing nothing.
func (w *wakeRun) takeSlot(now time.Time, met []string) error {
	if w.slots == nil || w.slotTaken {
		return nil
	}
	switch w.slots.tryTake(w.slotIndex, w.slotForce) {
	case slotNotYet:
		// Never a wait under the instance lock: the run ends here with no
		// record and no log line, and the delivery waits outside the lock
		// and runs the wake again.
		w.slotNotYet = true
		return errWakeSlotNotYet
	case slotNone:
		// Change-only, so a wake deferred pass after pass keeps its oldest
		// line, the one the next pass's order reads.
		w.logChanged(wake.Entry{At: now, Event: wake.EventDeferred, Reason: wakeReasonPassFull, Met: met})
		return wakeRefusal(wakeReasonPassFull, "the %d sends of this pass all went to other wakes; the next pass sends this one first", wakeDeliveriesPerPass)
	}
	w.slotTaken = true
	return nil
}

// giveSlot hands back the send slot this run took, if it took one.
func (w *wakeRun) giveSlot() {
	if w.slotTaken {
		w.slots.give()
		w.slotTaken = false
	}
}

// spendUnsent marks the claim spent under reason, with nothing sent: the
// wake isn't counted towards the limit.
func (w *wakeRun) spendUnsent(lock wake.InstanceLock, reason string, now time.Time) error {
	rec, err := wake.ReadRecord(w.home, w.target.SessionID)
	if err != nil {
		return fmt.Errorf("reading the wake record back to mark it spent: %w", err)
	}
	rec.State, rec.Reason, rec.SettledAt = wake.StateSpent, reason, &now
	rec.Wakes, rec.WakesSince = w.count.wakes, w.count.since
	return wake.WriteRecord(w.home, lock, rec)
}

// dropReviewNote removes a review's need note once its wake was delivered:
// the turn told the review of each answer it carries. An answer note stays
// until a follow-up is delivered, since the wake didn't carry that answer. A
// failed write is said on stderr; the turn went out either way.
func (w *wakeRun) dropReviewNote() {
	if w.review == nil || w.review.rec.NeedNote == nil {
		return
	}
	nr := watch.CloneReviewNeedFields(w.review.rec)
	nr.NeedNote = nil
	if err := saveStagedRecordFunc(w.review.root, nr); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: the review was woken, but its need note couldn't be removed from its staged record (%v)\n", err)
		return
	}
	w.review.rec = nr
}

// settle writes the claim's outcome, counting the wake, and whether the run
// stopped the session live and cut a turn short.
func (w *wakeRun) settle(lock wake.InstanceLock, state, reason string, now time.Time, stoppedLive, cutShort bool) error {
	rec, err := wake.ReadRecord(w.home, w.target.SessionID)
	if err != nil {
		return fmt.Errorf("reading the wake record back to settle it: %w", err)
	}
	rec.State, rec.Reason, rec.SettledAt = state, reason, &now
	rec.StoppedLive, rec.CutShort = stoppedLive, cutShort
	rec.AddWake(now)
	return wake.WriteRecord(w.home, lock, rec)
}

// stopUnconfirmed is what deliverWake does after a run that stopped a live
// idle session and didn't confirm its turn: it blocks further stops of live
// sessions on the host, under the switch the stop ran under, and records
// the session's wake held turn-unconfirmed unless PostCommit already settled
// it, so the alert goes out on this pass. It takes the instance lock itself,
// as settleKeptUp does; a lock it can't take leaves the record as it is,
// and the block still stands.
//
// A switch that can't be read leaves the block with no on_at, which stands
// until niwa wake on (wake.StopsAllowed). A block that can't be written
// halts stops for the rest of the pass, and the record says so, so the
// alert names it; nothing written can hold later passes then, which is why
// a host whose block file can't be written isn't safe for the switch.
//
// The record it leaves never lets a later pass send this wait again on its
// own: a held turn-unconfirmed record that stopped the session live stands
// until a person runs niwa wake on (unconfirmedStopStands), and a
// sent-unconfirmed one is settled for its wait.
func (w *wakeRun) stopUnconfirmed(v workerView, res retaskResult) error {
	var onAt time.Time
	if sw, err := w.readSw(w.home); err == nil {
		onAt = sw.OnAt
	}
	berr := wakeBlockStops(w.home, wake.StopsBlocked{
		SessionID:  w.target.SessionID,
		WaitID:     w.target.WaitID,
		Reason:     res.State,
		TurnSaved:  res.TurnSaved,
		At:         w.now(),
		SwitchOnAt: onAt,
	})
	blockFailed := berr != nil
	if blockFailed {
		w.slots.haltStops()
	}
	release, err := instancelock.TryFunc(v.InstancePath, retaskCaller{Kind: retaskCallerWake}.lockHolder())
	if err != nil {
		return errors.Join(berr, err)
	}
	if release != nil {
		defer release()
	}
	rec, err := w.readRecord()
	if err != nil {
		return errors.Join(berr, err)
	}
	if rec != nil && rec.WaitID == w.target.WaitID && rec.State == wake.StateSentUnconfirmed {
		// PostCommit settled it and marked it stopped live. It is settled
		// for its wait, so no pass sends it again; the record only learns
		// what the alert has to say.
		if rec.TurnSaved != res.TurnSaved || rec.BlockFailed != blockFailed {
			rec.TurnSaved = rec.TurnSaved || res.TurnSaved
			rec.BlockFailed = blockFailed
			if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(v.InstancePath), *rec); err != nil {
				return errors.Join(berr, fmt.Errorf("the stopped session's wake couldn't be recorded: %w", err))
			}
		}
		return berr
	}
	if rec != nil && rec.State == wake.StateClaimed {
		return berr
	}
	now := w.now().UTC()
	held := wake.Record{
		SessionID:        w.target.SessionID,
		WaitID:           w.target.WaitID,
		RunningSessionID: v.running(),
		Instance:         v.InstancePath,
		State:            wake.StateHeld,
		Reason:           wakeReasonTurnUnconfirmed,
		Met:              w.met,
		HeldSince:        &now,
		StoppedLive:      true,
		CutShort:         res.CutShort,
		TurnSaved:        res.TurnSaved,
		BlockFailed:      blockFailed,
	}
	if rec != nil {
		held.Wakes, held.WakesSince = rec.Wakes, rec.WakesSince
		if held.Met == nil && rec.WaitID == w.target.WaitID {
			held.Met = rec.Met
		}
	}
	if err := wake.WriteRecord(w.home, wake.HeldInstanceLock(v.InstancePath), held); err != nil {
		return errors.Join(berr, fmt.Errorf("the stopped session's wake couldn't be recorded: %w", err))
	}
	w.log(wake.Entry{At: now, Event: wake.EventHeld, Reason: wakeReasonTurnUnconfirmed, Met: held.Met})
	return berr
}

// unconfirmedStopStands reports whether rec is a wake that stopped the
// session live and couldn't confirm its turn, and no person has acted since:
// the turn may have arrived, or, after a trust refusal, Claude Code saved it
// for the session's next start, so a second send could give the session the
// turn twice. Only niwa wake on run after the hold began releases it; a
// record with no hold time, or a switch that can't be read, keeps it.
func (w *wakeRun) unconfirmedStopStands(rec wake.Record) bool {
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonTurnUnconfirmed || !rec.StoppedLive {
		return false
	}
	if rec.HeldSince == nil {
		return true
	}
	sw, err := w.readSw(w.home)
	return err != nil || !sw.OnAt.After(*rec.HeldSince)
}

// wakePersonTurnOf is the person's last turn in the session s names, at now,
// by sessionlist.ScanPersonTurn: the read the removal keep's activity window uses. The
// transcript and the ledger read are the ones under the id the session runs
// under now, where a person's turn and the wake's ledger entry land.
//
// A last turn that could only sit before the part of a long transcript the
// read reached is none here, once the first dated lines read, and everything
// read that could be a person's, are as old as the quiet period: the turn then
// holds no wake, and with no time known it leaves the wake count as recorded.
// Otherwise a long session nobody types in could never be woken.
func wakePersonTurnOf(s workerSnapshot, now time.Time) activity.Activity {
	v := s.View
	c := sessionlist.NewCandidate(workspace.CanonicalPath(v.Root), v.Mapping, v.Record)
	c.SessionID, c.InstancePath = v.running(), v.InstancePath
	person, _, res := sessionlist.ScanPersonTurn(c, now)
	if activity.QuietBeyondRead(res, person, now, wakeQuietPeriod) {
		return activity.Activity{State: activity.StateNone}
	}
	return person
}

// wakeUnitOverOf reports whether the session's instance carries an over mark
// that counts, read with removal.ReadMark as the removal pass reads it. A
// mark that doesn't count is no mark.
func wakeUnitOverOf(s workerSnapshot, now time.Time) bool {
	v := s.View
	if v.InstancePath == "" || v.Root == "" {
		return false
	}
	return removal.ReadMark(removal.NewLedgerStore(enginebase.HomeDir(), v.Root), v.InstancePath, now, nil).Kind == removal.MarkValid
}

// wakeStandingOf is stopStanding for the session s names: the check retask's
// core makes too, so the hold and the core never disagree.
func wakeStandingOf(s workerSnapshot, now time.Time) standingStop {
	return stopStanding(s.View, now)
}
