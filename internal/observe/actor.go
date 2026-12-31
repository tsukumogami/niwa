package observe

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// The actor gets sessions moving beside the pass, so a retask that takes most
// of a pass interval never delays a pass's lines. It is one goroutine with a
// queue of one slot per session, started only on a host that is armed and
// has an acting function (Config.Unstick). The actor calls Config.Unstick and
// nothing else: it reads and writes no state. The pass is the unstick store's
// only writer: it writes a session's in_flight and the host's act before it
// enqueues, and it drains the actor's outcomes, before it decides anything,
// into the store and a decision line.

// UnstickRequest is what an act asks of Config.Unstick. Class is the dialog
// the act is for. Finish is set to finish a pending wake: the session is
// already stopped, so nothing stops it again, and StoppedAt and TurnID are the
// pending wake's stop time and turn, which the session must still be stopped
// on. StillArmed reports whether acting is still on for the host; the actor
// checks it before the act starts, and the acting function must check it
// again just before the stop and just before the wake, refusing with
// WhyDisarmed when it says no. A nil StillArmed is never armed. Actor names
// the watcher taking the act and who armed the host; the acting function
// records it with the wake.
type UnstickRequest struct {
	Class  Class
	CallID string
	// PromptID is the identity of the permission prompt or the question the
	// act is for (PromptLook.ID), "" when the pass couldn't tell. The last look
	// before the stop refuses any other dialog, and one with no identity.
	PromptID string
	// Case is the dialog's case the pass that decided the act read from the
	// workspace's needs read, "" without one; the act's re-checks refuse
	// with case-changed when theirs differs.
	Case       NeedsCase
	Finish     bool
	StoppedAt  time.Time
	TurnID     string
	Actor      Actor
	StillArmed func() bool `json:"-"`
}

