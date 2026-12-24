package observe

import (
	"fmt"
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
// running again. StartedAt is when the last bring-back began and
// ConfirmedStop the stop it made; no bring-back is wired in yet, so nothing
// writes them. LastLive and the time in FirstSeen are recorded for the causes
// that depend on them, which aren't told apart yet, so no decision reads
// either.
type BringBackState struct {
	Cause         Cause          `json:"cause,omitempty"`
	FirstSeen     time.Time      `json:"first_seen,omitzero"`
	Decision      Decision       `json:"decision,omitempty"`
	Reason        DecisionReason `json:"reason,omitempty"`
	Resets        time.Time      `json:"resets,omitzero"`
	LastLive      *LastLive      `json:"last_live,omitempty"`
	StartedAt     time.Time      `json:"started_at,omitzero"`
	ConfirmedStop *ConfirmedStop `json:"confirmed_stop,omitempty"`
}

// startedBefore reports whether note is from the bring-back the store holds:
// the observer's own, written no earlier than that bring-back began.
func (b BringBackState) startedBefore(note NoteFact) bool {
	return note.ByObserver && !b.StartedAt.IsZero() && !note.WrittenAt.Before(b.StartedAt)
}

// utc is b with every time in UTC, for the store.
func (b BringBackState) utc() BringBackState {
	b.FirstSeen, b.Resets, b.StartedAt = b.FirstSeen.UTC(), b.Resets.UTC(), b.StartedAt.UTC()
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

// sawLive notes that a pass at now saw the session's process doing what r
// says. A session that isn't stalled has left its last stop behind.
func (b *BringBackState) sawLive(r Reading, stalled bool, now time.Time) {
	next := LastLive{What: liveWord(r), At: now}
	if stalled {
		next.What = LiveStalled
		if last := b.LastLive; last != nil {
			next.Before = last.What
			if last.What == LiveStalled {
				next.Before = last.Before
			}
		}
	} else {
		b.Cause, b.FirstSeen = "", time.Time{}
		b.Decision, b.Reason, b.Resets = "", "", time.Time{}
	}
	b.LastLive = &next
}

// liveWord is what a live reading says the session is doing. A turn that ended
// with a need stated for a person counts as one that asked.
func liveWord(r Reading) LiveWord {
	switch r.Class {
	case ClassWorking:
		return LiveWorking
	case ClassPermissionPrompt, ClassQuestionDialog:
		return LiveDialog
	case ClassTurnEndedAsked:
		return LiveAsked
	case ClassTurnEndedIdle:
		if r.WaitingOnPerson {
			return LiveAsked
		}
		return LiveIdle
	}
	return LiveCantTell
}

// bringBackInput is everything the bring-back table reads. StateOK and HostOK
// say whether the session's kept state and the host's act history could be
// read.
type bringBackInput struct {
	Cause   stopCause
	Facts   SessionFacts
	Over    OverFact
	StateOK bool
	HostOK  bool
	Holder  Holder
	Now     time.Time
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
	case activeWithin(in.Facts.LastPersonActivity.Value, in.Now):
		return DecisionLeave, WhyPersonActive
	case activeWithin(in.Facts.LastUnattributedActivity.Value, in.Now):
		return DecisionLeave, WhyUnattributedActive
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
	// unkept is set when the kept state couldn't be read, so the watcher has
	// to remember the decision itself.
	unkept bool
}

// decideStop decides about m's session's stop or stall from r, the reading as
// Classify gave it, and job, what the daemon log says of its job. It writes
// nothing: the caller records the line and only then keeps the state
// (keepStop), so a pass that couldn't be recorded decides and writes again.
//
// A session whose act is queued or running is left to that act, and one decided
// already this pass gets no second decision. A reading that says neither that
// the session runs nor that it stopped changes nothing. A session listed twice
// is decided as one niwa can't tell about, so a decision written before its
// second row appeared doesn't stay the last word on the record.
func (w *Watcher) decideStop(m Marker, r Reading, job sources.DaemonJob, decided bool, host **hostHistory, now time.Time) stopDecision {
	out := stopDecision{marker: m}
	kind := stopKindOf(r)
	if kind == stopNeither || w.actor.holds(m.SessionID) {
		return out
	}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the unstick state of session %s couldn't be read: %v", m.SessionID, err))
		if kind == stopLive {
			delete(w.stopUnkept, m.SessionID)
			return out
		}
		out.unkept = true
	}
	var kept BringBackState
	if st.BringBack != nil {
		kept = *st.BringBack
	}
	if out.unkept {
		kept = w.stopUnkept[m.SessionID]
	}
	if kind == stopLive || kind == stopStalled {
		kept.sawLive(r, kind == stopStalled, now)
		out.keep = &kept
	}
	if kind == stopLive || decided {
		return out
	}

	var facts StopFacts
	if w.cfg.StopFacts != nil {
		facts = w.cfg.StopFacts(m, now)
	}
	in := bringBackInput{Over: facts.Over, StateOK: !out.unkept, HostOK: w.hostFor(host).ok, Now: now}
	read := w.cfg.BringBackFacts
	if read == nil {
		read = w.cfg.Facts
	}
	if read != nil {
		in.Facts = read(m, now)
	}
	in.Cause = causeOf(stopReading{Reading: r, Job: job, Now: now}, facts, kept)
	decision, reason := decideBringBack(in)
	if reason == WhyHolderUnreadable && w.cfg.Holder != nil {
		// Asked only about a session every other row lets through.
		in.Holder = w.cfg.Holder(m)
		decision, reason = decideBringBack(in)
	}

	if kept.Cause != in.Cause.Cause || kept.FirstSeen.IsZero() {
		kept.Cause, kept.FirstSeen = in.Cause.Cause, now
		out.keep = &kept
	}
	if kept.Decision == decision && kept.Reason == reason && kept.Resets.Equal(in.Cause.Resets) {
		return out
	}
	out.keep = &kept
	kept.Decision, kept.Reason, kept.Resets = decision, reason, in.Cause.Resets
	out.line = &DecisionLine{
		T: now, Kind: kindDecision, Session: m.SessionID, Class: r.Class,
		Decision: decision, Reason: reason,
		Cause: in.Cause.Cause, Resets: in.Cause.Resets, LimitType: in.Cause.LimitType,
	}
	if reason == WhyStopNotRuledOut {
		out.line.Settle = in.Cause.Settle
	}
	return out
}

// keepStop keeps what d says about its session, once its line is on the
// record. It reads the state again, so it changes the bring-back part alone.
// State that can't be read stays as it is, and the watcher remembers the
// decision for its own lifetime, so it isn't written again on every pass.
func (w *Watcher) keepStop(d stopDecision, now time.Time) {
	id := d.marker.SessionID
	if d.keep == nil {
		return
	}
	if d.unkept {
		if w.stopUnkept == nil {
			w.stopUnkept = map[string]BringBackState{}
		}
		w.stopUnkept[id] = *d.keep
		return
	}
	delete(w.stopUnkept, id)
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
