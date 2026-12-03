package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The person-prompt guard. Retask hands a worker its next task only when no
// person is being asked something: a permission prompt, a plan to approve, a
// question the worker put to its owner. Claude Code's job state says so
// while the session runs (block, needs, a blocked state or tempo, a row
// status of waiting), but a stop clears all of it (measured on Claude Code
// 2.1.335): after the stop, the transcript is what's left, ending on the
// call that waited. So the guard reads the transcript too, and tells a call
// niwa's own stop cut from one a person was asked about by the stop note
// niwa writes before it stops a worker. No flag passes the guard.

// personPromptTools are the tool calls that wait on a person by what they
// are: a question for the owner and a plan to approve. One left unanswered
// refuses whatever a stop note says.
var personPromptTools = []string{"AskUserQuestion", "ExitPlanMode"}

// stopNotePriorRefuses are the prior classes of a stop note that refuse: the
// session was waiting on a person, or a person was attached to it, when niwa
// stopped it.
var stopNotePriorRefuses = []string{stopPriorAwaitingInput, stopPriorAttached}

// readPendingCallsFunc reads the calls a transcript's last turn left
// unanswered. A seam so a test can make the read fail.
var readPendingCallsFunc = sources.ReadPendingCalls

// promptGuard is the guard's verdict: "" when no person is being asked, or
// the reason retask refuses with awaiting-input.
type promptGuard struct {
	refuse string
	// pending are the transcript's unanswered calls, which the stop note
	// retask writes names.
	pending []sources.PendingCall
}

// guardTranscript judges the transcript's unanswered calls for a worker in
// state. A call to a person-prompt tool refuses in every state. For a
// stopped worker a stop note that says the session was waiting on a person
// or attached refuses, pending calls or not, and so does one that can't be
// read; every other unanswered call must be one the note names. For a live
// worker those calls are the turn in
// progress, which the job state's own signals judge, and retask's stop
// note will name them.
func guardTranscript(root, sessionID, transcript string, state workerState) promptGuard {
	pending, err := readPendingCallsFunc(transcript)
	if err != nil {
		return promptGuard{refuse: fmt.Sprintf("its transcript can't be read to tell whether a person is being asked (%v)", err)}
	}
	for _, c := range pending {
		if slices.Contains(personPromptTools, c.Name) {
			return promptGuard{refuse: fmt.Sprintf("its transcript ends on an unanswered %s call, which waits on a person", c.Name), pending: pending}
		}
	}
	if state != stoppedWithEntry {
		return promptGuard{pending: pending}
	}
	// A stopped worker's note is read even when nothing is pending: niwa
	// stop records what the job state said, which the stop then clears, so a
	// session stopped while it waited on a person can end on a clean
	// end_turn.
	note, err := workspace.ReadStopNote(root, sessionID)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist) && len(pending) == 0:
		return promptGuard{pending: pending}
	case err != nil && len(pending) == 0:
		return promptGuard{refuse: fmt.Sprintf("its stop note can't be read (%v), so retask can't tell whether niwa stopped it while a person was being asked", err)}
	case err != nil:
		return promptGuard{refuse: "its transcript ends on an unanswered tool call that no stop of niwa's names, so it may be waiting on a person's approval", pending: pending}
	}
	if slices.Contains(stopNotePriorRefuses, note.PriorClass) {
		return promptGuard{refuse: fmt.Sprintf("niwa stopped it while it was %s", note.PriorClass), pending: pending}
	}
	for _, c := range pending {
		if !slices.Contains(note.PendingCallIDs, c.ID) {
			return promptGuard{refuse: "its transcript ends on an unanswered tool call that no stop of niwa's names, so it may be waiting on a person's approval", pending: pending}
		}
	}
	return promptGuard{pending: pending}
}

// writeStopNoteFunc writes a stop note; a seam so a test can make the write
// fail.
var writeStopNoteFunc = workspace.WriteStopNote

// noteStop writes the stop note for sessionID under root just before niwa
// stop stops it: the calls its transcript's last turn leaves unanswered now,
// and prior, what the session was doing. A transcript that can't be read
// leaves the note naming no call, so a call found there later refuses. A
// call the worker makes after this read and before the stop lands isn't
// named either, and refuses the same way.
func noteStop(root, transcript, sessionID, prior string) error {
	return writeNote(root, transcript, sessionID, prior, nil)
}

// noteStopSeen is noteStop for retask, which names only the calls that are
// still unanswered now and that its guard already saw unanswered. A call
// made between the guard's read and this one was never judged, and may be
// a permission prompt that came up in between, so the note leaves it out
// and a later retask refuses it. A busy worker's turn moves on between the
// two reads, which is why the note isn't the guard's list as it stood.
func noteStopSeen(root, transcript, sessionID, prior string, seen []sources.PendingCall) error {
	ids := pendingIDs(seen)
	return writeNote(root, transcript, sessionID, prior, func(c sources.PendingCall) bool {
		return slices.Contains(ids, c.ID)
	})
}

// writeNote reads the transcript's unanswered calls and writes the stop note
// naming those keep allows, or all of them when keep is nil.
func writeNote(root, transcript, sessionID, prior string, keep func(sources.PendingCall) bool) error {
	// A transcript that can't be read leaves the note naming no call, so
	// every call found there later refuses. Returning the error instead
	// would refuse the stop itself, which a stuck worker may need.
	calls, _ := readPendingCallsFunc(transcript)
	if keep != nil {
		calls = slices.DeleteFunc(calls, func(c sources.PendingCall) bool { return !keep(c) })
	}
	return writeStopNoteFunc(root, workspace.StopNote{
		SessionID:      sessionID,
		PendingCallIDs: pendingIDs(calls),
		PriorClass:     prior,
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

// awaitingInputText is the text of an awaiting-input refusal: why, when it
// isn't Claude Code's own job state or listing that said so, and the way a
// person answers it.
func awaitingInputText(sessionID, shortID, why string) string {
	if why == "" {
		return fmt.Sprintf("session %s is waiting for an answer; attach to it with claude attach %s", sessionID, shortID)
	}
	return fmt.Sprintf("session %s is waiting for an answer (%s); attach to it with claude attach %s", sessionID, why, shortID)
}

// questionsRefusalText is the text of an awaiting-input refusal from the koto
// question read: an open person question, a session koto holds no anchor
// for, or a read that didn't finish.
//
// A missing anchor gets its own text because a retry can't change it: the
// anchor is created when the session starts, by the koto-skills plugin's
// SessionStart hook, so a worker that started without one never gets one and
// only a person who attaches can say whether it waits on them.
func questionsRefusalText(sessionID, shortID string, q personQuestions, err error) string {
	var missing *questionsAnchorMissingError
	if errors.As(err, &missing) {
		return fmt.Sprintf("session %s holds no koto anchor (koto has no %s). The koto-skills plugin's SessionStart hook creates one when a session starts, so this worker started without it and retask can't tell whether it waits on a person; attach to it with claude attach %s",
			sessionID, missing.anchor, shortID)
	}
	if err != nil {
		return fmt.Sprintf("%s, so retask can't tell whether session %s waits on a person. Retry; to check by hand, run /shirabe:pending, or attach with claude attach %s",
			questionRefusalReason(err), sessionID, shortID)
	}
	return fmt.Sprintf("session %s has %d open question(s) addressed to a person in its koto workflows; answer them with /shirabe:pending, or attach with claude attach %s",
		sessionID, q.Open, shortID)
}
