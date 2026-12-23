package cli

import (
	"errors"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The facts the observer's bring-back decision needs and can't read itself:
// what a session's stop note says, whether its unit is marked over, and the
// wake pass's record for it. Every read here leaves what it reads as it was,
// and one that fails gives the fact's unreadable value.

// observerStopFacts is observe.Config's StopFacts for the user whose home is
// home.
func observerStopFacts(home string) func(observe.Marker, time.Time) observe.StopFacts {
	return func(m observe.Marker, now time.Time) observe.StopFacts {
		return observe.StopFacts{
			StopNote:   observerStopNote(observerView(m), now),
			Over:       observerOver(m, now),
			WakeRecord: observerWakeRecord(home, m.SessionID),
		}
	}
}

// observerView is m's session as the retask path views it, with the id it
// runs under now where that isn't the one m names.
func observerView(m observe.Marker) workerView {
	v := workerView{Root: m.WorkspaceRoot, SessionID: m.SessionID, InstancePath: m.Instance}
	if id := resumedRunningID(m.SessionID, m.Instance, m.WorkspaceRoot); id != m.SessionID {
		v.RunningID = id
	}
	return v
}

// observerStopNote is what v's stop note says. Whether a niwa stop stands is
// stopStanding's to answer; this adds only the note a retask wrote before a
// stop of its own, which stopStanding reads as no stop.
//
// Such a note counts until any turn comes after it, whoever sent it: the
// session has run since, so the note says nothing about how it ended. A note
// that names nobody, as an older niwa wrote, says nothing either.
//
// stopStanding reads last, whatever the retask check found, and what it finds
// wins: a niwa stop that lands during that check replaces the retask's note.
func observerStopNote(v workerView, now time.Time) observe.NoteFact {
	retask := retaskNote(v) // before stopStanding, never after it
	return noteFact(retask, stopStanding(v, now).Word)
}

// retaskNote is v's stop note as a NoteRetask, when a retask wrote it and no
// turn is known to have come since, and a NoteNone otherwise.
func retaskNote(v workerView) observe.NoteFact {
	note, err := workspace.ReadStopNote(v.Root, v.SessionID)
	if err == nil && note.By != "" && !note.StoppedOnPurpose() {
		if ran, known := ranSince(v, note.WrittenAt); !ran {
			return observe.NoteFact{
				Kind: observe.NoteRetask, WrittenAt: note.WrittenAt, TurnUnknown: !known,
				// The observer's caller kind and its ledger kind are one
				// word (retaskLedgerKind).
				ByObserver: note.By == workspace.LedgerKindObserve,
			}
		}
	}
	return observe.NoteFact{Kind: observe.NoteNone}
}

// noteFact is what a stop note says, given what retaskNote made of it and
// stopStanding's word, read after it. retask counts only when no stop stands.
func noteFact(retask observe.NoteFact, standing string) observe.NoteFact {
	switch standing {
	case "":
		return retask
	case retaskStoppedOnPurpose:
		return observe.NoteFact{Kind: observe.NoteStanding}
	case retaskReleaseUnknown:
		return observe.NoteFact{Kind: observe.NoteReleaseUnknown}
	}
	return observe.NoteFact{Kind: observe.NoteUnreadable}
}

// ranSince reports whether v's transcript holds a turn, or a person's answer
// to a permission prompt, dated after since. known is false when it shows none
// and one can't be ruled out: the transcript can't be read or doesn't reach
// back to since, or holds a line that could be one with no time before it.
func ranSince(v workerView, since time.Time) (ran, known bool) {
	res, err := activity.Scan(sessionTranscriptPath(userHomeDir(), v.InstancePath, v.running(), v.SessionID), activity.MaxRead)
	if err != nil {
		return false, false
	}
	known = res.Whole || (!res.FirstAt.IsZero() && !res.FirstAt.After(since))
	for _, t := range res.Turns {
		if t.At.After(since) {
			return true, true
		}
	}
	for _, at := range res.Answers {
		if at.After(since) {
			return true, true
		}
	}
	for _, d := range res.Doubts {
		if d.At.IsZero() || d.At.After(since) {
			known = false
		}
	}
	return false, known
}

// observerOver is whether m's unit is marked over, by the removal pass's own
// read of the mark in the form that changes nothing on disk.
func observerOver(m observe.Marker, now time.Time) observe.OverFact {
	st := removal.PeekMark(removal.NewLedgerStore(userHomeDir(), m.WorkspaceRoot), m.Instance, now)
	switch {
	case st.Unreadable:
		return observe.OverUnreadable
	case st.Kind == removal.MarkValid:
		return observe.OverYes
	}
	return observe.OverNo
}

// observerWakeRecord is the wake pass's record for sessionID.
func observerWakeRecord(home, sessionID string) observe.WakeFact {
	r, err := wake.ReadRecord(home, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return observe.WakeFact{Known: true}
	case err != nil:
		return observe.WakeFact{}
	}
	return observe.WakeFact{Known: true, Found: true, Settled: r.SettledAt != nil, State: r.State, Reason: r.Reason}
}
