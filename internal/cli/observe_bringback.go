package cli

import (
	"errors"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The facts the observer's bring-back decision needs and can't read itself:
// what a session's stop note says, whether its unit is marked over, and the
// wake pass's record for it. Every read here leaves what it reads as it was,
// and one that fails gives the fact's unreadable value.

// observerStopFacts is observe.Config's StopFacts. The wake pass's record is
// read under home; the transcript and the over mark's ledger are read under
// the current user's home, which is the same one when the observer runs. The
// transcript is read through transcripts, nil for a fresh read each time.
func observerStopFacts(home string, transcripts *transcriptMemory) func(observe.Marker, time.Time) observe.StopFacts {
	return func(m observe.Marker, now time.Time) observe.StopFacts {
		v := observerView(m)
		v.transcripts = transcripts
		return observe.StopFacts{
			StopNote:   observerStopNote(v, now),
			Over:       observerOver(m, now),
			WakeRecord: observerWakeRecord(home, m.Recorded()),
		}
	}
}

// observerView is m's session as the retask path views it: under the id
// niwa's records name, with the id it runs under now where that is another
// one. A session the watcher hasn't moved to its new id yet is looked up where
// the watcher's CurrentID looks, so one pass has one answer about it.
func observerView(m observe.Marker) workerView {
	v := workerView{Root: m.WorkspaceRoot, SessionID: m.Recorded(), InstancePath: m.Instance}
	running := m.SessionID
	if running == v.SessionID {
		if id, ok := removalpass.ObservedRunningID(v.SessionID, m.Instance, m.WorkspaceRoot, observerRecordsRoot(enginebase.HomeDir())); ok {
			running = id
		}
	}
	if running != v.SessionID {
		v.RunningID = running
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
// The note is read twice, and the check for a standing stop reads last. What
// that check finds wins, since a niwa stop that lands during the retask check
// replaces the retask's note. Otherwise the two reads have to agree: see
// firstNote.settle.
func observerStopNote(v workerView, now time.Time) observe.NoteFact {
	return retaskNote(v).settle(v, now)
}

// firstNote is the first of the two reads of a stop note, with what it says
// when no stop stands: a NoteRetask when a retask wrote it and no turn is known
// to have come since, a NoteUnreadable when it is there and can't be read, and
// a NoteNone otherwise.
type firstNote struct {
	read stopNoteRead
	fact observe.NoteFact
}

// retaskNote reads v's stop note for the first time.
func retaskNote(v workerView) firstNote {
	first := firstNote{read: readStopNote(v), fact: observe.NoteFact{Kind: observe.NoteNone}}
	note := first.read.note
	switch {
	case first.read.unreadable():
		first.fact = observe.NoteFact{Kind: observe.NoteUnreadable}
	case note.By != "" && !note.StoppedOnPurpose():
		if ran, known := ranSince(v, note.WrittenAt); !ran {
			first.fact = observe.NoteFact{
				Kind: observe.NoteRetask, WrittenAt: note.WrittenAt, TurnUnknown: !known,
				// The observer's caller kind and its ledger kind are one
				// word (retaskLedgerKind).
				ByObserver: note.By == workspace.LedgerKindObserve,
			}
		}
	}
	return first
}

// settle reads v's stop note again, for a stop that stands, and says what the
// note says. A standing stop wins over whatever the first read found. With
// none, a note first written, changed or removed since the first read is
// unreadable for this pass, as is one the first read couldn't read: what
// either read said is no longer known to hold.
func (first firstNote) settle(v workerView, now time.Time) observe.NoteFact {
	standing, second := readStanding(v, now)
	switch {
	case standing.Word == retaskStoppedOnPurpose:
		return observe.NoteFact{Kind: observe.NoteStanding}
	case standing.Word == retaskReleaseUnknown:
		return observe.NoteFact{Kind: observe.NoteReleaseUnknown}
	case standing.stands() || !second.same(first.read):
		return observe.NoteFact{Kind: observe.NoteUnreadable}
	}
	return first.fact
}

// ranSince reports whether v's transcript holds a turn, or a person's answer
// to a permission prompt, dated after since. known is false when it shows none
// and one can't be ruled out: the transcript can't be read or doesn't reach
// back to since, or holds a line that could be one with no time before it.
func ranSince(v workerView, since time.Time) (ran, known bool) {
	res, err := v.transcripts.scan(sessionlist.TranscriptPath(enginebase.HomeDir(), v.InstancePath, v.running(), v.SessionID))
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
	st := removal.PeekMark(removal.NewLedgerStore(enginebase.HomeDir(), m.WorkspaceRoot), m.Instance, now)
	switch {
	case st.Unreadable:
		return observe.OverUnreadable
	case st.Kind == removal.MarkValid:
		return observe.OverYes
	}
	return observe.OverNo
}

// observerWakeRecord is the wake pass's record for sessionID, the id niwa's
// records name.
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
