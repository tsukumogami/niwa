package observe

import "strings"

// The wake pass's alerts: a person is told, over the same route the session
// watcher uses, that a dispatched session lost a wake, reached the wake
// limit, or is still running, or kept up by a background shell or Monitor,
// past three passes with a met wait. They only
// tell, as every alert does. A wake alert never carries session text,
// whatever the route says: it names the session's short id, the host, the
// wait id and the kind, and never the session's label or an item's text.
// Each goes out once; it has no repeats and no cleared message, and the wake
// keeps its own marks of what it sent, never this package's alert store.

// The kinds of wake alert, spelt as the wake hold reasons they follow, but
// for turn-saved, the turn-unconfirmed case whose turn is kept for the
// session's next start.
const (
	// WakeAlertOutcomeLost is a wake a run claimed and never settled: the
	// wait is spent and gets no wake, and niwa retask delivers one by hand.
	WakeAlertOutcomeLost = "outcome-lost"
	// WakeAlertWakeLimit is a session woken ten times since a person last
	// typed in it, held until a person types in it.
	WakeAlertWakeLimit = "wake-limit"
	// WakeAlertRunningOverdue is a session still running past three passes
	// with a met item of its wait.
	WakeAlertRunningOverdue = "running-overdue"
	// WakeAlertKeptUpOverdue is a session whose turn is over, kept up past
	// three passes by a background shell or Monitor with a met item of its
	// wait.
	WakeAlertKeptUpOverdue = "kept-up-overdue"

	// The kinds of a wake to a niwa watch review, built by WakeReviewAlert.
	//
	// WakeAlertWaitClearedUnsent is a review whose koto wait was ended for a
	// turn that wasn't sent.
	WakeAlertWaitClearedUnsent = "wait-cleared-unsent"
	// WakeAlertWaitClearUnknown is a review whose koto wait niwa tried to
	// end for a turn that wasn't sent, and couldn't tell whether it ended.
	WakeAlertWaitClearUnknown = "wait-clear-unknown"
	// WakeAlertOwnWords is a review need a person answered in their own
	// words, which niwa doesn't pass on.
	WakeAlertOwnWords = "own-words"
	// WakeAlertAnswerMismatch is a review need whose question or option
	// isn't in the form niwa raised it, so its answer isn't passed on.
	WakeAlertAnswerMismatch = "answer-mismatch"
	// WakeAlertKotoUnreadable is a review with a met wait whose needs koto
	// couldn't list for 6 minutes.
	WakeAlertKotoUnreadable = "koto-unreadable"

	// WakeAlertAttachedOverdue is a live idle session with a terminal
	// attached past three passes with a met item of its wait, which the pass
	// doesn't stop. WakeAlertAttachUnknownOverdue is one niwa can't tell
	// has a terminal attached, for as long. Neither suggests ending or
	// retasking the session, which would lose text typed and not sent.
	WakeAlertAttachedOverdue      = "attached-overdue"
	WakeAlertAttachUnknownOverdue = "attach-unknown-overdue"
	// WakeAlertTurnUnconfirmed is a session the pass stopped while it was
	// live and idle, whose turn it couldn't confirm: no more running
	// sessions are stopped on the host until a person runs niwa wake on.
	WakeAlertTurnUnconfirmed = "turn-unconfirmed"
	// WakeAlertTurnSaved is the same stop when Claude Code refused to start
	// the session in its directory afterwards: the turn is saved and arrives
	// when the session next starts, and niwa doesn't send it again.
	WakeAlertTurnSaved = "turn-saved"
	// WakeAlertBlockUnwritten is either of those stops when the stops block
	// couldn't be written: the pass stopped no more running sessions, but a
	// later pass may.
	WakeAlertBlockUnwritten = "block-unwritten"
	// The refusals no later pass clears on its own, each held with its word.
	WakeAlertTranscriptDirGone = "transcript-dir-gone"
	WakeAlertHooksMissing      = "hooks-missing"
	WakeAlertDirNotTrusted     = "dir-not-trusted"
)

