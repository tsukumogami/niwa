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

// The kinds of wake alert, spelt as the wake hold reasons they follow.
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
	// couldn't list for three passes.
	WakeAlertKotoUnreadable = "koto-unreadable"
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
		body = where + " is a niwa watch review with a met item of wait " + wait + ", and koto's list of its needs couldn't be read for three passes, so the pass hasn't woken it. Check that koto runs for this workspace; the next pass tries again, and " + cmd + " sends a turn by hand."
	default:
		return Alert{}, false
	}
	return Alert{Title: asciiTitle("niwa: " + title), Body: body, Kind: AlertFirst, Withheld: true}, true
}
