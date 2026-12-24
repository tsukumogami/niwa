package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A niwa stop stands until somebody takes the session up again on purpose.
// stopStanding is the one read of whether it does. Retask's core asks it for
// every caller that acts by itself, the wake pass asks it for its hold, and
// the observer asks it about a wake it owes and a dialog it would act on, so
// none of them can read a stop differently from another.

// The words a standing stop refuses with. Like retaskNoticeDelivered they
// aren't among retask's published state words (retaskStateWords): niwa retask
// itself is never refused with one. They are defined from the observer's
// decision reasons, which the observer checks for by name before it drops an
// owed wake. The wake pass maps each to its own reason, spelled the same: the
// first two hold the wake, and an unreadable note refuses it and holds nothing.
const (
	// retaskStoppedOnPurpose is a session niwa stop stopped, with nothing
	// since that releases it.
	retaskStoppedOnPurpose = string(observe.WhyStoppedOnPurpose)
	// retaskReleaseUnknown is a session niwa stop stopped, with something
	// since that niwa can't tell from a deliberate wake, or whose transcript
	// or ledger can't be read.
	retaskReleaseUnknown = string(observe.WhyReleaseUnknown)
	// retaskStopNoteUnreadable is a session whose stop note is there and
	// can't be read, so whether niwa stop wrote it is unknown.
	retaskStopNoteUnreadable = string(observe.WhyStopNoteUnreadable)
)

// standingStopWord reports whether word is one of the three words above.
func standingStopWord(word string) bool {
	switch word {
	case retaskStoppedOnPurpose, retaskReleaseUnknown, retaskStopNoteUnreadable:
		return true
	}
	return false
}

// standingStop is what stopStanding found: Word is empty when no stop stands,
// and otherwise one of the three words above, with Detail saying why.
type standingStop struct {
	Word   string
	Detail string
}

// stands reports whether the session has to be left as it is.
func (s standingStop) stands() bool { return s.Word != "" }

// stopStanding reads, at now, whether a niwa stop of v's session still stands.
// The note is looked up under the id niwa's records hold; the ledger and the
// transcript are read under the id the session runs under now, which is where
// a turn and a wake's entry land.
//
// No note, or one niwa wrote before a stop of its own, is no stop. A retask
// entry newer than the note releases it by itself, before the transcript is
// read, since the command is the deliberate wake whether or not its turn
// landed. A resume entry is written before a launch that can still fail, so
// it releases only through a turn it claims (activity.Released); niwa resume
// removes the note once the session is running.
//
// The wake pass and niwa authority change write retask entries too, but never
// one newer than a note that stands: the core asks this right before it
// writes the entry, under the instance lock niwa stop needs to write a note.
// One they wrote before the stop is older than the note and counts for
// nothing, and neither does its turn, whenever that lands.
func stopStanding(v workerView, now time.Time) standingStop {
	s, _ := readStanding(v, now)
	return s
}

// stopNoteRead is one read of a session's stop note: the note, or why there is
// none.
type stopNoteRead struct {
	note workspace.StopNote
	err  error
}

// readStopNote reads v's stop note, under the id niwa's records hold.
func readStopNote(v workerView) stopNoteRead {
	note, err := workspace.ReadStopNote(v.Root, v.SessionID)
	return stopNoteRead{note, err}
}

// missing reports whether there was no note. unreadable reports whether one
// was there, or may have been, and couldn't be read.
func (r stopNoteRead) missing() bool    { return errors.Is(r.err, fs.ErrNotExist) }
func (r stopNoteRead) unreadable() bool { return r.err != nil && !r.missing() }

// same reports whether both reads found no note, or the same one. A note that
// couldn't be read isn't the same as any other read, another unreadable one
// included.
func (r stopNoteRead) same(o stopNoteRead) bool {
	if r.err != nil || o.err != nil {
		return r.missing() && o.missing()
	}
	return reflect.DeepEqual(r.note, o.note)
}

// readStanding is stopStanding with the note it was read from.
func readStanding(v workerView, now time.Time) (standingStop, stopNoteRead) {
	read := readStopNote(v)
	return standingFrom(read, v, now), read
}

// standingFrom is stopStanding given its read of the note.
func standingFrom(read stopNoteRead, v workerView, now time.Time) standingStop {
	note, err := read.note, read.err
	switch {
	case read.missing():
		return standingStop{}
	case err != nil:
		return standingStop{retaskStopNoteUnreadable, fmt.Sprintf("the stop note of session %s can't be read (%v), so niwa can't tell whether niwa stop stopped it", v.SessionID, err)}
	case !note.StoppedOnPurpose():
		return standingStop{}
	}
	unknown := func(why string) standingStop {
		return standingStop{retaskReleaseUnknown, fmt.Sprintf("niwa stop stopped session %s, and %s, so niwa can't tell whether somebody has taken it up again since", v.SessionID, why)}
	}
	st, err := workspace.ReadSessionState(v.Root, v.running())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unknown(fmt.Sprintf("the record of who sent its turns can't be read (%v)", err))
	}
	for _, e := range st.Ledger {
		if e.Kind == workspace.LedgerKindRetask && e.At.After(note.WrittenAt) {
			return standingStop{}
		}
	}
	res, err := v.transcripts.scan(sessionlist.TranscriptPath(enginebase.HomeDir(), v.InstancePath, v.running(), v.SessionID))
	if err != nil {
		return unknown(fmt.Sprintf("its transcript can't be read (%v)", err))
	}
	switch activity.Released(res, note.WrittenAt, now, sessionlist.ActivityLedger(st)...) {
	case activity.WasReleased:
		return standingStop{}
	case activity.CantTell:
		return unknown("its transcript holds something after the stop whose sender niwa can't name, or doesn't reach back to the stop")
	}
	return standingStop{retaskStoppedOnPurpose, fmt.Sprintf("niwa stop stopped session %s, and nobody has taken it up again since; a turn a person types in it, niwa retask or niwa resume releases it", v.SessionID)}
}

// observerStopStanding is stopStanding for the observer's pass: the decision
// reason a standing stop of m's session gives, "" for none.
func observerStopStanding(m observe.Marker, now time.Time) observe.DecisionReason {
	return observe.DecisionReason(stopStanding(observerView(m), now).Word)
}