// Actor names who takes an act: the watcher, by the host it runs on, its
// process id and when it started, and who armed the host it acts on. The
// decision line of every act's outcome carries it, and the acting function
// records it in the session's ledger entry for the wake.
type Actor struct {
	Host    string    `json:"host,omitempty"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	ArmedBy ArmedBy   `json:"armed_by"`
}

// Watcher is the watcher's name in a record that holds one string: its
// process id, its host when known, and its start.
func (a Actor) Watcher() string {
	s := fmt.Sprintf("niwa observe run %d", a.PID)
	if a.Host != "" {
		s += " on " + a.Host
	}
	if !a.Started.IsZero() {
		s += " started " + a.Started.UTC().Format(time.RFC3339)
	}
	return s
}

// Armed reports whether r's StillArmed says acting is still on; with none
// it isn't.
func (r UnstickRequest) Armed() bool {
	return r.StillArmed != nil && r.StillArmed()
}

// UnstickResult is what Config.Unstick reports. State is retask's state word,
// OutcomeDelivered for a delivered wake, the refusal word of a session a
// program holds, or the reason word a hook refusal named, which Reason then
// also carries (empty otherwise). Stopped says the act stopped the session;
// StoppedAt and TurnID are the confirmed stop's time and the transcript's last
// turn id then, when retask got that far (an empty TurnID reads as unknown).
// Sent says the wake was sent, whatever retask confirmed of it after: a
// session that was sent a wake is owed none.
type UnstickResult struct {
	State     string
	Reason    string
	Stopped   bool
	StoppedAt time.Time
	TurnID    string
	Sent      bool
	// Stale says what a WhyWakeStale refusal found, one of the Drop words.
	Stale string
	// Drifted says the wake arrived, but the options saved for the session
	// had changed. SecondStop is then the stop retask made for it, nil when it
	// made none, which leaves the session running. A stop whose command failed
	// may have worked all the same, so it's one that isn't settled.
	Drifted    bool
	SecondStop *SecondStop
	// Question, Command and Detail name the workspace answer that refused
	// the act, and Answers every answer word the act's hooks consulted, as
	// question=word pairs; the act's decision line carries them. For a refusal
	// over a turn in doubt Detail is its Doubt, with no question or command.
	Question string
	Command  string
	Detail   string
	Answers  []string
}

// SecondStop is a stop retask made after its wake: when, the transcript's last
// turn then ("" when it couldn't be read), and whether it was seen to settle.
type SecondStop struct {
	At      time.Time
	TurnID  string
	Settled bool
}

// untouched reports whether the act neither stopped nor woke the session.
// Stopped is set for a stop that failed or didn't settle too, and Sent for a
// wake that couldn't be confirmed, so either of those isn't untouched.
func (r UnstickResult) untouched() bool {
	return r.State != OutcomeDelivered && !r.Stopped && !r.Sent
}

// OutcomeDelivered is the outcome of an act whose wake the same session took.
const OutcomeDelivered = "delivered"

// OutcomeHeldForPerson is retask's state word for a session left alone
// because it holds a wait record for a person. The pass records it as leave,
// with reason held.
const OutcomeHeldForPerson = "held-for-person"

// OutcomeHoldUnreadable is retask's state word for a session whose hold
// record, or the needs and open calls its hold is checked against, couldn't
// be read. The pass records it as cant-tell, with reason hold-unreadable.
const OutcomeHoldUnreadable = "hold-unreadable"

// OutcomeStateUnknown is retask's state word for a session it can't tell
// about. The acting function gives it too when it can't tie the id the marker
// says the session runs under to the one niwa's records name.
const OutcomeStateUnknown = "state-unknown"

// OutcomeStopFailed is retask's state word for a session whose stop command
// failed, which doesn't say whether the session stopped.
const OutcomeStopFailed = "stop-failed"

// continued reports whether the runner has m's session under another id than
// niwa's records name.
func (m Marker) continued() bool { return m.Recorded() != m.SessionID }

// actJob is one act on the actor's queue.
type actJob struct {
	m   Marker
	req UnstickRequest
	// started is the pass time the act began at, its in_flight.
	started time.Time
}

// actOutcome is one act's outcome, as the actor hands it back to the pass.
type actOutcome struct {
	m       Marker
	req     UnstickRequest
	started time.Time
	res     UnstickResult
	// at is when Unstick returned.
	at time.Time
}

// actor is the queue, the goroutine and the outcomes waiting for a pass.
type actor struct {
	unstick func(context.Context, Marker, UnstickRequest) UnstickResult
	now     func() time.Time

	mu    sync.Mutex
	queue []actJob
	// held are the sessions with an act queued, running, or done and not
	// drained yet: a session is acted on once at a time, and a pass never
	// takes one of them for an act a restart lost.
	held     map[string]bool
	outcomes []actOutcome
	// kick wakes the goroutine when a job is queued; ready tells the watcher
	// an outcome is waiting. Both hold at most one signal.
	kick  chan struct{}
	ready chan struct{}
	// running is the act Config.Unstick is in the middle of, nil when none
	// is. stopping is set once the watcher is on its way out: no queued act
	// starts after it.
	running  *actJob
	stopping bool
}

// startActor starts the actor's goroutine, which runs until ctx ends. Jobs
// still queued then are dropped: their sessions' in_flight is what the next
// watcher finds.
func startActor(ctx context.Context, unstick func(context.Context, Marker, UnstickRequest) UnstickResult, now func() time.Time) *actor {
	a := &actor{
		unstick: unstick,
		now:     now,
		held:    map[string]bool{},
		kick:    make(chan struct{}, 1),
		ready:   make(chan struct{}, 1),
	}
	go a.run(ctx)
	return a
}

func (a *actor) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.kick:
		}
		for {
			job, ok := a.next()
			if !ok {
				break
			}
			// An act queued before acting was turned off on the host is
			// dropped unrun, as a refusal naming disarmed.
			res := UnstickResult{State: string(WhyDisarmed), Reason: string(WhyDisarmed)}
			if job.req.Armed() {
				res = a.unstick(ctx, job.m, job.req)
			}
			a.mu.Lock()
			a.outcomes = append(a.outcomes, actOutcome{m: job.m, req: job.req, started: job.started, res: res, at: a.now().UTC()})
			a.running = nil
			a.mu.Unlock()
			signal(a.ready)
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// next takes the queue's first job.
func (a *actor) next() (actJob, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.queue) == 0 || a.stopping {
		return actJob{}, false
	}
	job := a.queue[0]
	a.queue = a.queue[1:]
	a.running = &job
	return job, true
}

// stop keeps every queued act from starting and returns the one running, if
// any. A dropped act's in_flight is what the next watcher finds, as for a
// watcher that ended with acts queued.
func (a *actor) stop() *actJob {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopping = true
	return a.running
}

// busy reports whether an act is running.
func (a *actor) busy() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running != nil
}

// enqueue puts an act on the queue, unless the session already holds a slot.
func (a *actor) enqueue(m Marker, req UnstickRequest, started time.Time) bool {
	a.mu.Lock()
	if a.held[m.SessionID] {
		a.mu.Unlock()
		return false
	}
	a.held[m.SessionID] = true
	a.queue = append(a.queue, actJob{m: m, req: req, started: started})
	a.mu.Unlock()
	signal(a.kick)
	return true
}

// holds reports whether the session has an act queued, running or not
// drained yet.
func (a *actor) holds(session string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.held[session]
}

// drain takes every outcome waiting and frees its session's slot.
func (a *actor) drain() []actOutcome {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.outcomes
	a.outcomes = nil
	for _, o := range out {
		delete(a.held, o.m.SessionID)
	}
	return out
}

// retain puts back an outcome the pass couldn't settle, holding its
// session's slot again, so a later pass drains it and no pass reads the
// session's in_flight as an act a restart lost. It signals nothing: the next
// pass takes it in its own time.
func (a *actor) retain(o actOutcome) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.held[o.m.SessionID] = true
	a.outcomes = append(a.outcomes, o)
}

// readyChan is the channel that signals a waiting outcome; nil, which never
// signals, without an actor.
func (a *actor) readyChan() <-chan struct{} {
	if a == nil {
		return nil
	}
	return a.ready
}

// signal puts one signal on ch unless one is waiting already.
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// startAct begins an act for m's session: it appends the act to the host's
// history and writes the session's in_flight, both as of now, and then puts
// the act on the actor's queue. A host history or a state that can't be
// written starts no act and returns false. The history goes first, so a
// failure between the two counts an act that never ran, never misses one
// that did, and the hourly limit errs low. settleAct takes the act out of the
// history again when it turns out to have been refused before it stopped or
// woke anything.
func (w *Watcher) startAct(m Marker, req UnstickRequest, st *UnstickState, host *hostHistory, now time.Time) bool {
	acts := append(append([]time.Time(nil), host.acts...), now)
	if err := WriteUnstickHost(w.cfg.Home, UnstickHost{Acts: acts}, now); err != nil {
		w.reportOnce(err.Error())
		return false
	}
	host.acts = acts
	st.InFlight, st.Updated = now, now
	if !w.writeState(m, *st) {
		st.InFlight = time.Time{}
		return false
	}
	req.StillArmed = w.stillArmed
	req.Actor = w.actorRecord()
	w.actor.enqueue(m, req, now)
	return true
}

// recoverLostAct handles an in_flight no act of this watcher's stands behind:
// an act a restart lost before its outcome was drained. What a session the pass
// classes as stopped is left with depends on what its transcript shows since
// the act began, and on whether its stop note says the act stopped it
// (stoppedByAct):
//
//   - a turn that ended by itself: the session wasn't left cut off. Nothing new
//     is owed;
//   - no turn, with a wake owed before: that wake's stop was recorded, and it
//     stays owed;
//   - no turn, or one cut off, and the note shows the act's stop: a wake is owed
//     for it, dated when the act began. A lost wake most likely started the turn
//     cut off, so it takes the place of one owed before;
//   - anything else, a person's interruption above all: the stop may be a
//     person's, and a wake would disturb them. None is owed, not even one from
//     before, and a mark dated when the act began keeps the session.
//
// A session that is running went on without a wake. Wherever no wake is owed the
// act's outcome is lost: a cant-tell line, outcome-lost, and no attempt counted.
func (w *Watcher) recoverLostAct(m Marker, class Class, st *UnstickState, now time.Time) []DecisionLine {
	started := st.InFlight
	st.InFlight = time.Time{}
	lost := []DecisionLine{{T: now, Kind: kindDecision, Session: m.SessionID, Class: class, Decision: DecisionCantTell, Reason: WhyOutcomeLost, Attempts: st.Attempts}}
	if class.State() != StateStopped {
		return lost
	}
	since, err := w.turnSince(m, started, st.PendingWake)
	switch {
	case since == sinceEnded && st.PendingWake == nil:
		return lost
	case since == sinceEnded, since == sinceNothing && err == nil && st.PendingWake != nil:
		return nil
	case since == sinceUnproven || !w.stoppedByAct(m, started, now):
		// The last turn may be one the lost wake started. A mark naming an
		// earlier one would end on it.
		st.dropWake(DroppedWake{StoppedAt: started, TurnID: w.lastTurnID(m)}, DropTurnUnproven, now)
		return lost
	}
	dialog := st.Class
	if st.PendingWake != nil {
		dialog = st.PendingWake.Class
	}
	if !standingOnDialog(dialog) {
		dialog = ClassPermissionPrompt
	}
	pw := PendingWake{StoppedAt: started, TurnID: w.lastTurnID(m), Class: dialog}
	if pw.TurnID == "" {
		// Only the time tells a later turn from an earlier one then, and no turn
		// from before the stop is later than now.
		pw.StoppedAt = now
	}
	st.oweWake(pw)
	return nil
}

// stopStanding is Config.StopStanding's answer for m's session, "" without one.
func (w *Watcher) stopStanding(m Marker, now time.Time) DecisionReason {
	if w.cfg.StopStanding == nil {
		return ""
	}
	return w.cfg.StopStanding(m, now)
}

// finishPending decides about the wake m's session is owed. A niwa stop that
// stands, or that niwa can't rule out, drops it first, whether or not acting
// is on: leave naming stopped-on-purpose, or cant-tell naming what couldn't be
// read, and the session stays down. Else it is stale, and dropped with a
// cant-tell line naming wake-stale, when its turn id is unknown, it is
// PendingWakeMaxAge old, or the session is no longer stopped or its instance
// is gone; the session is left as it is for a person. Either way the drop
// leaves a mark in st (dropWake). Else the decision table
// runs again for the dialog the stop was for, with its wait already stood, so
// mode, wait record, limits and person activity are checked again. The mode is
// the answer of the workspace's mode command where that has final_say, asked
// as for a dialog (askMode): the wait then counts from when the session last
// turned auto too, and a command that couldn't answer is a cant-tell line that
// leaves the wake owed. While acting is off the command isn't asked and niwa's
// own mode record decides, so a would-act reads mode-not-asked where one is
// configured; the wake stays owed, and the first pass that can act asks. An act
// finishes the wake without a second stop and
// writes the state itself, which started reports; any other decision is a
// line. A try that was refused less than RefusedWait ago isn't made again yet,
// and that is the one case with no line and nothing started.
func (w *Watcher) finishPending(m Marker, class Class, st *UnstickState, host **hostHistory, canAct bool, now time.Time) (lines []DecisionLine, started bool) {
	pw := *st.PendingWake
	dialog := pw.Class
	if !standingOnDialog(dialog) {
		dialog = ClassPermissionPrompt
	}
	line := DecisionLine{T: now, Kind: kindDecision, Session: m.SessionID, Class: dialog, Attempts: st.Attempts}
	if why := w.stopStanding(m, now); why != "" {
		st.dropWake(pw.stop(), string(why), now)
		line.Decision, line.Reason = refusalDecision(why), why
		return []DecisionLine{line}, false
	}
	if why := staleWord(pw, class, now); why != "" {
		st.dropWake(pw.stop(), why, now)
		line.Decision, line.Reason = DecisionCantTell, WhyWakeStale
		return []DecisionLine{line}, false
	}
	in := w.decideInput(m, dialog, false, w.hostFor(host), canAct, now)
	// The stop already happened, so the prompt it was for is gone: a wake
	// left unsent would leave the session stopped with nobody to wake it.
	in.PromptOwner = PromptOwnerNone
	in.StateOK = true
	in.FirstSeen = pw.StoppedAt.Add(-DialogWait)
	in.Attempts, in.Wakes = st.Attempts, st.Wakes
	// The dialog the stop ended has no case left to read, so a finishing wake
	// keeps the held rule even where a needs read is configured: the act's
	// re-check before the wake and retask's hold check apply the same rule,
	// so a wake the table lets through isn't refused after the stop.
	in.NeedsConnected = false
	// The request is the one the act's own re-check sends for this wake.
	var mode ModeAnswer
	if canAct {
		mode = w.askMode(m, DialogFor(dialog, "", st.FirstSeen), st, &in, now)
	}
	line.Decision, line.Reason = Decide(in)
	if line.Decision == DecisionWouldAct {
		if v := w.unasked(m, true); v.Leave {
			line.Decision, line.Reason, line.Detail = refusalDecision(v.Reason), v.Reason, v.Detail
		}
	}
	if mode.Fail != "" {
		line.Decision, line.Reason = DecisionCantTell, mode.Fail
	}
	if line.Decision == DecisionAct {
		if refusedLately(pw.RefusedAt, now) {
			return nil, false
		}
		req := UnstickRequest{Class: dialog, Finish: true, StoppedAt: pw.StoppedAt, TurnID: pw.TurnID}
		if w.startAct(m, req, st, *host, now) {
			return nil, true
		}
		line.Decision, line.Reason = DecisionCantTell, WhyAttemptsUnreadable
	}
	line.showMode(mode)
	line.showDoubt(in.Facts)
	return []DecisionLine{line}, false
}

// settleActs drains the acts that ended since the last pass, writes what each
// left into its session's state, and returns a decision line for each. An
// outcome whose session's state can't be read is put back on the actor,
// with no line, to be settled on a later pass. ledgerMissing is true when a
// delivered wake found no observe entry in its session's ledger, or the
// ledger couldn't be read.
func (w *Watcher) settleActs() (lines []any, ledgerMissing bool) {
	ended := w.actor.drain()
	if len(ended) == 0 {
		return nil, false
	}
	now := w.cfg.Now().UTC()
	for _, o := range ended {
		line, ledgered, ok := w.settleAct(o, now)
		if !ok {
			w.actor.retain(o)
			continue
		}
		lines = append(lines, line)
		if !ledgered {
			ledgerMissing = true
		}
	}
	return lines, ledgerMissing
}

// settleAct writes one act's outcome into its session's state and returns its
// decision line, whose outcome is retask's state word. A delivered wake is an
// attempt: act, nobody-there, the count and the last attempt moved on, and the
// wake's time added to the session's wakes; its ledger entry is looked for in
// the window from the act's start to now. A hook's refusal is recorded with
// its own reason word, leave or cant-tell as the decision table gives that
// word; held-for-person is leave with held; any other word is cant-tell with
// that word. A wake sent but not confirmed is counted among the wakes and owes
// nothing more. A session the act stopped without sending a wake is owed one:
// a pending wake with the stop's time and turn id, or, when retask stopped
// before it noted them, the act's start and the transcript's last turn id.
// After a stop command that failed niwa can't tell its own stop from one a
// person makes next, so that act leaves a mark and no wake. A wake-stale
// refusal drops the pending wake, and so does one for a niwa stop that stands,
// which leaves none owed even when the act stopped the session first. So does
// a wake that was sent and not confirmed. Each leaves a mark (dropWake) about
// the stop the wake was for, unless that stop wasn't confirmed and an older mark
// stands. A wake that arrived leaves one only when retask then stopped the
// session again over changed options, and it is about that second stop, whatever
// mark there was before. Once the session was stopped, the dialog and its
// first-seen time are dropped.
//
// An act that was refused before it stopped or woke anything doesn't count
// toward the host's hourly limit: once the state is written, its entry is
// taken out of the host's history (takeBackAct). Its dialog, or the wake the
// session is owed, notes the time and isn't tried again until RefusedWait
// later. Two groups of refusals differ. A dialog's act refused mode-changed or
// case-changed leaves both as they are: the next pass reads the mode and the
// case itself and decides again, and the hourly limit bounds a session whose
// mode or case keeps changing. An owed wake waits after those two as well, so
// a mode command whose since keeps moving can't use up that limit for every
// other session. And disarmed is about the host, not the session, so it starts
// no wait. A state that can't be read settles nothing: ok is false, and the
// outcome waits for a pass that can read it, since writing no state would
// leave in_flight set with nothing behind it.
func (w *Watcher) settleAct(o actOutcome, now time.Time) (line DecisionLine, ledgered, ok bool) {
	m, res := o.m, o.res
	actor := o.req.Actor
	line = DecisionLine{T: now, Kind: kindDecision, Session: m.SessionID, Class: o.req.Class, Outcome: res.State, Actor: &actor,
		Question: res.Question, Command: res.Command, Detail: res.Detail, Answers: res.Answers, Case: o.req.Case}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the unstick state of session %s couldn't be read to record an act's outcome, which waits for a later pass: %v", m.SessionID, err))
		return line, true, false
	}
	st.InFlight = time.Time{}
	delivered := res.State == OutcomeDelivered
	ledgered = true
	switch {
	case delivered:
		line.Decision, line.Reason = DecisionAct, WhyNobodyThere
		st.Attempts++
		st.LastAttempt = o.at
		// The window runs to the act's end when that came after the pass
		// began, so a wake that ended between the two still finds its entry.
		end := now
		if o.at.After(end) {
			end = o.at
		}
		ledgered = w.wakeLedgered(m, o.started, end)
	case res.Reason != "":
		line.Reason = DecisionReason(res.Reason)
		line.Decision = refusalDecision(line.Reason)
		line.Would = promptOwnerWould(line.Reason)
	case res.State == OutcomeHeldForPerson:
		line.Decision, line.Reason = DecisionLeave, WhyHeld
	case res.State == OutcomeHoldUnreadable:
		line.Decision, line.Reason = DecisionCantTell, WhyHoldUnreadable
	default:
		line.Decision, line.Reason = DecisionCantTell, DecisionReason(res.State)
	}
	if delivered || res.Sent || res.Stopped || o.req.Finish {
		// The dialog the act was for went with the stop: a dialog the session
		// stands on later is a new one and waits its own time.
		st.clearDialog()
	}
	switch {
	case delivered || res.Sent:
		st.Wakes = append(st.Wakes, o.at)
		st.PendingWake = nil
		switch {
		case delivered:
		case res.Drifted:
			// The wake arrived, so without a second stop the session runs.
			// It was sent after a stop that took effect, so an older mark is
			// over, and the wake's own turn would end it although the second
			// stop may have cut that turn off.
			if s := res.SecondStop; s != nil {
				st.DroppedWake = nil
				st.dropWake(DroppedWake{StoppedAt: s.At, TurnID: s.TurnID, UnconfirmedStop: !s.Settled}, DropWokeWithDrift, o.at)
			}
		default:
			w.dropActWake(o, &st, DropWakeUnconfirmed, o.at)
		}
	case line.Reason == WhyWakeStale:
		why := res.Stale
		if why == "" {
			why = DropTurnUnproven
		}
		w.dropActWake(o, &st, why, o.at)
	case stopStands(line.Reason):
		w.dropActWake(o, &st, string(line.Reason), o.at)
	case res.State == OutcomeStopFailed && res.Stopped && !o.req.Finish:
		w.dropActWake(o, &st, DropTurnUnproven, o.at)
	case res.Stopped && !o.req.Finish:
		pw, _ := w.actStop(o)
		st.oweWake(pw)
	}
	passDecides := !o.req.Finish && (line.Reason == WhyModeChanged || line.Reason == WhyCaseChanged)
	takeBack := res.untouched() && !passDecides
	if takeBack && line.Reason != WhyDisarmed {
		if !o.req.Finish {
			st.RefusedAt = now
		} else if st.PendingWake != nil {
			st.PendingWake.RefusedAt = now
		}
	}
	line.Attempts = st.Attempts
	st.Updated = now
	// A state that couldn't be written still shows the act in flight, which
	// the next pass reads as an act a restart lost, so its entry stays.
	if w.writeState(m, st) && takeBack {
		w.takeBackAct(o.started, now)
	}
	return line, ledgered, true
}

// takeBackAct takes one act that began at started out of the host's history.
// The history holds times and no sessions, and acts one pass began share
// theirs, so any one entry with exactly that time is the act's. No other entry
// is touched, and a history that can't be read or written keeps the entry: the
// hourly limit then errs low.
func (w *Watcher) takeBackAct(started, now time.Time) {
	h, err := ReadUnstickHost(w.cfg.Home)
	if err != nil {
		w.reportOnce(fmt.Sprintf("the host's unstick history couldn't be read to take a refused act out of it: %v", err))
		return
	}
	i := slices.IndexFunc(h.Acts, started.Equal)
	if i < 0 {
		return
	}
	h.Acts = slices.Delete(h.Acts, i, i+1)
	if err := WriteUnstickHost(w.cfg.Home, h, now); err != nil {
		w.reportOnce(err.Error())
	}
}

// refusalDecision is the decision a hook's reason word comes with in the
// decision table: leave for a leave row's word, cant-tell for every other.
func refusalDecision(reason DecisionReason) Decision {
	for _, r := range decisionReasons {
		if r.reason == reason && r.decision == DecisionLeave {
			return DecisionLeave
		}
	}
	return DecisionCantTell
}

// wakeLedgered reports whether m's session's ledger holds an observe entry
// from from to to. A ledger that can't be read, or no way to read it, is no.
func (w *Watcher) wakeLedgered(m Marker, from, to time.Time) bool {
	if w.cfg.WakeLedgered == nil {
		return false
	}
	found, ok := w.cfg.WakeLedgered(m, from, to)
	return found && ok
}

// lastTurnID is the uuid of the last turn of m's session's transcript, "" when
// it can't be read.
func (w *Watcher) lastTurnID(m Marker) string {
	path, err := w.transcriptPath(m)
	if err == nil {
		var id string
		if id, err = sources.ReadLastTurnID(path); err == nil {
			return id
		}
	}
	w.reportSession(m.SessionID, fmt.Sprintf("the last turn of session %s couldn't be read: %v", m.SessionID, err))
	return ""
}
