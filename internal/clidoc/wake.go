package clidoc

// The reason words an unknown event in the wake log carries: why the wake
// pass couldn't decide a checks item of a session's koto wait. They are a
// closed set of their own, apart from the refusal reasons, though
// config-unreadable is spelt the same as one. Adding a word here without
// adding it to the "Wake unknown reasons" table of
// docs/guides/program-results.md fails the page test.
const (
	WakeUnknownRefInvalid           = "ref-invalid"
	WakeUnknownRepoOutsideWorkspace = "repo-outside-workspace"
	WakeUnknownConfigUnreadable     = "config-unreadable"
	WakeUnknownAPIURLInvalid        = "api-url-invalid"
	WakeUnknownNoToken              = "no-token"
	WakeUnknownRateLimited          = "rate-limited"
	WakeUnknownForbidden            = "forbidden"
	WakeUnknownNotFound             = "not-found"
	WakeUnknownServerError          = "server-error"
	WakeUnknownTimeout              = "timeout"
	WakeUnknownResponseUnreadable   = "response-unreadable"
	WakeUnknownCheckNotListed       = "check-not-listed"
	WakeUnknownChecksInvalid        = "checks-invalid"
	WakeUnknownReadLimit            = "read-limit"
	WakeUnknownSpacingUnavailable   = "spacing-unavailable"
)

var wakeUnknownReasons = []Reason{
	{WakeUnknownRefInvalid, "The item's ref isn't exactly https://github.com/<owner>/<repo>/pull/<n>"},
	{WakeUnknownRepoOutsideWorkspace, "The pull request's repository isn't one the session's workspace declares"},
	{WakeUnknownConfigUnreadable, "The session's workspace configuration can't be read, so its repositories can't be told"},
	{WakeUnknownAPIURLInvalid, "NIWA_GITHUB_API_URL is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so the pass made no GitHub request"},
	{WakeUnknownNoToken, "No GitHub token could be found on the host"},
	{WakeUnknownRateLimited, "The forge's rate limit was reached, or the last answer left under 20% of it before its reset"},
	{WakeUnknownForbidden, "The forge refused the read: a 401, a 403 that isn't a rate limit, or another 4xx"},
	{WakeUnknownNotFound, "The forge answered 404 or 422 for the pull request or its head"},
	{WakeUnknownServerError, "The forge answered 5xx, or the request failed before an answer"},
	{WakeUnknownTimeout, "A request passed its 10 seconds, or the pass's 60-second budget was spent"},
	{WakeUnknownResponseUnreadable, "An answer was over 8 MiB, didn't parse, or lacked what the read needs"},
	{WakeUnknownCheckNotListed, "A check the item names isn't listed by the check runs, the jobs or the combined status, the item names none, or it names * and nothing is listed"},
	{WakeUnknownChecksInvalid, "The item names * beside another check; * stands for every check and has to be the only name"},
	{WakeUnknownReadLimit, "The pass had already read 10 pull requests or made its 30 GitHub requests, or ran out of requests part way through this pull request's read"},
	{WakeUnknownSpacingUnavailable, "The pass couldn't keep its forge reads spaced, so it made no GitHub request: the forge stamp is there and can't be read, it can't be written, or this host's files can't be locked"},
}

// WakeUnknownReasons returns every unknown reason word with its meaning, in
// the order the reference page lists them.
func WakeUnknownReasons() []Reason {
	return append([]Reason(nil), wakeUnknownReasons...)
}

