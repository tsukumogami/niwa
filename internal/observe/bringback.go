package observe

import (
	"fmt"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// The bring-back decision: for every dispatched session a pass finds stopped
// or stalled, whether it would be brought back, recorded on a decision line
// when that changes. Nothing here acts: no act is wired in, so a session that
// passes every row is recorded would-act.

// Holder is whether a program other than niwa has the session open or is
// driving it. The zero value is unreadable.
type Holder int

const (
	HolderUnreadable Holder = iota
	HolderNone
	HolderHeld
)

// LiveWord is what a session was doing when a pass last saw its process.
type LiveWord string

const (
	LiveWorking  LiveWord = "working"
	LiveDialog   LiveWord = "dialog"
	LiveAsked    LiveWord = "asked"
	LiveIdle     LiveWord = "idle"
	LiveStalled  LiveWord = "stalled"
	LiveCantTell LiveWord = "cant-tell"
)

// LastLive is a session's last live class: What it was doing at the last pass
// that saw its process, and At, that pass's time. For a stall, Before is what
// it was doing before the stall, which says whether a person's answer was
// owed; it is empty when no pass saw that.
type LastLive struct {
	What   LiveWord  `json:"what"`
	At     time.Time `json:"at"`
	Before LiveWord  `json:"before,omitempty"`
}

// ConfirmedStop is a stop a bring-back made that retask confirmed: when it
// settled, and the time on the stop note retask wrote just before it.
type ConfirmedStop struct {
	StoppedAt time.Time `json:"stopped_at"`
	NoteAt    time.Time `json:"note_at"`
}

// BringBackState is what the store keeps for a session's bring-backs, apart
// from the dialog's own fields, so the clearing those get on every pass with
// no dialog leaves it alone.
//
// Cause and FirstSeen are the stop or stall as the last pass found it, and
// the pass that first found it so; Decision, Reason and Resets what the last
// decision line written for it carried. They go when the session is seen
// doing anything else.
//
// Attempts is how many times the session was brought back for each cause; a
// turn that ends normally puts every count back to none. Undelivered is when
// each bring-back since the session last ran ended without delivery, and
// RetryFrom the latest such time from before that, so the wait after one
// outlives the count. StartedAt is when the last bring-back began and
// ConfirmedStop the stop it made. No bring-back is wired in yet, so nothing
// writes any of these five.
//
// Wake is the wake pass's claim on the session as the last pass found it.
type BringBackState struct {
	Cause         Cause          `json:"cause,omitempty"`
	FirstSeen     time.Time      `json:"first_seen,omitzero"`
	Decision      Decision       `json:"decision,omitempty"`
	Reason        DecisionReason `json:"reason,omitempty"`
	Resets        time.Time      `json:"resets,omitzero"`
	LastLive      *LastLive      `json:"last_live,omitempty"`
	Attempts      map[Cause]int  `json:"attempts,omitempty"`
	Undelivered   []time.Time    `json:"undelivered,omitempty"`
	RetryFrom     time.Time      `json:"retry_from,omitzero"`
	StartedAt     time.Time      `json:"started_at,omitzero"`
	ConfirmedStop *ConfirmedStop `json:"confirmed_stop,omitempty"`
	Wake          *WakeClaim     `json:"wake,omitempty"`
}

// WakeClaim is a wake the wake pass has claimed or held for a stopped session
// that counts for only so long: the state and reason on its record, and the
// first pass that found the two so.
type WakeClaim struct {
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Since  time.Time `json:"since"`
}

// lastWord is what the session was last seen doing, "" when no pass saw it.
func (b BringBackState) lastWord() LiveWord {
	if b.LastLive == nil {
		return ""
	}
	return b.LastLive.What
}

// lastUndelivered is when the latest bring-back that wasn't delivered ended,
// zero when none did.
func (b BringBackState) lastUndelivered() time.Time {
	at := b.RetryFrom
	for _, t := range b.Undelivered {
		if t.After(at) {
			at = t
		}
	}
	return at
}

// noteWake notes how the wake pass's record w stands at now, for a session
// with no process when down is set, and reports whether the session is the
// wake pass's. changed says b differs from what the store holds.
func (b *BringBackState) noteWake(w WakeFact, down bool, now time.Time) (owns, changed bool) {
	owned := w.ownership(down)
	if owned != wakeOwnedAWhile {
		changed = b.Wake != nil
		b.Wake = nil
		return owned == wakeOwned, changed
	}
	if b.Wake == nil || b.Wake.State != w.State || b.Wake.Reason != w.Reason {
		b.Wake = &WakeClaim{State: w.State, Reason: w.Reason, Since: now}
		changed = true
	}
	return now.Sub(b.Wake.Since) < wakeOwnedFor, changed
}

// startedBefore reports whether note is from the bring-back the store holds:
// the observer's own, written no earlier than that bring-back began.
func (b BringBackState) startedBefore(note NoteFact) bool {
	return note.ByObserver && !b.StartedAt.IsZero() && !note.WrittenAt.Before(b.StartedAt)
}

// utc is b with every time in UTC, for the store.
func (b BringBackState) utc() BringBackState {
	b.FirstSeen, b.Resets, b.StartedAt = b.FirstSeen.UTC(), b.Resets.UTC(), b.StartedAt.UTC()
	b.RetryFrom = b.RetryFrom.UTC()
	var undelivered []time.Time
	for _, t := range b.Undelivered {
		undelivered = append(undelivered, t.UTC())
	}
	b.Undelivered = undelivered
	if b.Wake != nil {
		c := *b.Wake
		c.Since = c.Since.UTC()
		b.Wake = &c
	}
	if b.LastLive != nil {
		l := *b.LastLive
		l.At = l.At.UTC()
		b.LastLive = &l
	}
	if b.ConfirmedStop != nil {
		s := ConfirmedStop{StoppedAt: b.ConfirmedStop.StoppedAt.UTC(), NoteAt: b.ConfirmedStop.NoteAt.UTC()}
		b.ConfirmedStop = &s
	}
	return b
}

// sawLive notes what a pass that saw the session's process says it is doing.
// A session seen doing anything but standing on the same error has left its
// last stop behind. A pass that can't tell ends no stop, since it doesn't say
// the session moved on, and about a stalled one it changes nothing: the next
// pass that can read it finds the same stall. It reports whether b changed.
func (b *BringBackState) sawLive(seen stopReading, stalled bool) bool {
	class := seen.Reading.Class
	turnEnded := class == ClassTurnEndedIdle || class == ClassTurnEndedAsked
	if b.lastWord() == LiveStalled && !stalled &&
		(class == ClassCantTell || turnEnded && !seen.turnRead()) {
		return false
	}
	next := LastLive{What: liveWord(seen), At: seen.Now}
	if stalled {
		next.What = LiveStalled
		if last := b.LastLive; last != nil {
			next.Before = last.What
			if last.What == LiveStalled {
				next.Before = last.Before
			}
		}
	}
	b.LastLive = &next
	if stalled || class == ClassCantTell {
		return true
	}
	b.endStop()
	normally := turnEnded && seen.TurnEnd == sources.TurnEndClean
	if normally {
		b.Attempts = nil
	}
	if normally || class == ClassWorking {
		b.RetryFrom, b.Undelivered = b.lastUndelivered(), nil
	}
	return true
}

// endStop forgets the last stop, so a later one is first seen anew and gets a
// line of its own.
func (b *BringBackState) endStop() {
	b.Cause, b.FirstSeen, b.Wake = "", time.Time{}, nil
	b.Decision, b.Reason, b.Resets = "", "", time.Time{}
}

// turnRead reports whether the pass read how the session's last turn ended.
func (seen stopReading) turnRead() bool {
	_, read := errorEnd(seen.TurnEnd)
	return read
}

// liveWord is what a live reading says the session is doing. A turn that ended
// with a need stated for a person counts as one that asked, unless the need is
// all there is to go by and the last turn couldn't be read: the runner states
// one for a session its usage limit stopped, too.
func liveWord(seen stopReading) LiveWord {
	r := seen.Reading
	switch r.Class {
	case ClassWorking:
		return LiveWorking
	case ClassPermissionPrompt, ClassQuestionDialog:
		return LiveDialog
	case ClassTurnEndedAsked:
		return LiveAsked
	case ClassTurnEndedIdle:
		switch {
		case !r.WaitingOnPerson:
			return LiveIdle
		case !seen.turnRead() && seen.Record.Block == sources.JobBlockNeeds && seen.Record.Ask != sources.AskAsked:
			return LiveCantTell
		}
		return LiveAsked
	}
	return LiveCantTell
}

// bringBackInput is everything the bring-back table reads. StateOK and HostOK
// say whether the session's kept state and the host's act history could be
// read, and ModeFail is why the workspace's mode command with final_say
// couldn't answer, empty when it did or there is none. Attempts counts the
// bring-backs for this cause alone, and Undelivered and LastUndelivered the
// ones in a row that ended without delivery. Wakes, InFlight and HostActs are
// the dialog's own counts too, so a session gets one allowance a day and the
// host one an hour, whichever kind of act spends it.
type bringBackInput struct {
	Cause           stopCause
	Facts           SessionFacts
	ModeFail        DecisionReason
	Over            OverFact
	StateOK         bool
	HostOK          bool
	WakeOwns        bool
	Attempts        int
	Undelivered     int
	LastUndelivered time.Time
	Wakes           []time.Time
	InFlight        time.Time
	HostActs        []time.Time
	Holder          Holder
	Now             time.Time
}

// decideBringBack runs the bring-back table in its order and returns the first
// row that applies. The unreadable facts come first, then the unit's over mark
// and the session's mode, then the cause; who else holds the session is read
// last, so the record still shows the cause and the wait of a session niwa
// can't read that for.
func decideBringBack(in bringBackInput) (Decision, DecisionReason) {
	switch {
	case in.Over != OverNo && in.Over != OverYes:
		return DecisionCantTell, WhyOverUnreadable
	case in.ModeFail != "":
		return DecisionCantTell, in.ModeFail
	case !in.Facts.Mode.OK:
		return DecisionCantTell, WhyModeUnreadable
	case !in.Facts.Wait.OK:
		return DecisionCantTell, WhyHoldUnreadable
	case !in.StateOK || !in.HostOK:
		return DecisionCantTell, WhyAttemptsUnreadable
	case !in.Facts.LastPersonActivity.OK:
		return DecisionCantTell, WhyActivityUnreadable
	case !in.Facts.LastUnattributedActivity.OK:
		return DecisionCantTell, WhyUnattributedUnreadable
	case in.Over == OverYes:
		return DecisionLeave, WhyOver
	case in.Facts.Mode.Value != ModeAuto:
		return DecisionLeave, WhyInteractive
	case in.Cause.Never:
		return in.Cause.Decision, in.Cause.Reason
	case in.Facts.Wait.Value:
		return DecisionLeave, WhyHeld
	case in.WakeOwns:
		return DecisionLeave, WhyWakeOwned
	case in.Attempts >= MaxAttempts:
		return DecisionLeave, WhyAttemptsUsed
	case in.Undelivered >= MaxAttempts:
		return DecisionLeave, WhyGaveUp
	case !in.LastUndelivered.IsZero() && in.Now.Sub(in.LastUndelivered) < AttemptLapse:
		return DecisionLeave, WhyRetryWait
	case in.wakes() >= DailyWakes:
		return DecisionLeave, WhyDailyLimit
	case within(in.HostActs, in.Now, HostWindow) >= HostActs:
		return DecisionLeave, WhyHostLimit
	case activeWithin(in.Facts.LastPersonActivity.Value, in.Now):
		return DecisionLeave, WhyPersonActive
	case activeWithin(in.Facts.LastUnattributedActivity.Value, in.Now):
		return DecisionLeave, WhyUnattributedActive
	case in.Cause.NotYet != "":
		return in.Cause.NotYet, in.Cause.Wait
	case in.Now.Before(in.Cause.Due):
		return DecisionLeave, in.Cause.Wait
	}
	switch in.Holder {
	case HolderNone:
		return DecisionWouldAct, in.Cause.Reason
	case HolderHeld:
		return DecisionLeave, WhyHeldElsewhere
	}
	return DecisionCantTell, WhyHolderUnreadable
}

// wakes is how many wakes the session had in the last DailyWindow, one still
// in flight included.
func (in bringBackInput) wakes() int {
	n := within(in.Wakes, in.Now, DailyWindow)
	if !in.InFlight.IsZero() {
		n++
	}
	return n
}

// activeWithin reports whether at, when there is one, is less than
// PersonWindow before now.
func activeWithin(at, now time.Time) bool {
	return !at.IsZero() && now.Sub(at) < PersonWindow
}

// stopDecision is what one pass decided about one session's stop, or noted
// about a session it saw running: the line to write, nil when nothing changed,
// and the bring-back state to keep once the pass is on the record.
type stopDecision struct {
	marker Marker
	line   *DecisionLine
	keep   *BringBackState
	// doubt is the turn in doubt line names, for the watcher to remember.
	doubt Doubt
	// unkept is set when the kept state couldn't be read, so the watcher has
	// to remember the decision itself.
	unkept bool
}

// decideStop decides about m's session's stop or stall from seen, what this
// pass read about it. It writes nothing: the caller records the line and only
// then keeps the state (keepStop), so a pass that couldn't be recorded decides
// and writes again.
//
// A session whose act is queued or running is left to that act, and one decided
// already this pass gets no second decision. A session that finished or is gone
// has left its last stop behind: its state normally goes with its marker right
// after the pass, but a marker that can't be removed keeps both. Any other
// reading that says neither that the session runs nor that it stopped changes
// nothing. A session listed twice is decided as one niwa can't tell about, so a
// decision written before its second row appeared doesn't stay the last word on
// the record.
func (w *Watcher) decideStop(m Marker, seen stopReading, decided bool, host **hostHistory) stopDecision {
	r, now := seen.Reading, seen.Now
	out := stopDecision{marker: m}
	kind := stopKindOf(r)
	ended := r.Class == ClassFinished || r.Class == ClassGone
	if kind == stopNeither && !ended || w.actor.holds(m.SessionID) {
		return out
	}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the unstick state of session %s couldn't be read: %v", m.SessionID, err))
		out.unkept = true
	} else {
		// A spell of unreadable state is over, so a later one is said again.
		delete(w.stopUnkept, m.SessionID)
	}
	var kept BringBackState
	if st.BringBack != nil {
		kept = *st.BringBack
	}
	if out.unkept {
		kept = w.stopUnkept[m.SessionID]
	}
	if kind == stopLive || kind == stopStalled {
		if kept.sawLive(seen, kind == stopStalled) {
			out.keep = &kept
		}
	}
	if ended && kept.Cause != "" {
		kept.endStop()
		out.keep = &kept
	}
	if (kind == stopLive || ended) && out.unkept && kept.Cause == "" {
		// The stop is over, and nothing else is remembered for a session
		// whose state can't be read.
		delete(w.stopUnkept, m.SessionID)
		out.keep = nil
	}
	if kind == stopLive || ended || decided {
		return out
	}

	var facts StopFacts
	if w.cfg.StopFacts != nil {
		facts = w.cfg.StopFacts(m, now)
	}
	acts := w.hostFor(host)
	in := bringBackInput{
		Over: facts.Over, StateOK: !out.unkept, HostOK: acts.ok, HostActs: acts.acts,
		Wakes: st.Wakes, InFlight: st.InFlight, Now: now,
	}
	read := w.cfg.BringBackFacts
	if read == nil {
		read = w.cfg.Facts
	}
	if read != nil {
		in.Facts = read(m, now)
	}
	if prev, ok := w.last[m.SessionID]; ok && prev.Reason != ReasonListingUnreadable {
		was := stopKindOf(prev)
		seen.Ran = was != stopDown && was != stopTwice
	}
	in.Cause = causeOf(seen, facts, kept)
	in.Attempts = kept.Attempts[in.Cause.Cause]
	in.Undelivered, in.LastUndelivered = len(kept.Undelivered), kept.lastUndelivered()
	owns, changed := kept.noteWake(facts.WakeRecord, kind == stopDown, now)
	in.WakeOwns = owns
	if changed {
		out.keep = &kept
	}
	// A mode command with final_say answers for the session's mode, so it is
	// asked before the table. A unit that is over, or that can't be read,
	// never gets as far as its mode.
	var mode ModeAnswer
	if in.Over == OverNo && w.cfg.BringBackMode != nil {
		mode = w.cfg.BringBackMode(m, true, now)
		in.ModeFail = mode.Fail
		if mode.Decides() {
			in.Facts.Mode = Fact[string]{Value: mode.Mode, OK: true}
		}
	}
	decision, reason := decideBringBack(in)
	if reason == WhyHolderUnreadable && w.cfg.Holder != nil {
		// Asked only about a session every other row lets through.
		in.Holder = w.cfg.Holder(m)
		decision, reason = decideBringBack(in)
	}
	// Any other mode command can only hold back a session the table lets
	// through.
	if (decision == DecisionAct || decision == DecisionWouldAct) && !mode.Configured && w.cfg.BringBackMode != nil {
		mode = w.cfg.BringBackMode(m, false, now)
		switch {
		case mode.Fail != "":
			decision, reason = DecisionCantTell, mode.Fail
		case mode.Configured && mode.Mode == ModeInteractive:
			decision, reason = DecisionLeave, WhyWorkspaceHeld
		}
	}
	var unasked AnswerVerdict
	if decision == DecisionWouldAct && w.cfg.BringBackMode == nil {
		if unasked = w.unasked(m, true); unasked.Leave {
			decision, reason = refusalDecision(unasked.Reason), unasked.Reason
		}
	}
	if mode.Skipped && kept.Cause == in.Cause.Cause && kept.Resets.Equal(in.Cause.Resets) {
		// Nobody was asked, so the last line about this stop still holds.
		// Writing answer-timeout here would have more stops than one pass
		// has time for take turns at it with nothing changed. The session is
		// no more let through than with that word: this pass only says
		// nothing new.
		return out
	}

	if kept.Cause != in.Cause.Cause || kept.FirstSeen.IsZero() {
		kept.Cause, kept.FirstSeen = in.Cause.Cause, now
		out.keep = &kept
	}
	doubt := in.Facts.DoubtFor(reason)
	if kept.Decision == decision && kept.Reason == reason && kept.Resets.Equal(in.Cause.Resets) && w.sameDoubt(m.SessionID, reason, doubt) {
		return out
	}
	out.keep, out.doubt = &kept, doubt
	kept.Decision, kept.Reason, kept.Resets = decision, reason, in.Cause.Resets
	out.line = &DecisionLine{
		T: now, Kind: kindDecision, Session: m.SessionID, Class: r.Class,
		Decision: decision, Reason: reason, Attempts: in.Attempts,
		Cause: in.Cause.Cause, Resets: in.Cause.Resets, LimitType: in.Cause.LimitType,
	}
	if reason == WhyStopNotRuledOut {
		out.line.Settle = in.Cause.Settle
	}
	out.line.Detail = unasked.Detail
	out.line.showMode(mode)
	out.line.showDoubt(in.Facts)
	return out
}

