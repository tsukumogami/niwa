package cli

import (
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The stop note. Retask no longer refuses a session because a person may be
// being asked something: it stops the session, declines every call left open
// and says so in the woken session's task. The note niwa writes when it stops
// a session, at schema v1, has two uses. For niwa retask it is evidence for
// one label: it names the calls the stop found open and what the session was
// doing, which is how a later retask knows a lone call was waiting on approval
// when niwa stopped the session; it is never a reason to refuse. For the
// callers that act by themselves, a note niwa stop wrote refuses the run until
// somebody takes the session up again (stopStanding).

// isPersonPromptTool reports whether a tool call waits on a person by what it
// is: a question for the owner or a plan to approve. One left open is
// labelled waiting whatever else is known, and it makes a live session count
// as waiting, so it is stopped without --interrupt. The list is the
// observer's question tools, so the observer's question dialog and retask
// agree on what a question is.
func isPersonPromptTool(name string) bool { return observe.IsQuestionTool(name) }

// readPendingCallsFunc reads the calls a transcript's last turn left
// unanswered. A seam so a test can make the read fail.
var readPendingCallsFunc = sources.ReadPendingCalls

// writeStopNoteFunc writes a stop note; a seam so a test can make the write
// fail.
var writeStopNoteFunc = workspace.WriteStopNote

// noteStop writes the stop note for sessionID under root just before niwa
// stop stops it: the calls its transcript's last turn leaves unanswered now,
// and prior, what the session was doing. A transcript that can't be read
// leaves the note naming no call, so a later retask labels a call it finds
// there cut. A call the worker makes after this read and before the stop
// lands isn't named either. The note says niwa stop wrote it, which is what
// keeps niwa from waking the session by itself (stopped-on-purpose). It
// returns the note for noteStopAgain.
func noteStop(root, transcript, sessionID, prior string) (workspace.StopNote, error) {
	note := stopNoteNow(transcript, sessionID, prior, workspace.StopNoteByNiwaStop, nil)
	return note, writeStopNoteFunc(root, note)
}

// noteStopAgain writes note once more with the time it is now, for niwa stop
// once the session's process has gone: no turn of that process is newer.
func noteStopAgain(root string, note workspace.StopNote) error {
	note.WrittenAt = time.Time{} // stamped by the write
	return writeStopNoteFunc(root, note)
}

// noteStopDown writes niwa stop's note for a session that is already down, or
// whose job is recorded stopped while its process ends. It names no cut call.
func noteStopDown(root, sessionID string) error {
	return writeStopNoteFunc(root, workspace.StopNote{
		SessionID:  sessionID,
		PriorClass: stopPriorStopped,
		By:         workspace.StopNoteByNiwaStop,
	})
}

// seenStopNote is the note retask writes before a stop. It names only the calls
// that are still unanswered now and that its own first read saw unanswered. A call
// made between that read and this one was never part of what retask judged
// the session to be waiting on, so the note leaves it out and a later retask
// labels it cut. A busy worker's turn moves on between the two reads, which
// is why the note isn't that read's list as it stood. by is the retask
// caller kind, so the note never reads as a person's niwa stop.
func seenStopNote(transcript, sessionID, prior, by string, seen []sources.PendingCall) workspace.StopNote {
	ids := pendingIDs(seen)
	return stopNoteNow(transcript, sessionID, prior, by, func(c sources.PendingCall) bool {
		return slices.Contains(ids, c.ID)
	})
}

// stopNoteNow reads the transcript's unanswered calls and gives the stop note
// naming those keep allows, or all of them when keep is nil, as by's. It writes
// nothing.
func stopNoteNow(transcript, sessionID, prior, by string, keep func(sources.PendingCall) bool) workspace.StopNote {
	// A transcript that can't be read leaves the note naming no call.
	// Returning the error instead would refuse the stop itself, which a stuck
	// worker may need.
	calls, _ := readPendingCallsFunc(transcript)
	if keep != nil {
		calls = slices.DeleteFunc(calls, func(c sources.PendingCall) bool { return !keep(c) })
	}
	return workspace.StopNote{
		SessionID:      sessionID,
		PendingCallIDs: pendingIDs(calls),
		PriorClass:     prior,
		By:             by,
	}
}

// pendingIDs are the ids of calls.
func pendingIDs(calls []sources.PendingCall) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.ID)
	}
	return out
}

// stopHolds reports whether a niwa stop holds against caller kind. niwa
// retask, to a session or to a review, is the deliberate wake, so those two
// may wake a stopped session. It holds against everything else: each caller
// that acts by itself, niwa authority change, which somebody runs to change a
// record and not to start the session, and a kind not named here.
func stopHolds(kind string) bool {
	switch kind {
	case retaskCallerCLI, retaskCallerReviewFollowup:
		return false
	}
	return true
}

// checkStanding refuses the run while a niwa stop stands against its caller.
// The core asks it before a stop and again right before the wake. The result
// carries the word as its reason too, so the observer records the word's own
// decision.
func (r *retaskRun) checkStanding() (retaskResult, error) {
	if !stopHolds(r.c.Kind) {
		return r.res, nil
	}
	s := stopStanding(r.v, time.Now())
	if !s.stands() {
		return r.res, nil
	}
	r.res.Reason = s.Word
	return r.refuse(s.Word, "%s, so it wasn't woken%s", s.Detail, r.stoppedSuffix())
}
