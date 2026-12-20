package observe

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