// sameDoubt reports whether the last line about session's stop, one with this
// reason, named doubt. A watcher that has written none since it started can't
// know for the two reasons a turn in doubt can be behind, and says no: the line
// is then written once more. No other reason has a doubt to name.
func (w *Watcher) sameDoubt(session string, reason DecisionReason, doubt Doubt) bool {
	if last, ok := w.stopDoubts[session]; ok {
		return last == doubt
	}
	return reason != WhyActivityUnreadable && reason != WhyUnattributedUnreadable
}

// showMode puts on a stop's line what the workspace's mode command said, as a
// dialog's line carries it: the command is named when it couldn't answer,
// handed the session to niwa's own record, decided the mode, or held the
// session back.
func (l *DecisionLine) showMode(mode ModeAnswer) {
	if !mode.Configured {
		return
	}
	l.Answers = slices.Clone(mode.Answers)
	l.Basis, l.Holder = mode.Basis, mode.Holder
	if mode.FinalSay && mode.Fail == "" {
		l.ModeSource = ModeSourceNiwa
		if mode.Decides() {
			l.ModeSource = ModeSourceWorkspace
		}
	}
	held := l.Reason == WhyWorkspaceHeld
	switch {
	case mode.Command == "":
		l.Detail = mode.Detail
	case held || mode.Fail != "" || mode.Mode == ModeOwnRecord || mode.Decides():
		l.Question, l.Command, l.Detail = QuestionMode, mode.Command, mode.Detail
	}
	if held {
		l.Detail = "answered interactive"
	}
}

// keepStop keeps what d says about its session, once its line is on the
// record. It reads the state again, so it changes the bring-back part alone.
// State that can't be read stays as it is, and the watcher remembers the
// decision itself until a pass can read the state, sees the session running or
// stops watching it, so it isn't written again on every pass.
func (w *Watcher) keepStop(d stopDecision, now time.Time) {
	id := d.marker.SessionID
	if d.keep == nil {
		return
	}
	if d.line != nil {
		if w.stopDoubts == nil {
			w.stopDoubts = map[string]Doubt{}
		}
		w.stopDoubts[id] = d.doubt
	}
	if d.unkept {
		if w.stopUnkept == nil {
			w.stopUnkept = map[string]BringBackState{}
		}
		w.stopUnkept[id] = *d.keep
		return
	}
	st, err := ReadUnstickState(w.cfg.Home, id)
	if err != nil {
		return
	}
	st.BringBack = d.keep
	if st.Updated.IsZero() {
		// Updated is the dialog part's clock, which its wakes are aged by,
		// so a state that has one keeps it.
		st.Updated = now
	}
	w.writeState(d.marker, st)
}