// waitIDMax is how many characters of the wait id an alert keeps. A real
// one is far shorter; the cut only bounds what a bad id could add.
const waitIDMax = 64

// WakeAlert builds the alert of kind for sessionID's wait waitID on host. It
// is always withheld, so the sender never refuses it as built under an older
// route. ok is false for a kind that isn't one of the three, which is a
// programming error.
func WakeAlert(kind, sessionID, waitID, host string) (a Alert, ok bool) {
	short := cutText(cleanText(shortID(sessionID)), shortIDLen)
	if host == "" {
		host = "an unnamed host"
	}
	host = cutText(cleanText(host), labelMax)
	wait := cutText(cleanText(waitID), waitIDMax)
	where := "Session " + short + " on " + host
	var title, body string
	switch kind {
	case WakeAlertOutcomeLost:
		title = where + " lost a wake"
		body = where + " lost its wake for wait " + wait + ": a run claimed it and ended before it settled, so the pass sends it none. niwa retask delivers the turn by hand."
	case WakeAlertWakeLimit:
		title = where + " reached the wake limit"
		body = where + " has been woken 10 times since a person last typed in it, the last time for wait " + wait + ". The pass holds it until a person types in it."
	case WakeAlertRunningOverdue:
		title = where + " is still running with a met wait"
		body = where + " is still running past three passes with a met item of wait " + wait + ", so the pass hasn't woken it. Look at the session and end what keeps it running, or let it go on; niwa retask sends the turn by hand and stops the session and its background work; niwa stop ends it."
	case WakeAlertKeptUpOverdue:
		title = where + " is kept up by background work with a met wait"
		body = where + " finished its turn, and a background shell or Monitor has kept it up past three passes with a met item of wait " + wait + ", so the pass hasn't woken it. Look at the session and end the background task if it is done, or let it go on; the session is woken once its process ends. niwa retask sends the turn by hand and stops the session and its background work; niwa stop ends it."
	case WakeAlertAttachedOverdue:
		title = where + " has a terminal attached with a met wait"
		body = where + " has had a terminal attached past three passes with a met item of wait " + wait + ", so the pass hasn't stopped it to give it its turn. Its turn is sent once the terminal closes, or send it from that terminal. Ending or retasking the session would lose anything typed into that terminal and not sent."
	case WakeAlertAttachUnknownOverdue:
		title = where + " may have a terminal attached with a met wait"
		body = where + " has a met item of wait " + wait + ", and for three passes niwa couldn't tell whether a terminal is attached to it, so the pass hasn't stopped it to give it its turn. niwa wake status says what was read. Its turn is sent once Claude Code's status record says no terminal is attached, or once the session's process ends; if a terminal is attached, the turn can be sent from there. Ending or retasking the session would lose anything typed into an attached terminal and not sent."
	case WakeAlertTurnUnconfirmed:
		title = where + " was stopped by niwa and its turn wasn't confirmed"
		body = where + " was idle with nothing running when the wake pass stopped it to give it its turn for wait " + wait + ", and niwa couldn't confirm the session started again with that turn. niwa stops no more running sessions on this host until a person runs niwa wake on again; sessions that have ended are still woken. Look at the session: niwa retask or niwa resume starts it again."
	case WakeAlertTurnSaved:
		title = where + " was stopped by niwa; its turn arrives at its next start"
		body = where + " was idle with nothing running when the wake pass stopped it to give it its turn for wait " + wait + ", and Claude Code then refused to start it in its directory, which it doesn't trust. The turn is saved and arrives when the session next starts; niwa doesn't send it again. niwa stops no more running sessions on this host until a person runs niwa wake on again."
	case WakeAlertBlockUnwritten:
		title = where + " was stopped by niwa, and stops can't be blocked"
		body = where + " was idle with nothing running when the wake pass stopped it to give it its turn for wait " + wait + ", and niwa couldn't confirm the session took that turn. niwa couldn't write the block that keeps it from stopping more running sessions, so it stopped no more in that pass, but a later pass may. Run niwa wake off until the host's niwa wake directory can be written, then look at the session: niwa sends it this wait again only after niwa wake on."
	case WakeAlertTranscriptDirGone:
		title = where + " can't be woken: its directory is gone"
		body = where + " has a met item of wait " + wait + ", but its transcript belongs to a directory that is gone, and Claude Code finds a session only from its own directory. The pass holds it; put that directory back and the next pass wakes it."
	case WakeAlertHooksMissing:
		title = where + " can't be woken where the workspace's hooks run"
		body = where + " has a met item of wait " + wait + ", but it can only be continued in a directory where niwa can't tell the workspace's hooks would run, so the pass holds it."
	case WakeAlertDirNotTrusted:
		title = where + " can't be woken in an untrusted directory"
		body = where + " has a met item of wait " + wait + ", but it can only be continued in a directory Claude Code doesn't trust, and niwa doesn't grant that trust by itself. The pass holds it until the directory is trusted."
	default:
		return Alert{}, false
	}
	return Alert{Title: asciiTitle("niwa: " + title), Body: body, Kind: AlertFirst, Withheld: true}, true
}

