package observe

import (
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// A dispatched session that stopped, or that stands idle on an error, has a
// cause: what stopped it, and so whether it could ever be brought back and
// when. causeOf works it out from the observer's own reading of the session,
// the daemon log and the facts package cli reads (StopFacts). It is pure and
// changes nothing.
//
// causeOf's checks run in order and the first that applies is the cause.
// Everything that could be somebody's own stop comes before every cause that
// is brought back, so a usage limit at the end of a transcript never hides
// one. The guide lists the checks in the same order; causeTable is only the
// words and what they mean.

// Cause is the word for what stopped or stalled a session.
type Cause string

// The cause words, in the order of the table (causeTable).
const (
	CauseStoppedOnPurpose Cause = "stopped-on-purpose"
	CauseRetaskStopped    Cause = "retask-stopped"
	CauseHandover         Cause = "handover"
	CauseContextFull      Cause = "context-full"
	CauseStalledOnPerson  Cause = "stalled-on-person"
	CauseWaitingOnPerson  Cause = "waiting-on-person"
	CauseUsageLimit       Cause = "usage-limit"
	CauseResetUnknown     Cause = "reset-unknown"
	CauseRequestFailed    Cause = "request-failed"
	CauseNeedsPerson      Cause = "needs-person"
	CauseHostRestarted    Cause = "host-restarted"
	CauseIdleRetired      Cause = "idle-retired"
	CauseProcessDied      Cause = "process-died"
	CauseUnknown          Cause = "cause-unknown"
)

// causeRow is one cause word, whether a session with it is ever brought back,
// and what it means.
type causeRow struct {
	cause   Cause
	back    string
	meaning string
}

// causeTable is every cause a decision line can carry. It isn't the order
// causeOf checks them in: cause-unknown is the last row here, and most of its
// checks come before usage-limit's. The guide prints it (RenderCauseMarkdown),
// and TestCauseTableNamesEveryConstant fails when a Cause constant is missing
// here.
var causeTable = []causeRow{
	{CauseStoppedOnPurpose, "no", "somebody stopped the session with `niwa stop`, and nobody is known to have taken it up again since"},
	{CauseRetaskStopped, "no", "a niwa retask stopped the session in order to wake it, and no turn is known to have come since; the command that did it has already said the wake didn't go through"},
	{CauseHandover, "no", "a handoff record says the stop handed the work to a successor; nothing writes such a record yet, so no line carries this word"},
	{CauseContextFull, "no", "the session ran out of context; niwa has no way to read that yet, so no line carries this word"},
	{CauseStalledOnPerson, "no", "the session ended a turn on an error while a person's answer was owed to it, whether its process is still there or not"},
	{CauseWaitingOnPerson, "no", "the session was retired, died or was stopped by a host restart while a person's answer was owed to it, and its last turn didn't end on an error"},
	{CauseUsageLimit, "yes", "the session's last turn is the runner's usage-limit error, with a reset time niwa can read; it is due 2 minutes after that time"},
	{CauseResetUnknown, "no", "the session's last turn is the runner's usage-limit error, and it gives no reset time niwa can use: none at all, one no later than the error itself, or one more than 8 days after the error or after the pass"},
	{CauseRequestFailed, "yes", "the session's last turn is a server error a retry can fix; it is due 5 minutes after it was first seen, 15 after one bring-back that didn't hold and 45 after two"},
	{CauseNeedsPerson, "no", "the session's last turn is a failed request only a person can fix: a failed sign-in, or a request that was refused"},
	{CauseHostRestarted, "yes", "the host restarted while the session was working; it is due at the first pass after that"},
	{CauseIdleRetired, "yes, once work is queued for it", "the runner retired the session while it was idle, or the host restarted while it was"},
	{CauseProcessDied, "yes", "the session's process died with no host restart; it is due at the second pass in a row that finds it dead"},
	{CauseUnknown, "no", "niwa can't tell what stopped the session, whether it stopped at all when it is listed more than once, or whether a person's answer is owed to it, or can't rule out that somebody stopped it; the reason says which where it can"},
}

const (
	// ResetGrace is how long past a usage limit's reset time a session is
	// due.
	ResetGrace = 2 * time.Minute
	// ResetMax is the longest a reset time may lie after the error line's
	// own time, and after the clock of the pass that reads it. The longest
	// limit the runner has is seven days.
	ResetMax = 8 * 24 * time.Hour
)

// The closed set of words a decision line carries for which usage limit was
// hit.
const (
	limitFiveHour = "five_hour"
	limitSevenDay = "seven_day"
	limitOther    = "other"
)

// NoteKind is what a session's stop note says about its stop.
type NoteKind int

const (
	// NoteUnreadable is a note that is there and can't be read, or one
	// nobody read. It is the zero value, so a fact left out never reads as
	// no stop.
	NoteUnreadable NoteKind = iota
	// NoteNone is no note, or one that says nothing about the stop: it names
	// nobody, or somebody has taken the session up since.
	NoteNone
	// NoteStanding is a niwa stop nobody has released.
	NoteStanding
	// NoteReleaseUnknown is a niwa stop niwa can't tell has been released.
	NoteReleaseUnknown
	// NoteRetask is a note a niwa retask wrote before its own stop, with no
	// turn known to have come since.
	NoteRetask
)

// NoteFact is a session's stop note as the cause reads it. WrittenAt,
// ByObserver and TurnUnknown belong to NoteRetask: when the note was written,
// whether the retask was the observer's own, and whether niwa couldn't tell
// if a turn has come since.
type NoteFact struct {
	Kind        NoteKind
	WrittenAt   time.Time
	ByObserver  bool
	TurnUnknown bool
}

// OverFact is whether the session's unit is marked over. The zero value is
// unreadable.
type OverFact int

const (
	OverUnreadable OverFact = iota
	OverNo
	OverYes
)

// WakeFact is the wake pass's record for the session: Known says the read
// settled, and Found that there is a record. State and Reason are its words,
// and Settled that its wake has ended. The zero value is unreadable.
type WakeFact struct {
	Known   bool
	Found   bool
	Settled bool
	State   string
	Reason  string
}

// StopFacts are the facts about a stopped or stalled session that package cli
// reads. Each is unreadable at its zero value, so a reader that isn't wired in
// never reads as a session that may be woken.
type StopFacts struct {
	StopNote   NoteFact
	Over       OverFact
	WakeRecord WakeFact
}

// stopReading is what one pass of the observer itself read about a session:
// its class and sources as Classify gave them, never what DecidedClass maps
// them to, and the pass's clock. Job is what the daemon log says of its job,
// and is empty for one with a live process. TurnEnd is the last turn as the
// transcript read gave it, which a reading's sources leave out for a live
// session whose turn didn't end on an error. Record is its job state, read in
// the same pass, whether the session has a process or not.
type stopReading struct {
	Reading Reading
	Job     sources.DaemonJob
	TurnEnd sources.TurnEnd
	Record  sources.JobRecord
	// Ran says the pass before this one read the session as anything but a
	// stop, an unreadable listing aside: a process that may have been its, or
	// a relaunch. A death has to be seen on two passes in a row.
	Ran bool
	Now time.Time
}

// stopCause is a session's cause with what the decision table needs of it.
//
// A cause that is never brought back has Never set and gives its own
// Decision and Reason. One that is brought back waits either for a time, Due,
// or for something else to happen: NotYet is then the decision until it has,
// and empty once it has. Wait is the reason word for either. Settle is the
// runner's word for how the job ended, kept only for a stop niwa can't rule
// somebody out of; Resets and LimitType are a usage limit's.
type stopCause struct {
	Cause     Cause
	Never     bool
	Decision  Decision
	Reason    DecisionReason
	Settle    string
	Due       time.Time
	NotYet    Decision
	Wait      DecisionReason
	Resets    time.Time
	LimitType string
}

// never is a cause no session is brought back from.
func never(c Cause, d Decision, why DecisionReason) stopCause {
	return stopCause{Cause: c, Never: true, Decision: d, Reason: why}
}

// causeOf is the cause of the stop or stall r describes. kept is what the
// store holds for the session's bring-backs.
func causeOf(r stopReading, stop StopFacts, kept BringBackState) stopCause {
	src := r.Reading.Sources
	down := !src.liveRow()

	note := stop.StopNote
	switch note.Kind {
	case NoteStanding:
		return never(CauseStoppedOnPurpose, DecisionLeave, WhyStoppedOnPurpose)
	case NoteReleaseUnknown:
		return never(CauseStoppedOnPurpose, DecisionCantTell, WhyReleaseUnknown)
	case NoteNone, NoteRetask:
	default:
		return never(CauseUnknown, DecisionCantTell, WhyStopNoteUnreadable)
	}
	if stopKindOf(r.Reading) == stopTwice {
		// One of its rows may be a live one, so nothing below, which reads
		// how a session ended, says anything about it.
		return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
	}
	if down && note.Kind == NoteRetask && !kept.startedBefore(note) {
		return never(CauseRetaskStopped, DecisionLeave, WhyRetaskStopped)
	}
	if down && !nobodyStopped(src.State, r.Job) && !ownStop(note, r.Job, kept) {
		c := never(CauseUnknown, DecisionCantTell, WhyStopNotRuledOut)
		c.Settle = settleWord(r.Job)
		return c
	}
	if r.Reading.Class == ClassCantTell {
		return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
	}
	// A wake would take a question away from the person it was put to, so an
	// answer that is owed, or that can't be ruled out, comes before every
	// cause that is brought back.
	onError, turnRead := errorEnd(src.TurnEnd)
	switch owed := owedAnswer(r.Record, kept.LastLive); {
	case onError && owed == answerIsOwed:
		return never(CauseStalledOnPerson, DecisionLeave, WhyStalledOnPerson)
	case turnRead && owed == answerIsOwed && (r.Reading.Class == ClassRetired || r.Reading.Class == ClassProcessDied):
		return never(CauseWaitingOnPerson, DecisionLeave, WhyWaitingOnPerson)
	case !turnRead || owed == answerUnknown:
		return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
	}
	// The error line decides whatever took the process afterwards: a session
	// that hit its limit and then crashed still waits for the limit.
	switch src.TurnEnd {
	case sources.TurnEndRateLimit:
		if !resetReadable(src, r.Now) {
			return never(CauseResetUnknown, DecisionCantTell, WhyResetUnknown)
		}
		return stopCause{
			Cause: CauseUsageLimit, Reason: WhyUsageLimit,
			Due: src.LimitResets.Add(ResetGrace), Wait: WhyBeforeReset,
			Resets: src.LimitResets, LimitType: limitWord(src.LimitType),
		}
	case sources.TurnEndRequestError:
		return requestCause(src.ErrorKind, kept, r.Now)
	case sources.TurnEndUnknownError:
		return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
	}
	switch {
	case r.Reading.Reason == ReasonStoppedByReboot:
		// With no error line, what the session was doing is only in the store.
		// One last seen stalled has moved on since, to nobody knows what.
		switch kept.lastWord() {
		case LiveWorking:
			return stopCause{Cause: CauseHostRestarted, Reason: WhyHostRestarted}
		case LiveIdle:
			return idleCause(r.Record.Queued)
		}
	case r.Reading.Class == ClassRetired:
		return idleCause(r.Record.Queued)
	case r.Reading.Class == ClassProcessDied:
		c := stopCause{Cause: CauseProcessDied, Reason: WhyProcessDied, Wait: WhyTooSoon}
		if r.Ran || kept.Cause != CauseProcessDied || !kept.FirstSeen.Before(r.Now) {
			// The runner may be about to start it again itself.
			c.NotYet = DecisionLeave
		}
		return c
	}
	return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
}

// errorEnd reports whether a last turn that ended as end is an error the
// runner wrote in the reply's place, of a kind niwa knows or not, and whether
// how it ended was read at all.
func errorEnd(end sources.TurnEnd) (onError, read bool) {
	switch end {
	case sources.TurnEndRateLimit, sources.TurnEndRequestError, sources.TurnEndUnknownError:
		return true, true
	case sources.TurnEndClean, sources.TurnEndNotClean:
		return false, true
	}
	return false, false
}

// answerOwed is whether a stopped or stalled session waits for a person's
// answer. The zero value is that it can't be told.
type answerOwed int

const (
	answerUnknown answerOwed = iota
	answerNotOwed
	answerIsOwed
)

// owedAnswer works that out from the session's job state and what it was last
// seen doing, which for a stall is what it was doing before the stall.
//
// The runner writes a stated need into the job state of a session its usage
// limit stopped, so a need by itself says neither: what the session was doing
// decides, and with nothing known of that, it can't be told.
func owedAnswer(job sources.JobRecord, last *LastLive) answerOwed {
	var before LiveWord
	if last != nil {
		before = last.What
		if before == LiveStalled {
			before = last.Before
		}
	}
	switch {
	case job.Ask == sources.AskAsked, job.Block == sources.JobBlockRecord,
		before == LiveDialog, before == LiveAsked:
		return answerIsOwed
	case job.Ask != sources.AskNone:
		return answerUnknown
	}
	switch job.Block {
	case sources.JobBlockNone, sources.JobBlockStateBlocked:
		return answerNotOwed
	case sources.JobBlockNeeds:
		if before == LiveWorking || before == LiveIdle {
			return answerNotOwed
		}
	}
	return answerUnknown
}

// The runner's words for the failed requests niwa knows what to do about.
const (
	errorServer         = "server_error"
	errorAuthentication = "authentication_failed"
	errorInvalidRequest = "invalid_request"
)

// requestBackoff is how long after it was first seen a session down on a
// server error is due, by how many times it was already brought back for one.
var requestBackoff = [MaxAttempts]time.Duration{5 * time.Minute, 15 * time.Minute, 45 * time.Minute}

// requestCause is the cause of a session whose last turn is a failed request
// of the runner's kind.
func requestCause(kind string, kept BringBackState, now time.Time) stopCause {
	switch kind {
	case errorServer:
		first := now
		if kept.Cause == CauseRequestFailed && !kept.FirstSeen.IsZero() {
			first = kept.FirstSeen
		}
		wait := requestBackoff[min(kept.Attempts[CauseRequestFailed], MaxAttempts-1)]
		return stopCause{Cause: CauseRequestFailed, Reason: WhyRequestFailed, Due: first.Add(wait), Wait: WhyBackingOff}
	case errorAuthentication, errorInvalidRequest:
		return never(CauseNeedsPerson, DecisionLeave, WhyNeedsPerson)
	}
	return never(CauseUnknown, DecisionCantTell, WhyCauseUnknown)
}

// idleCause is the cause of a session that went down with nothing to do: it
// is due once work is queued for it.
func idleCause(queued sources.Queued) stopCause {
	c := stopCause{Cause: CauseIdleRetired, Reason: WhyIdleRetired}
	switch {
	case !queued.Known:
		c.NotYet, c.Wait = DecisionCantTell, WhyQueueUnreadable
	case queued.Count <= 0:
		c.NotYet, c.Wait = DecisionLeave, WhyNoWork
	}
	return c
}

// wakeOwnedFor is how long a wake the wake pass has claimed or held keeps a
// session its own while the record's state and reason stay the same. A wake
// pass that runs settles each sooner.
const wakeOwnedFor = 60 * time.Minute

// The states of the wake pass's record the observer tells apart. Package wake
// owns the words; the observer can't import it, so
// TestTheWakeWordsAreTheWakePasses reads that package's source and holds the
// two together.
const (
	wakeClaimed = "claimed"
	wakeHeld    = "held"
)

// wakeHoldKind is what a reason a wake is held for says about the session.
type wakeHoldKind int

const (
	// holdOther is no reason to leave the session to the wake pass: most
	// never clear by themselves, so waiting could keep it down for good.
	holdOther wakeHoldKind = iota + 1
	// holdQuiet clears by itself soon.
	holdQuiet
	// holdRunning was about the session's process, and clears once that has
	// gone and the wake pass looks again.
	holdRunning
)

// wakeHolds is every reason a wake record can carry. A reason that isn't here
// leaves the session to the wake pass for as long as the record holds it.
var wakeHolds = map[string]wakeHoldKind{
	"quiet-period": holdQuiet,

	"running": holdRunning, "running-overdue": holdRunning,
	"kept-up": holdRunning, "kept-up-overdue": holdRunning,
	"attached": holdRunning, "attached-overdue": holdRunning,
	"attach-unknown": holdRunning, "attach-unknown-overdue": holdRunning,

	"switch-off": holdOther, "stops-blocked": holdOther, "turn-unconfirmed": holdOther,
	"transcript-dir-gone": holdOther, "hooks-missing": holdOther, "dir-not-trusted": holdOther,
	"not-armed": holdOther, "own-task": holdOther, "head-moved": holdOther, "pull-closed": holdOther,
	"already-woken": holdOther, "outcome-lost": holdOther, "wait-changed": holdOther, "not-met": holdOther,
	"cant-tell": holdOther, "record-unreadable": holdOther, "stopped-on-purpose": holdOther,
	"release-unknown": holdOther, "stop-note-unreadable": holdOther, "wake-limit": holdOther,
	"unit-over": holdOther, "pass-full": holdOther, "wait-cleared-unsent": holdOther,
	"wait-clear-unknown": holdOther, "own-words": holdOther, "answer-mismatch": holdOther,
	"koto-unreadable": holdOther, "no-session-id": holdOther, "invalid-record": holdOther,
	"options-drift": holdOther, "settings-drift": holdOther,
}

// wakeOwnership is how the wake pass's record stands to a session.
type wakeOwnership int

const (
	// wakeOwned is the zero value: a record niwa can't read, or can't make
	// out, is a wake waiting for as long as it is there.
	wakeOwned wakeOwnership = iota
	// wakeOwnedAWhile is one that counts for wakeOwnedFor.
	wakeOwnedAWhile
	// wakeNotOwned leaves the session to the observer.
	wakeNotOwned
)

// ownership reads w for a session that has no live process when down is set.
func (w WakeFact) ownership(down bool) wakeOwnership {
	switch {
	case !w.Known:
		return wakeOwned
	case !w.Found || w.Settled:
		return wakeNotOwned
	case w.State == wakeClaimed:
		return wakeOwnedAWhile
	case w.State != wakeHeld:
		return wakeOwned
	}
	switch wakeHolds[w.Reason] {
	case holdQuiet:
		return wakeOwnedAWhile
	case holdRunning:
		if down {
			return wakeOwnedAWhile
		}
		return wakeNotOwned
	case holdOther:
		return wakeNotOwned
	}
	return wakeOwned
}

// nobodyStopped reports whether the runner's own record rules out that
// somebody stopped the job: the listing, whose word for the job is state,
// doesn't show it stopped, and the daemon log's last word is that its process
// crashed, that the daemon retired it and then settled it done, or that it
// was started and never settled. Every other word could be somebody's stop,
// or is one niwa can't read.
//
// A retirement or a crash rules out a stop only when the log shows no such end
// since the job last started: a kill, a settle niwa doesn't know, or done with
// no retirement before it. One of those with a retirement or a crash after it
// may still be somebody's stop.
//
// The read starts part way into a long log. With no start of the job in it,
// such an end may lie before it, so none seen isn't none.
func nobodyStopped(state string, job sources.DaemonJob) bool {
	if state == stateStopped || job.OpenEnd != sources.DaemonNone || job.Claimed.IsZero() {
		return false
	}
	switch job.Event {
	case sources.DaemonCrashed, sources.DaemonRetired, sources.DaemonRunning:
		return true
	}
	return false
}

// ownStop reports whether the job's stop is one a bring-back made and retask
// confirmed: the note is the observer's own, no turn came after it, it was
// written after the job last started, the store holds that note's time as a
// confirmed stop's, and the daemon settled the job no earlier than the note.
// Any part that can't be read says no. Nothing writes ConfirmedStop until a
// bring-back is wired in, so outside the tests it always says no.
func ownStop(note NoteFact, job sources.DaemonJob, kept BringBackState) bool {
	return note.Kind == NoteRetask && note.ByObserver && !note.TurnUnknown &&
		!job.Claimed.IsZero() && note.WrittenAt.After(job.Claimed) &&
		kept.ConfirmedStop != nil && kept.ConfirmedStop.NoteAt.Equal(note.WrittenAt) &&
		!job.SettledAt.Before(note.WrittenAt)
}

// settleWord is the word a line carries for how the runner says the job
// ended: the end since it last started that could be somebody's stop, whatever
// the log says after that, and none when the log says nothing of it.
func settleWord(job sources.DaemonJob) string {
	switch {
	case job.OpenEnd != sources.DaemonNone:
		return string(job.OpenEnd)
	case job.Event == sources.DaemonNone:
		return "none"
	}
	return string(job.Event)
}

// resetReadable reports whether src's reset time is one to wait for: later
// than the error line, and no more than ResetMax after either the line or
// now. The bound on now is the observer's own clock, so a line with a made-up
// time can't push a wait past it.
func resetReadable(src Sources, now time.Time) bool {
	at, resets := src.ErrorAt, src.LimitResets
	return !at.IsZero() && resets.After(at) &&
		!resets.After(at.Add(ResetMax)) && !resets.After(now.Add(ResetMax))
}

// limitWord is the closed word for the transcript's limit type.
func limitWord(raw string) string {
	switch raw {
	case limitFiveHour, limitSevenDay:
		return raw
	}
	return limitOther
}

// liveRow reports whether the reading's row had a live process, as live does
// for the row itself.
func (src Sources) liveRow() bool { return src.PID > 0 && src.Status != "" }

// stopKind is how a reading stands to the bring-back decision.
type stopKind int

const (
	// stopNeither says nothing either way: no row, an unreadable listing, a
	// row the runner relaunched, or one that may still be running.
	stopNeither stopKind = iota
	// stopLive is a session with a live process that isn't stalled.
	stopLive
	// stopStalled is a live idle session whose last turn ended on an error.
	stopStalled
	// stopDown is a listed session with no live process that didn't finish.
	stopDown
	// stopTwice is a session the listing holds more than one row for, as it
	// does a stopped one that is also open in another program. No row is
	// picked, so whether it runs is unknown.
	stopTwice
)

// stopKindOf sorts r. A can't tell reading of a row with no live process is a
// stopped session only when its reason is about how it ended. One whose reason
// is that something of it may still be running gets no decision.
func stopKindOf(r Reading) stopKind {
	if r.Reason == ReasonDuplicateRows {
		return stopTwice
	}
	if r.Sources.liveRow() {
		switch {
		case r.Reason == ReasonRunnerRelaunched:
			return stopNeither
		case r.Class == ClassUsageLimit, r.Class == ClassFailedRequest:
			return stopStalled
		}
		return stopLive
	}
	switch r.Class {
	case ClassUsageLimit, ClassFailedRequest, ClassProcessDied, ClassRetired, ClassStoppedOnPurpose:
		return stopDown
	case ClassCantTell:
		switch r.Reason {
		case ReasonDaemonLogUnreadable, ReasonDaemonRunning, ReasonDaemonRetiring,
			ReasonUnknownSettle, ReasonUnknownErrorLine, ReasonTranscriptUnreadable,
			ReasonNoCleanTurnEnd, ReasonNoLiveProcess:
			return stopDown
		}
	}
	return stopNeither
}