// The reason words a wake record, or a held, refused or deferred line of the
// wake log, carries when the word isn't one of retask's refusal words: why
// the wake pass held, refused or put off a session's wake. A refused line
// may also carry a retask refusal word, from the retask path the wake runs
// through, and a niwa watch review's record and held line may carry one of
// four: no-session-id, invalid-record, options-drift and settings-drift. Any
// session's record and held line may carry transcript-dir-gone, hooks-missing
// or dir-not-trusted, retask's refusals that no later pass clears on its own,
// and a sent-unconfirmed record of a session the wake stopped live may carry
// dir-not-trusted when its turn is saved for its next start.
// Adding a word here without adding it to the "Wake hold reasons" table of
// docs/guides/program-results.md fails the page test.
const (
	WakeHoldSwitchOff            = "switch-off"
	WakeHoldRunning              = "running"
	WakeHoldRunningOverdue       = "running-overdue"
	WakeHoldKeptUp               = "kept-up"
	WakeHoldKeptUpOverdue        = "kept-up-overdue"
	WakeHoldAlreadyWoken         = "already-woken"
	WakeHoldOutcomeLost          = "outcome-lost"
	WakeHoldWaitChanged          = "wait-changed"
	WakeHoldNotMet               = "not-met"
	WakeHoldCantTell             = "cant-tell"
	WakeHoldRecordUnreadable     = "record-unreadable"
	WakeHoldStoppedOnPurpose     = "stopped-on-purpose"
	WakeHoldReleaseUnknown       = "release-unknown"
	WakeHoldStopNoteUnreadable   = "stop-note-unreadable"
	WakeHoldWakeLimit            = "wake-limit"
	WakeHoldQuietPeriod          = "quiet-period"
	WakeHoldUnitOver             = "unit-over"
	WakeHoldPassFull             = "pass-full"
	WakeHoldHeadMoved            = "head-moved"
	WakeHoldPullClosed           = "pull-closed"
	WakeHoldNotArmed             = "not-armed"
	WakeHoldOwnTask              = "own-task"
	WakeHoldStopsBlocked         = "stops-blocked"
	WakeHoldTurnUnconfirmed      = "turn-unconfirmed"
	WakeHoldAttached             = "attached"
	WakeHoldAttachedOverdue      = "attached-overdue"
	WakeHoldAttachUnknown        = "attach-unknown"
	WakeHoldAttachUnknownOverdue = "attach-unknown-overdue"
	// The words of a wake to a niwa watch review: its koto wait ended with no
	// turn sent, or with niwa unable to tell; a person's answer niwa doesn't
	// pass on; and koto's needs unreadable when the wake is due.
	WakeHoldWaitClearedUnsent = "wait-cleared-unsent"
	WakeHoldWaitClearUnknown  = "wait-clear-unknown"
	WakeHoldOwnWords          = "own-words"
	WakeHoldAnswerMismatch    = "answer-mismatch"
	WakeHoldKotoUnreadable    = "koto-unreadable"
)

