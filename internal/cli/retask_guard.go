package cli

import (
	"slices"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The stop note. Retask no longer refuses a session because a person may be
// being asked something: it stops the session, declines every call left open
// and says so in the woken session's task. The note niwa writes before it
// stops a session stays, at schema v1, as evidence for one label: it names the
// calls the stop found open and what the session was doing, which is how a
// later retask knows a lone call was waiting on approval when niwa stopped
// the session. It is never a reason to refuse.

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
// keeps the wake pass from waking the session (stopped-on-purpose).
func noteStop(root, transcript, sessionID, prior string) error {
	return writeNote(root, transcript, sessionID, prior, workspace.StopNoteByNiwaStop, nil)
}

// noteStopSeen is noteStop for retask, which names only the calls that are
// still unanswered now and that its own first read saw unanswered. A call
// made between that read and this one was never part of what retask judged
// the session to be waiting on, so the note leaves it out and a later retask
// labels it cut. A busy worker's turn moves on between the two reads, which
// is why the note isn't that read's list as it stood. by is the retask
// caller kind, so the note never reads as a person's niwa stop.
func noteStopSeen(root, transcript, sessionID, prior, by string, seen []sources.PendingCall) error {
	ids := pendingIDs(seen)
	return writeNote(root, transcript, sessionID, prior, by, func(c sources.PendingCall) bool {
		return slices.Contains(ids, c.ID)
	})
}

// writeNote reads the transcript's unanswered calls and writes the stop note
// naming those keep allows, or all of them when keep is nil, written by by.
func writeNote(root, transcript, sessionID, prior, by string, keep func(sources.PendingCall) bool) error {
	// A transcript that can't be read leaves the note naming no call.
	// Returning the error instead would refuse the stop itself, which a stuck
	// worker may need.
	calls, _ := readPendingCallsFunc(transcript)
	if keep != nil {
		calls = slices.DeleteFunc(calls, func(c sources.PendingCall) bool { return !keep(c) })
	}
	return writeStopNoteFunc(root, workspace.StopNote{
		SessionID:      sessionID,
		PendingCallIDs: pendingIDs(calls),
		PriorClass:     prior,
		By:             by,
	})
}

// pendingIDs are the ids of calls.
func pendingIDs(calls []sources.PendingCall) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.ID)
	}
	return out
}