// WakeReviewAlert builds the alert of one of the review kinds for the niwa
// watch review sessionID, whose staged handle is handle, and its wait waitID,
// on host. The follow-up command it names is niwa retask with the handle, or
// the short id when the handle is empty; the person types the text. It never
// carries a need's question, an answer, or anything a person typed. ok is
// false for any other kind.
func WakeReviewAlert(kind, sessionID, waitID, handle, host string) (a Alert, ok bool) {
	short := cutText(cleanText(shortID(sessionID)), shortIDLen)
	if host == "" {
		host = "an unnamed host"
	}
	host = cutText(cleanText(host), labelMax)
	wait := cutText(cleanText(waitID), waitIDMax)
	name := cutText(cleanText(handle), labelMax)
	if name == "" || strings.ContainsAny(name, " \t") {
		name = short
	}
	where := "Session " + short + " on " + host
	cmd := "niwa retask -- " + name + " <text>"
	var title, body string
	switch kind {
	case WakeAlertWaitClearedUnsent:
		title = where + " wasn't sent its turn"
		body = where + " is a niwa watch review. Its koto wait " + wait + " was ended for a turn that wasn't sent, so the review hasn't had that turn and no wake comes for it. Send the turn by hand: " + cmd
	case WakeAlertWaitClearUnknown:
		title = where + " may not have its wait"
		body = where + " is a niwa watch review. niwa tried to end its koto wait " + wait + " for a turn that wasn't sent, and couldn't tell whether the wait ended, so the pass sends no wake for it. Send the turn by hand: " + cmd
	case WakeAlertOwnWords:
		title = where + " didn't get a person's answer"
		body = where + " is a niwa watch review. A person answered its need for wait " + wait + " in their own words; niwa doesn't pass a person's words on, so the review didn't get them. Send them as a follow-up: " + cmd
	case WakeAlertAnswerMismatch:
		title = where + " didn't get a person's answer"
		body = where + " is a niwa watch review. Its need for wait " + wait + " was answered, but the question or the option isn't in the form niwa raised it, so niwa didn't pass the answer on and the review didn't get it. Tell it the answer in a follow-up: " + cmd
	case WakeAlertKotoUnreadable:
		title = where + " can't be woken: koto unreadable"
		body = where + " is a niwa watch review with a met item of wait " + wait + ", and koto's list of its needs couldn't be read for 6 minutes, so the pass hasn't woken it. Check that koto runs for this workspace; the next pass tries again, and " + cmd + " sends a turn by hand."
	default:
		return Alert{}, false
	}
	return Alert{Title: asciiTitle("niwa: " + title), Body: body, Kind: AlertFirst, Withheld: true}, true
}