var wakeHoldReasons = []Reason{
	{WakeHoldSwitchOff, "The wake pass is off on this host; the first pass after a person runs niwa wake on sends the wake"},
	{WakeHoldRunning, "The session is live and idle with a met item, and the wake pass won't stop it: it is a niwa watch review, its job state doesn't state both in-flight counts at 0, or the switch was turned on under older terms that don't allow the stop. It is woken once its process ends. A live busy session, and a live waiting one whose dialog the wake may not clear, is refused with this word and holds nothing"},
	{WakeHoldRunningOverdue, "The session has been held running for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route while the wake switch is on"},
	{WakeHoldKeptUp, "The session's turn is over and only a background shell or Monitor keeps its process up, so Claude Code lists it busy; the wake pass never stops it, since the stop would kill that task, and wakes it once its process ends"},
	{WakeHoldKeptUpOverdue, "The session has been held kept-up for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route while the wake switch is on"},
	{WakeHoldAlreadyWoken, "The session's wake record shows this wait woken already: claimed, delivered, sent-unconfirmed or spent"},
	{WakeHoldOutcomeLost, "A run claimed the wait and ended before it settled; the wait is spent and gets no wake"},
	{WakeHoldWaitChanged, "Read again under the lock, the session's wait is no longer the one the pass read"},
	{WakeHoldNotMet, "Read again under the lock, no item of the wait is met"},
	{WakeHoldCantTell, "niwa can't tell something the wake needs: the wait, when a person last typed in the session (its transcript can't be read, or may hold a newer turn further back than niwa reads), or, for a niwa watch review, its pull request's head or the sandbox posture its settings are checked under"},
	{WakeHoldRecordUnreadable, "The session's wake record can't be read or written"},
	{WakeHoldStoppedOnPurpose, "Somebody stopped the session with niwa stop, and nobody has taken it up again since; a turn a person types in it, their answer to a permission prompt, niwa retask or niwa resume releases the hold"},
	{WakeHoldReleaseUnknown, "Somebody stopped the session with niwa stop, and niwa can't tell whether anybody has taken it up again since: something after the stop doesn't say who sent it, or the session's transcript or ledger can't be read or doesn't reach back to the stop. What releases stopped-on-purpose releases this hold too"},
	{WakeHoldStopNoteUnreadable, "The session's stop note is there and can't be read, so niwa can't tell whether niwa stop stopped it; the wake is refused, nothing is held, and nothing is stopped or woken until the note can be read or is gone"},
	{WakeHoldWakeLimit, "The session has been woken 10 times since a person last typed in it; their next turn releases the hold. A person is alerted over the alert route while the wake switch is on"},
	{WakeHoldQuietPeriod, "A person typed in the session within the last 15 minutes, or may have: in a turn niwa can't tell from its own prompt, or in an entry it can't count. The hold ends 15 minutes after that turn, or after the latest time the entry may have been written"},
	{WakeHoldUnitOver, "The session's instance carries a valid over mark; the removal takes the unit from there"},
	{WakeHoldPassFull, "All 8 of the pass's send slots were taken; the next pass sends this one first"},
	{WakeHoldHeadMoved, "The session is a niwa watch review, and its pull request's head is past the commit the review was dispatched for; niwa watch continues the review at the new head"},
	{WakeHoldPullClosed, "The session is a niwa watch review, and its pull request is merged or closed; the hold ends if the pull request is opened again"},
	{WakeHoldNotArmed, "A session waiting on a person's answer to a question dialog whose need was settled elsewhere, on a host no person armed with niwa observe arm; the wake clears such a dialog only on an armed host, and holds it until then"},
	{WakeHoldOwnTask, "The session is waiting on a question dialog the wake could clear, but its wait holds a task item that hasn't ended, and stopping the session would end that task; the hold is released when the task ends"},
	{WakeHoldStopsBlocked, "The session is live and idle with nothing in flight, but an earlier stop on this host left a session whose turn wasn't confirmed, so the wake pass stops no more running sessions until a person runs niwa wake on again; sessions that have ended are still woken"},
	{WakeHoldTurnUnconfirmed, "The wake pass stopped the session while it was live and idle, and couldn't confirm it took its turn before anything was sent; a person is alerted whatever the switch says, no more running sessions are stopped on the host, and since the turn may have arrived no pass sends this wait to the session again until a person runs niwa wake on"},
	{WakeHoldAttached, "The session is live and idle with nothing in flight, and a claude attach process for it is running; the wake pass never stops a session with a terminal attached, writes no stops block and alerts nobody for it, and stops and resumes the session once the terminal closes"},
	{WakeHoldAttachedOverdue, "The session has been held attached for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route once per hold, and the alert suggests neither ending nor retasking the session, which would lose text typed into the terminal and not sent"},
	{WakeHoldAttachUnknown, "The session is live and idle with nothing in flight and no claude attach process for it is found, but Claude Code's status record for its process doesn't read unwatched true: the field is absent or false, the record can't be read or names another session, the session is listed with no pid, or the process search failed; niwa can't tell whether a terminal is attached, so it doesn't stop the session, and the record's attach_read says what was read"},
	{WakeHoldAttachUnknownOverdue, "The session has been held attach-unknown for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route once per hold, and the alert suggests neither ending nor retasking the session"},
	{WakeHoldWaitClearedUnsent, "The session is a niwa watch review whose koto wait was ended for a turn that wasn't sent; the wait is spent, isn't counted towards the wake limit, and a person is alerted to send the turn by hand with niwa retask"},
	{WakeHoldWaitClearUnknown, "The session is a niwa watch review whose koto wait niwa tried to end for a turn that wasn't sent, and koto couldn't say whether it ended; the wait is spent, isn't counted towards the wake limit, and a person is alerted"},
	{WakeHoldOwnWords, "The session is a niwa watch review, and a person answered its need in their own words, which niwa doesn't pass on; a person is alerted with the follow-up command, and a delivered follow-up is the review's turn"},
	{WakeHoldAnswerMismatch, "The session is a niwa watch review, and its need's question or the answer's option isn't in the form niwa raised it, so niwa doesn't pass the answer on; a person is alerted with the follow-up command, and a delivered follow-up is the review's turn"},
	{WakeHoldKotoUnreadable, "The session is a niwa watch review, and koto's list of its needs can't be read when its wake is due; nothing is cleared or sent, the next pass tries again, and after 6 minutes a person is alerted"},
}

// WakeHoldReasons returns every wake hold reason word with its meaning, in
// the order the reference page lists them.
func WakeHoldReasons() []Reason {
	return append([]Reason(nil), wakeHoldReasons...)
}
