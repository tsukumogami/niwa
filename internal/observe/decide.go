package observe

import "time"

// The observer decides, for every dispatched session a pass classes as
// standing on a dialog, whether the dialog should be got moving, and records
// the decision with its reason word on a decision line. The decision is a
// pure function of the session's facts, its kept state and the clock; it
// changes nothing. Its last row is act only on a host that is armed and has
// an acting function (DecideInput.CanAct), and would-act everywhere else.
//
// Stopped and stalled sessions have a table of their own (bringback.go),
// which shares the words here.

// Decision is what the observer decided for a session: one standing on a
// dialog, one that stopped or stalled, or an idle worker whose parent is gone.
type Decision string

// The decision words.
const (
	// DecisionLeave leaves the session as it is for a reason the table names.
	DecisionLeave Decision = "leave"
	// DecisionCantTell leaves the session as it is because a fact couldn't be
	// read; the observer decides again on the next pass.
	DecisionCantTell Decision = "cant-tell"
	// DecisionAct gets the session moving. Only a host that can act reaches
	// it.
	DecisionAct Decision = "act"
	// DecisionWouldAct is where the observer would have acted, on a host
	// where acting is off.
	DecisionWouldAct Decision = "would-act"
)

// DecisionReason is the reason word a decision line carries.
type DecisionReason string

// The reason words the table gives, in its order. An unreadable fact names
// the first fact that couldn't be read, in the order mode, wait record,
// attempt count, person activity, dialog age. The attempt count's fact takes
// in the session's wake history and the host's act history, so either one
// unreadable is attempts-unreadable.
const (
	WhyPromptOwned            DecisionReason = "prompt-owned"
	WhyPromptOwnerUnreadable  DecisionReason = "prompt-owner-unreadable"
	WhyModeUnreadable         DecisionReason = "mode-unreadable"
	WhyHoldUnreadable         DecisionReason = "hold-unreadable"
	WhyAttemptsUnreadable     DecisionReason = "attempts-unreadable"
	WhyActivityUnreadable     DecisionReason = "activity-unreadable"
	WhyUnattributedUnreadable DecisionReason = "unattributed-unreadable"
	WhyTurnInDoubt            DecisionReason = "turn-in-doubt"
	WhyAgeUnknown             DecisionReason = "age-unknown"
	WhyInteractive            DecisionReason = "interactive"
	WhyHeld                   DecisionReason = "held"
	// WhyNeedsUnreadable and WhyBlockingNeed take the place of WhyHeld where
	// the workspace configures a needs read (needs.go): the read couldn't be
	// used, or the dialog asks a need the read marks blocking.
	WhyNeedsUnreadable DecisionReason = "needs-unreadable"
	WhyBlockingNeed    DecisionReason = "blocking-need"
	// The words from WhyQuestionOpen to WhyTerminalAttached are ReadPrompt's:
	// why a session at a permission prompt is left (prompt.go). Two more places
	// give some of them: ReadQuestion gives WhyOpenCallsUnreadable,
	// WhySubagentBesideCall and WhyStatusRecordUndecided for a question, and
	// package cli's dialogRefusal gives WhyTerminalAttached for a claude attach
	// process.
	WhyQuestionOpen          DecisionReason = "question-open"
	WhyQuestionRecorded      DecisionReason = "question-recorded"
	WhySandboxRequest        DecisionReason = "sandbox-request"
	WhyJobStateUnreadable    DecisionReason = "job-state-unreadable"
	WhyOpenCallsUnreadable   DecisionReason = "open-calls-unreadable"
	WhySubagentBesideCall    DecisionReason = "subagent-beside-call"
	WhyNoOpenCall            DecisionReason = "no-open-call"
	WhyStatusRecordUndecided DecisionReason = "status-record-undecided"
	WhyTerminalAttached      DecisionReason = "terminal-attached"
	WhyAttemptsUsed          DecisionReason = "attempts-used"
	WhyDailyLimit            DecisionReason = "daily-limit"
	WhyHostLimit             DecisionReason = "host-limit"
	WhyPersonActive          DecisionReason = "person-active"
	WhyUnattributedActive    DecisionReason = "unattributed-active"
	WhyTooSoon               DecisionReason = "too-soon"
	WhyNobodyThere           DecisionReason = "nobody-there"
)

// The reason words a decision line carries from outside the table: an act
// whose outcome a restart lost, a pending wake cleared without a wake, and
// the host's acting turned off by the observer itself. A cant-tell line after
// a failed act carries retask's own state word instead, or the refusal word
// of a session a program holds, which aren't listed here.
const (
	WhyOutcomeLost DecisionReason = "outcome-lost"
	WhyWakeStale   DecisionReason = "wake-stale"
	WhyDisarmed    DecisionReason = "disarmed"
	// WhyNoAuthority is an act niwa's authority check refused: the session
	// isn't its instance's dispatched session with a usable record, or its
	// level leaves its decisions to a dispatcher or a person. It is
	// cant-tell: authority can change in place, so an act refused before it
	// stopped or woke anything is tried again no sooner than RefusedWait
	// later. One refused after its own stop leaves a wake owed, which the next
	// pass decides about.
	WhyNoAuthority DecisionReason = "no-authority"
	// WhyCaseChanged refuses an act whose re-check read the session's needs
	// again and found the dialog's case is no longer the one the pass that
	// decided the act saw.
	WhyCaseChanged DecisionReason = "case-changed"
	// WhyDialogChanged and WhyWaitWordUnknown refuse an act whose last look
	// before the stop found the session on another dialog, on none, or on one
	// it can't name (StillStands).
	WhyDialogChanged   DecisionReason = "dialog-changed"
	WhyWaitWordUnknown DecisionReason = "wait-word-unknown"
	// WhyAuthorityUnreadable is an act refused because the authority check
	// couldn't answer for the session.
	WhyAuthorityUnreadable DecisionReason = "authority-unreadable"
	// WhyTranscriptUndecided is a permission prompt classed from Claude
	// Code's status record alone while the transcript disagreed with the
	// listing or couldn't be read (DecidesFromRecordAlone). It is cant-tell
	// and never enters the table.
	WhyTranscriptUndecided DecisionReason = "transcript-undecided"
	// WhyStoppedOnPurpose is a session stopped with niwa stop that nobody has
	// taken up again since: a wake it was owed is dropped, and it is neither
	// stopped nor woken.
	WhyStoppedOnPurpose DecisionReason = "stopped-on-purpose"
	// WhyReleaseUnknown is a session stopped with niwa stop when niwa can't
	// tell whether somebody has taken it up again since.
	WhyReleaseUnknown DecisionReason = "release-unknown"
	// WhyStopNoteUnreadable is a session whose stop note is there and can't
	// be read.
	WhyStopNoteUnreadable DecisionReason = "stop-note-unreadable"
)

// The reason words of the bring-back table (bringback.go), beside those it
// shares with the dialog's. The second group are cause words standing as the
// reason: a cause that is never brought back, or the one a session past every
// row would be brought back for. The meaning of a word no line carries yet says
// so.
const (
	WhyOverUnreadable     DecisionReason = "over-unreadable"
	WhyOver               DecisionReason = "over"
	WhyWakeOwned          DecisionReason = "wake-owned"
	WhyGaveUp             DecisionReason = "gave-up"
	WhyRetryWait          DecisionReason = "retry-wait"
	WhyBeforeReset        DecisionReason = "before-reset"
	WhyBackingOff         DecisionReason = "backing-off"
	WhyNoWork             DecisionReason = "no-work"
	WhyQueueUnreadable    DecisionReason = "queue-unreadable"
	WhyHolderUnreadable   DecisionReason = "holder-unreadable"
	WhyHeldElsewhere      DecisionReason = "held-elsewhere"
	WhyStopNotRuledOut    DecisionReason = "stop-not-ruled-out"
	WhyWorkInFlight       DecisionReason = "work-in-flight"
	WhyInFlightUnreadable DecisionReason = "in-flight-unreadable"
	WhyCauseChanged       DecisionReason = "cause-changed"

	WhyRetaskStopped   DecisionReason = "retask-stopped"
	WhyHandover        DecisionReason = "handover"
	WhyContextFull     DecisionReason = "context-full"
	WhyStalledOnPerson DecisionReason = "stalled-on-person"
	WhyWaitingOnPerson DecisionReason = "waiting-on-person"
	WhyNeedsPerson     DecisionReason = "needs-person"
	WhyResetUnknown    DecisionReason = "reset-unknown"
	WhyCauseUnknown    DecisionReason = "cause-unknown"
	WhyUsageLimit      DecisionReason = "usage-limit"
	WhyRequestFailed   DecisionReason = "request-failed"
	WhyHostRestarted   DecisionReason = "host-restarted"
	WhyIdleRetired     DecisionReason = "idle-retired"
	WhyProcessDied     DecisionReason = "process-died"
)

// stopStands reports whether reason is one a standing niwa stop gives. Each
// drops a wake the session was owed: the person who stopped it wants it down,
// and one niwa can't rule out counts the same.
func stopStands(reason DecisionReason) bool {
	switch reason {
	case WhyStoppedOnPurpose, WhyReleaseUnknown, WhyStopNoteUnreadable:
		return true
	}
	return false
}

// The reason words a workspace's answering commands give (answers.go). A
// command's hold is leave. A failed, timed-out, undecided or unreadable run,
// and a configuration that couldn't be read, are cant-tell, like every other
// fact niwa can't establish: the session is left as it is, no attempt is
// counted, and the next pass decides again. An act refused with one of them
// is tried again after RefusedWait instead, and one refused after its own stop
// leaves the session owed a wake. The mode question, with or without
// final_say, and question-owner give the same words.
const (
	WhyWorkspaceHeld           DecisionReason = "workspace-held"
	WhyAnswerFailed            DecisionReason = "answer-failed"
	WhyAnswerTimeout           DecisionReason = "answer-timeout"
	WhyAnswerUndecided         DecisionReason = "answer-undecided"
	WhyAnswerUnreadable        DecisionReason = "answer-unreadable"
	WhyAnswersConfigUnreadable DecisionReason = "answers-config-unreadable"
	// WhyModeNotAsked takes would-act's place where the workspace configures a
	// command the watcher would ask first and didn't (Config.Unasked).
	WhyModeNotAsked DecisionReason = "mode-not-asked"
	// WhyModeChanged refuses an act whose re-check found the session's mode
	// turned auto later than the pass that decided it read.
	WhyModeChanged DecisionReason = "mode-changed"
)

// ConditionLedgerMissing is the condition a disarmed line names when a
// delivered wake found no observe entry in the delivery ledger, or the ledger
// couldn't be read. The other conditions it can name are the summary's four
// accuracy conditions.
const ConditionLedgerMissing = "ledger-missing"

// The modes a session's facts give.
const (
	ModeInteractive = "interactive"
	ModeAuto        = "auto"
)

const (
	// DialogWait is how long a dialog stands before the observer would get
	// it moving.
	DialogWait = 10 * time.Minute
	// PersonWindow is how recent a person's activity, or an unattributed
	// turn, leaves a session alone.
	PersonWindow = 30 * time.Minute
	// MaxAttempts is the attempt count at which a session is left alone.
	MaxAttempts = 3
	// AttemptLapse is how long after its latest attempt, with no pass
	// classing it as standing on a dialog, a session's attempt count goes
	// back to zero. It is also how long a try to bring a session back that
	// ended without a delivered wake keeps the next one waiting.
	AttemptLapse = 30 * time.Minute
	// DailyWakes is the most delivered wakes a session gets in DailyWindow,
	// whatever its attempt count resets to.
	DailyWakes  = 6
	DailyWindow = 24 * time.Hour
	// HostActs is the most acts a host begins in HostWindow, across every
	// session. An act refused before it stopped or woke anything doesn't
	// count, unless it was a dialog's act and the refusal mode-changed or
	// case-changed (settleAct).
	HostActs   = 12
	HostWindow = time.Hour
	// RefusedWait is how long the dialog, or the owed wake, of an act that was
	// refused before it stopped or woke anything waits before it is tried
	// again. A dialog's mode-changed and case-changed, and disarmed, start no
	// wait (settleAct).
	RefusedWait = 10 * time.Minute
)

// Fact is one fact about a session. OK false means it couldn't be read.
type Fact[T any] struct {
	Value T
	OK    bool
}

// SessionFacts are the facts the session-facts document gives for a session:
// its mode, whether it holds a wait record, when a person was last active in
// it (the zero time, read, means no person has been), and when its last
// unattributed turn was: a human-labelled turn a resume started that niwa
// can't tell from a person's, or anything else that may be a person's and that
// niwa can't place, such as a line it can't read or an id the session has left
// (Marker.IDLeftAt). Package cli supplies them; the observer reads nothing of
// the kind itself. A zero time can also mean none within PersonWindow, in a
// transcript too long to read whole.
//
// An unattributed turn only ever holds: it leaves the session alone as a
// person's turn does, and it never resets the attempt count, which a person's
// activity does.
type SessionFacts struct {
	Mode                     Fact[string]
	Wait                     Fact[bool]
	LastPersonActivity       Fact[time.Time]
	LastUnattributedActivity Fact[time.Time]
	// TurnInDoubt says why LastUnattributedActivity isn't OK: a wake is owed,
	// or may be, and niwa can't tell whether the last such turn was a person's.
	TurnInDoubt bool
	// PersonDoubt and UnattributedDoubt say that LastPersonActivity or
	// LastUnattributedActivity isn't OK because of a turn in doubt. DoubtFor
	// gives a decision line's.
	PersonDoubt       Doubt
	UnattributedDoubt Doubt
}

// Doubt is what a decision line's detail says about a session left alone
// because niwa can't tell whether a turn there was its own or a person's. The
// zero value is no such turn.
type Doubt string

const (
	// DoubtTurn is a turn in the transcript of the id the session runs under.
	DoubtTurn Doubt = "a turn in doubt"
	// DoubtOldID is a turn in the transcript of the id the session had before,
	// whatever is in the current one's: nothing done later ends that doubt. It
	// begins with DoubtTurn, so a reader finds both by the one.
	DoubtOldID Doubt = "a turn in doubt from before the session changed its id"
)

// DoubtFor is the turn in doubt behind a decision with reason on f, "" when
// something else is. Each of the reason words is about one of f's facts, so it
// says which one the table went by.
func (f SessionFacts) DoubtFor(reason DecisionReason) Doubt {
	switch {
	case reason == WhyActivityUnreadable && !f.LastPersonActivity.OK:
		return f.PersonDoubt
	case (reason == WhyUnattributedUnreadable || reason == WhyTurnInDoubt) && !f.LastUnattributedActivity.OK:
		return f.UnattributedDoubt
	}
	return ""
}

// showDoubt puts the turn in doubt behind l's reason, if there is one, on l's
// detail, before what a command said there.
func (l *DecisionLine) showDoubt(f SessionFacts) {
	switch d := string(f.DoubtFor(l.Reason)); {
	case d == "":
	case l.Detail == "":
		l.Detail = d
	default:
		l.Detail = d + "; " + l.Detail
	}
}

// UnattributedUnknown is the reason word for a LastUnattributedActivity that
// isn't OK.
func (f SessionFacts) UnattributedUnknown() DecisionReason {
	if f.TurnInDoubt {
		return WhyTurnInDoubt
	}
	return WhyUnattributedUnreadable
}

// PromptOwner says whether something other than a person in the session owns
// a session's dialogs: a PermissionRequest hook among the plugin
// directories the session was dispatched with, which holds each request open
// until someone answers it elsewhere. The zero value is no owner.
type PromptOwner int

const (
	// PromptOwnerNone is a session whose recorded plugin directories install
	// no PermissionRequest hook.
	PromptOwnerNone PromptOwner = iota
	// PromptOwnerOther is a session whose recorded plugin directories install
	// a PermissionRequest hook.
	PromptOwnerOther
	// PromptOwnerUnreadable is a session whose launch record or plugin
	// directories couldn't be read, so whether a hook owns its prompts is
	// unknown.
	PromptOwnerUnreadable
)

// promptOwnerWould is the would-have action a decision line carries for a
// reason word about the prompt's owner: leave-alone for both, since a prompt
// with another owner, or one whose owner can't be read, is never acted on.
// Every other reason carries none, so lines from before stay as they were.
func promptOwnerWould(reason DecisionReason) Would {
	if reason == WhyPromptOwned || reason == WhyPromptOwnerUnreadable {
		return WouldLeaveAlone
	}
	return ""
}

// DecideInput is everything a decision reads. FirstSeen, Attempts, Wakes and
// InFlight come from the session's kept state: when the observer first
// classed the session as standing on this dialog, its attempt count, the
// times of its delivered wakes, and the start of an act still in flight (zero
// when none is). StateOK false means that state couldn't be read. HostActs
// are the times of the acts the host began, from the host's kept state;
// HostOK false means that couldn't be read. QuestionPending says a question
// tool is among the calls pending with a permission prompt. Now is the pass's
// clock. CanAct is true only on a host that is armed and has an acting
// function. PromptOwner is who owns the session's dialogs: a PermissionRequest
// hook with matcher `*` gets question and plan dialogs too, so every dialog
// class reads it.
type DecideInput struct {
	Class           Class
	PromptOwner     PromptOwner
	Facts           SessionFacts
	StateOK         bool
	FirstSeen       time.Time
	Attempts        int
	Wakes           []time.Time
	InFlight        time.Time
	HostOK          bool
	HostActs        []time.Time
	QuestionPending bool
	Now             time.Time
	CanAct          bool
	// AutoSince is when the session's mode last turned auto, set only where
	// a workspace mode command has final_say (ModeAnswer.AutoSince); zero
	// otherwise. The dialog wait counts from the later of it and FirstSeen.
	AutoSince time.Time
	// NeedsConnected says the session's workspace configures a needs read
	// (needs.go). Its rows then take the place of the held row: niwa's own
	// wait record no longer decides a dialog. Case is what the read and the
	// dialog's text gave, "" when the read wasn't made (a session that read
	// interactive, or a finishing wake whose dialog the stop ended).
	NeedsConnected bool
	Case           NeedsCase
	// PromptRefusal is the refusal of the pass's look at the dialog
	// (PromptLook.Refusal). It is "" for a finishing wake, whose dialog the
	// stop ended.
	PromptRefusal DecisionReason
}

// Decide runs the decision table in its order and returns the first row that
// applies. A dialog another owner holds is checked first, before any fact is
// read: it is never the observer's to move, whatever else holds.
func Decide(in DecideInput) (Decision, DecisionReason) {
	switch in.PromptOwner {
	case PromptOwnerOther:
		return DecisionLeave, WhyPromptOwned
	case PromptOwnerUnreadable:
		return DecisionCantTell, WhyPromptOwnerUnreadable
	}
	switch {
	case !in.Facts.Mode.OK:
		return DecisionCantTell, WhyModeUnreadable
	case !in.Facts.Wait.OK:
		return DecisionCantTell, WhyHoldUnreadable
	case !in.StateOK || !in.HostOK:
		return DecisionCantTell, WhyAttemptsUnreadable
	case !in.Facts.LastPersonActivity.OK:
		return DecisionCantTell, WhyActivityUnreadable
	case !in.Facts.LastUnattributedActivity.OK:
		return DecisionCantTell, in.Facts.UnattributedUnknown()
	case in.FirstSeen.IsZero():
		return DecisionCantTell, WhyAgeUnknown
	}
	if in.Facts.Mode.Value != ModeAuto {
		return DecisionLeave, WhyInteractive
	}
	if d, why, ok := NeedsRows(in.NeedsConnected, in.Case, in.Facts.Wait.Value && (in.Class == ClassQuestionDialog || in.QuestionPending)); ok {
		return d, why
	}
	// Before the rows that only wait, so a prompt the observer won't ever
	// move is known as one from the first pass on.
	if in.PromptRefusal != "" {
		return refusalDecision(in.PromptRefusal), in.PromptRefusal
	}
	if in.Attempts >= MaxAttempts {
		return DecisionLeave, WhyAttemptsUsed
	}
	wakes := within(in.Wakes, in.Now, DailyWindow)
	if !in.InFlight.IsZero() {
		wakes++
	}
	if wakes >= DailyWakes {
		return DecisionLeave, WhyDailyLimit
	}
	if within(in.HostActs, in.Now, HostWindow) >= HostActs {
		return DecisionLeave, WhyHostLimit
	}
	if at := in.Facts.LastPersonActivity.Value; !at.IsZero() && in.Now.Sub(at) < PersonWindow {
		return DecisionLeave, WhyPersonActive
	}
	if at := in.Facts.LastUnattributedActivity.Value; !at.IsZero() && in.Now.Sub(at) < PersonWindow {
		return DecisionLeave, WhyUnattributedActive
	}
	start := in.FirstSeen
	if in.AutoSince.After(start) {
		start = in.AutoSince
	}
	if in.Now.Sub(start) < DialogWait {
		return DecisionLeave, WhyTooSoon
	}
	if in.CanAct {
		return DecisionAct, WhyNobodyThere
	}
	return DecisionWouldAct, WhyNobodyThere
}

// within counts the times in ts less than window before now. A time after now
// counts, so a clock set back never frees a limit early.
func within(ts []time.Time, now time.Time, window time.Duration) int {
	n := 0
	for _, t := range ts {
		if now.Sub(t) < window {
			n++
		}
	}
	return n
}

// standingOnDialog reports whether a class is one the observer decides for.
func standingOnDialog(c Class) bool {
	return c == ClassPermissionPrompt || c == ClassQuestionDialog
}

// decisionWordRow is one decision word and what it means.
type decisionWordRow struct {
	decision Decision
	meaning  string
}

// decisionWords is every decision a line can carry. The guide prints it
// (RenderDecisionMarkdown), and TestDecisionTablesNameEveryConstant fails
// when a Decision constant is missing here.
var decisionWords = []decisionWordRow{
	{DecisionLeave, "the session is left as it is for the reason the line names"},
	{DecisionCantTell, "the session is left as it is because something couldn't be read, or an act didn't deliver a wake; the observer decides again on the next pass, and as a rule waits at least 10 minutes before it retries an act that was refused before it stopped or woke anything"},
	{DecisionAct, "the observer got the session moving through retask's stop, wake-in-place and decline path; the line carries retask's outcome, `delivered`"},
	{DecisionWouldAct, "the observer would have got the session moving, on a host where acting is off; with `orphaned`, it would have told an idle worker its question is its own again, and with a cause word it would have brought a stopped or stalled session back, neither of which it does yet on any host"},
}

// decisionReasonRow is one reason word, the decision it comes with, and what
// it means.
type decisionReasonRow struct {
	reason   DecisionReason
	decision Decision
	meaning  string
}

// decisionReasons is every reason word a decision line carries other than
// retask's own state words: the table's rows in the order Decide checks them,
// then the words the acting path writes. The guide prints it
// (RenderDecisionReasonMarkdown), and TestDecisionTablesNameEveryConstant
// fails when a DecisionReason constant is missing here.
var decisionReasons = []decisionReasonRow{
	{WhyPromptOwned, DecisionLeave, "the session stands on a permission prompt or question dialog, and a plugin directory it was dispatched with (`niwa dispatch --environment` `plugin_dirs`) installs a PermissionRequest hook, which owns the dialog and may be holding it open for a person elsewhere; the line carries `would: leave-alone`, and the observer never stops the session for it"},
	{WhyPromptOwnerUnreadable, DecisionCantTell, "the session stands on a permission prompt or question dialog, and its launch record or a plugin directory it was dispatched with couldn't be read, so whether a PermissionRequest hook owns the dialog is unknown; the line carries `would: leave-alone`, and the session is left as it is"},
	{WhyModeUnreadable, DecisionCantTell, "the session's mode couldn't be read, and no workspace `mode` command with `final_say` answered for it"},
	{WhyHoldUnreadable, DecisionCantTell, "whether the session holds a wait record couldn't be read; on an act's line, retask's hold check found the hold record unreadable, or, with a `needs` read configured, couldn't read the needs or the open calls it checks a held session's dialog against (retask's state word `hold-unreadable`)"},
	{WhyAttemptsUnreadable, DecisionCantTell, "the session's kept state (its dialog, first-seen time, attempt count and wakes, and what a stop's line needs) or the host's act history couldn't be read; the file is left as it is"},
	{WhyActivityUnreadable, DecisionCantTell, "when a person was last active in the session couldn't be read"},
	{WhyUnattributedUnreadable, DecisionCantTell, "the time of the session's last unattributed turn, a human-labelled turn niwa can give to neither a person nor a program, couldn't be read"},
	{WhyTurnInDoubt, DecisionCantTell, "the watcher owes the session a wake, and niwa can't tell whether a person was there, because the session's last unattributed turn came within two minutes of a prompt of niwa's, so the wake isn't sent"},
	{WhyAgeUnknown, DecisionCantTell, "the kept state holds no first-seen time for the dialog"},
	{WhyInteractive, DecisionLeave, "the session runs in interactive mode, or its launch record names no mode; with a workspace `mode` command that has `final_say`, the command answered `interactive` (the line names it, with the answer's basis and holder when it gave them and `mode_source: workspace`)"},
	{WhyHeld, DecisionLeave, "the session holds a wait record and stands on a question dialog, or on a permission prompt with a question among its pending calls; only where the workspace configures no `needs` read, whose rows below take this one's place, or on a finishing wake, which reads no case. On a stopped or stalled session's line it is any wait record the session holds"},
	{WhyNeedsUnreadable, DecisionCantTell, "the workspace configures a `needs` read and it couldn't be used: the command failed, ran past its time limit, or printed a document niwa can't read (an unknown `v`, an error object, a document for another session, a tag that isn't `[need <identity>]` for its own entry), or the dialog's pending calls couldn't be read; the line carries `case: unreadable`, and a failed read never reads as no needs"},
	{WhyBlockingNeed, DecisionLeave, "the workspace configures a `needs` read, and the dialog asks a need the read marks blocking: a blocking need's `[need <identity>]` tag is in the input of a pending question-tool call, or the session stands on a permission prompt while a blocking need of the permission-prompt kind is open; the line carries `case: blocking`"},
	{WhyQuestionOpen, DecisionLeave, "the session is listed at a permission prompt or a sandbox request, and it or one of its subagents has a question or a plan open (`AskUserQuestion`, `ExitPlanMode`), alone or beside other calls"},
	{WhyQuestionRecorded, DecisionLeave, "the session is listed at a permission prompt or a sandbox request, and its job state holds a `needsAsk` or a `block` record, which Claude Code writes for a question; `needs` alone doesn't count, since a plain prompt has it too"},
	{WhySandboxRequest, DecisionLeave, "the session waits on a sandbox request, whose records don't say what it is about"},
	{WhyJobStateUnreadable, DecisionCantTell, "the session is listed at a permission prompt, and its job state is missing or couldn't be read, so whether it holds a question is unknown"},
	{WhyOpenCallsUnreadable, DecisionCantTell, "the session is listed at a permission prompt, and which calls are open couldn't be told: its transcript or a subagent's is missing, too large or in a form niwa doesn't know, its job state doesn't say which subagents are at work (`inFlight`, `fan`), or it waits for a subagent niwa finds no open call of. A question dialog is left the same way, and also when no question is open but a subagent is at work or has a call open: the dialog may be about any of their calls"},
	{WhySubagentBesideCall, DecisionLeave, "the session is listed at a permission prompt, and a subagent's call is open beside another subagent's or beside one of the session's own: Claude Code's records don't change when one of two such prompts is answered, so niwa couldn't tell. The session's own call to the tool that starts a subagent isn't counted. At a question dialog only questions and plans count (`AskUserQuestion`, `ExitPlanMode`)"},
	{WhyNoOpenCall, DecisionLeave, "the session is listed at a permission prompt, and neither it nor a subagent has a call open"},
	{WhyStatusRecordUndecided, DecisionCantTell, "the session is listed at a permission prompt, and Claude Code's status record for its process is missing, couldn't be read, says something else or has no `statusUpdatedAt`. At a question dialog: the record is missing, couldn't be read, has no `statusUpdatedAt`, or doesn't say that the session waits on a question"},
	{WhyTerminalAttached, DecisionLeave, "a terminal is attached to the session, or niwa can't tell that none is: the status record doesn't say `unwatched: true`, or an act's last look before the stop found a `claude attach` process or couldn't search for one"},
	{WhyAttemptsUsed, DecisionLeave, "the session's attempt count has reached 3; on a stopped or stalled session's line that is the count of bring-backs for the same cause whose wake was sent, or may have been, since a turn last ended normally"},
	{WhyDailyLimit, DecisionLeave, "the observer sent the session 6 wakes in the last 24 hours, one sent and not confirmed and an act still in flight each counting as one, whatever its attempt count reset to"},
	{WhyHostLimit, DecisionLeave, "the host began 12 acts in the last hour, across every session; an act refused before it stopped or woke anything isn't counted, unless a dialog's act was refused for `mode-changed` or `case-changed`"},
	{WhyPersonActive, DecisionLeave, "a person was active in the session within the last 30 minutes"},
	{WhyUnattributedActive, DecisionLeave, "the session had an unattributed turn within the last 30 minutes: a human-labelled turn niwa can give to neither a person nor a program, or an entry that may be a person's and that niwa can't count, at the latest time it may have been written, so it is left alone as a person's would be"},
	{WhyTooSoon, DecisionLeave, "the dialog has stood less than 10 minutes since the pass that first saw it (a permission prompt that follows another is a dialog of its own, and one niwa can't tell from the last starts the time again), or, where a workspace `mode` command has `final_say`, since the session last turned auto (the answer's `since`, or niwa's own record's time when niwa's record decides), whichever is later. On a stopped session's line, its process died and this is the first pass in a row that finds it dead: the runner may be about to start it again itself"},
	{WhyNobodyThere, DecisionWouldAct, "nothing above applies: `act` where acting is on, `would-act` where it's off and the workspace configures no command the watcher would ask first; where it configures one, the line is `leave` with `mode-not-asked` instead"},
	{WhyOutcomeLost, DecisionCantTell, "the observer restarted during an act, so the act's outcome is lost, and no wake is owed for it: the session was running again, or stopped after a turn that began since and ended by itself, or nothing shows that the act stopped it, which leaves a mark; no attempt is counted"},
	{WhyWakeStale, DecisionCantTell, "a pending wake was cleared without a wake: the session is no longer stopped on the turn the stop recorded, its instance is gone, or the wake is 24 hours old"},
	{WhyStoppedOnPurpose, DecisionLeave, "somebody stopped the session with `niwa stop`, and nobody has taken it up again since with a turn typed in it, an answer to a permission prompt, `niwa retask` or `niwa resume`; it is neither stopped nor woken, and a wake it was owed is dropped"},
	{WhyReleaseUnknown, DecisionCantTell, "somebody stopped the session with `niwa stop`, and niwa can't tell whether anybody has taken it up again since: something after the stop doesn't say who sent it, or the session's transcript or ledger couldn't be read or doesn't reach back to the stop; it is neither stopped nor woken, and a wake it was owed is dropped"},
	{WhyStopNoteUnreadable, DecisionCantTell, "the session's stop note is there and couldn't be read, so whether `niwa stop` stopped it is unknown; it is neither stopped nor woken, and a wake it was owed is dropped"},
	{WhyDisarmed, DecisionLeave, "the observer turned acting off on this host itself; the line names the condition that failed: one of the summary's four accuracy conditions, or `" + ConditionLedgerMissing + "` when a delivered wake found no observe entry in the delivery ledger or the ledger couldn't be read; acting stays off until the marker is removed. On a session's line it is an act that acting being turned off (by the observer or by `niwa observe disarm`) refused before it stopped or woke the session"},
	{WhyNoAuthority, DecisionCantTell, "niwa's authority check (`niwa authority check`, asked about the point `observe-unstick`) refused the act, before its stop or before its wake: the session isn't its instance's dispatched session with a usable authority record, or its level gives that point to its dispatcher or a person rather than to the session itself. The watcher is neither, so it leaves the session to whoever decides for it, counts no attempt, and tries again no sooner than 10 minutes later, since authority can change in place. An act refused after its own stop leaves the session owed a wake, which the next pass decides about"},
	{WhyAuthorityUnreadable, DecisionCantTell, "niwa's authority check couldn't answer for the session (its mapping or the authority policy couldn't be read), so the act was refused, before its stop or before its wake; an act refused after its own stop leaves the session owed a wake"},
	{WhyTranscriptUndecided, DecisionCantTell, "the session is recorded at a permission prompt from Claude Code's status record alone (`status-record-permission`), while its transcript grew with no call pending or couldn't be read; the table isn't run, the session's kept state is left as it is, and the observer decides again once the transcript settles the prompt"},
	{WhyWorkspaceHeld, DecisionLeave, "a command the workspace configures under `[session.answers]` held the session: `mode` (without `final_say`) answered `interactive`, `leave-standing` answered `leave`, or a reason it gave hasn't gone; the line names the question, the command and the reason. Under `final_say` a `mode` command's `interactive` reads `interactive`, since its answer is the session's mode"},
	{WhyModeNotAsked, DecisionLeave, "nothing niwa reads keeps the session where it is, and the workspace configures a command under `[session.answers]` that the watcher asks before it moves one: any of `mode`, `leave_standing`, `reason_gone` and `needs` for a dialog, `mode` alone for an owed wake. Acting is off, so no command was started and none of its secrets looked up. What it would have answered isn't known, so the line doesn't say `would-act`. A stopped or stalled session's line would carry it for `mode`, whether or not acting is on, since nothing brings one back yet; no such line carries it yet"},
	{WhyAnswerFailed, DecisionCantTell, "a workspace answering command exited non-zero or couldn't be started; the session is left as it is, and the line names the question and the command, and quotes the last line it wrote to stderr"},
	{WhyAnswerTimeout, DecisionCantTell, "a workspace answering command ran past its time limit and was killed with its process group, or the time left in the pass or act couldn't fit it (detail `pass budget spent`); the session is left as it is, and a skipped ask goes first on the next pass"},
	{WhyAnswerUndecided, DecisionCantTell, "a workspace answering command answered `undecided`; the session is left as it is"},
	{WhyAnswerUnreadable, DecisionCantTell, "a workspace answering command's answer couldn't be read: not one JSON object, over 64 KiB, an answer word the question doesn't take, a `session_id`, `call_id` or `question` that doesn't echo the request, a `leave` with no reason, or, from a `mode` command with `final_say`, an `auto` with no valid `since`"},
	{WhyModeChanged, DecisionCantTell, "an act's re-check asked the workspace's `mode` command (with `final_say`) again and its answer says the session turned auto later than the pass that decided the act read: the mode changed between the decision and the act, so the act is refused before the stop or the wake, and the next pass decides again. An act that only finishes a wake the session was already owed is tried again no sooner than 10 minutes later instead"},
	{WhyCaseChanged, DecisionCantTell, "an act's re-check read the workspace's `needs` read and the dialog's pending calls again, and the dialog's case is no longer the one the pass that decided the act saw: the act is refused before the stop or the wake and the next pass decides again"},
	{WhyDialogChanged, DecisionLeave, "an act's last look before the stop found the session on another dialog than the one the pass decided on, or on none: another prompt, another question, or one become the other"},
	{WhyWaitWordUnknown, DecisionCantTell, "an act's last look before the stop found the session waiting on something the listing names with a word niwa doesn't know"},
	{WhyAnswersConfigUnreadable, DecisionCantTell, "the workspace's `.niwa/workspace.toml` exists but couldn't be read or parsed, so its `[session.answers]` couldn't be; no command starts"},
	{WhyLineageUnreadable, DecisionCantTell, "an idle worker's dispatch lineage couldn't be read, so its parent couldn't be named"},
	{WhyParentUnknown, DecisionLeave, "an idle worker's lineage names no parent niwa can check: no parent link, a link whose source isn't `observed` or `keyed`, a `keyed` link with a `mapped_session_id`, or a parent that isn't a Claude session; written only when it ends a line before it"},
	{WhyParentLive, DecisionLeave, "an idle worker's parent still has its job entry; written only when it ends a line before it"},
	{WhyParentCantTell, DecisionCantTell, "an idle worker's parent's job entry, or the jobs directory, couldn't be read"},
	{WhyParentGoneWaiting, DecisionLeave, "an idle worker's parent has had no job entry for less than 10 minutes; the line names the parent"},
	{WhyQuestionOwnerUnconfigured, DecisionLeave, "an idle worker's parent is gone, but its workspace configures no `[session.answers.question_owner]` command, so niwa holds no record of a question and leaves the worker alone"},
	{WhyNoOpenQuestion, DecisionLeave, "an idle worker's parent is gone, and the workspace's `question-owner` command answered `none`: the worker has no open question waiting on a session"},
	{WhyOwnerLive, DecisionLeave, "an idle worker's parent is gone, and the workspace's `question-owner` command answered `owned`: a session after the parent, such as a successor, owns its questions now; the line names the owners"},
	{WhyAncestorLive, DecisionLeave, "the workspace's `question-owner` command answered `orphaned`, but a session above the parent in niwa's lineage still has its job entry; the line names it"},
	{WhyAncestorCantTell, DecisionCantTell, "the workspace's `question-owner` command answered `orphaned`, but a session above the parent couldn't be read or isn't a Claude session, or the walk up niwa's lineage couldn't finish (`walk`); the line names it"},
	{WhyOrphaned, DecisionWouldAct, "an idle worker's parent has had no job entry for 10 minutes, the workspace's `question-owner` command answered `orphaned`, and no session above the parent is left; the line names the parent, the message (`" + MessageOrphanReturn + "`) and the questions. Nothing is sent: the observer records what it would tell the worker"},
	{WhyStateUnreadable, DecisionCantTell, "an idle worker's kept state couldn't be read; written once per observer run, and the file is left as it is"},
	{WhyOverUnreadable, DecisionCantTell, "whether a stopped or stalled session's unit is marked over couldn't be read: its mark, the ledger beside it, its `.niwa` directory or the instance's creation time couldn't be"},
	{WhyOver, DecisionLeave, "a stopped or stalled session's unit is marked over, so its work is done and the removal pass takes it from there"},
	{WhyRetaskStopped, DecisionLeave, "a `niwa retask` stopped the session to wake it, and no turn is known to have come since; the command has already said the wake didn't go through, and whoever ran it decides what's next"},
	{WhyStopNotRuledOut, DecisionCantTell, "the session has no live process, and the runner's record of the stop doesn't rule out that somebody made it; the line's `settle` is the runner's word for how the job ended, or for an earlier end niwa couldn't rule out"},
	{WhyHandover, DecisionLeave, "the stop handed the session's work to a successor; no line carries it yet"},
	{WhyContextFull, DecisionLeave, "the session ran out of context, which a wake can't fix; no line carries it yet"},
	{WhyStalledOnPerson, DecisionLeave, "the session ended a turn on an error while a person's answer was owed to it: it has an open question or a block record, or it was last seen on a dialog or waiting on an answer"},
	{WhyWaitingOnPerson, DecisionLeave, "the session was retired, died or was stopped by a host restart while a person's answer was owed to it in the same way, and its last turn didn't end on an error"},
	{WhyNeedsPerson, DecisionLeave, "the session's last request failed in a way only a person can fix: a failed sign-in (`authentication_failed`), or a request that was refused (`invalid_request`)"},
	{WhyResetUnknown, DecisionCantTell, "the session hit a usage limit, and its error line gives no reset time niwa can use: none, one no later than the error, or one more than 8 days after the error or after the pass"},
	{WhyCauseUnknown, DecisionCantTell, "niwa can't tell what stopped the session, how its last turn ended, or whether a person's answer is owed to it; also a session the listing holds more than one row for, such as a stopped one that is open in another program too, since niwa can't tell whether it runs"},
	{WhyWakeOwned, DecisionLeave, "the wake pass has a wake of its own waiting for the session: one it has claimed, one held for the quiet time after a person's turn, or after an entry that may be a person's and that niwa can't count, or one held for a process or a terminal that is gone now. Each stops counting once the wake's record has said the same for 60 minutes; a record niwa can't read, or one with a word it doesn't know, counts for as long as it's there"},
	{WhyGaveUp, DecisionLeave, "3 tries in a row to bring the session back ended without a delivered wake"},
	{WhyRetryWait, DecisionLeave, "a try to bring the session back ended without a delivered wake less than 30 minutes ago"},
	{WhyBeforeReset, DecisionLeave, "the session hit a usage limit, and the pass is earlier than 2 minutes after its reset time (the line's `resets`)"},
	{WhyBackingOff, DecisionLeave, "the session's request failed on a server error, and its wait since it was first seen isn't over: 5 minutes with no attempt counted, 15 with one, 45 with two"},
	{WhyNoWork, DecisionLeave, "the session stopped while idle, and nothing is queued for it"},
	{WhyQueueUnreadable, DecisionCantTell, "the session stopped while idle, and whether anything is queued for it couldn't be read, or its job record doesn't say"},
	{WhyHolderUnreadable, DecisionCantTell, "nothing above applies, and whether another program has the session open or is driving it couldn't be read; niwa has no way to read that yet, so every session that gets this far ends here"},
	{WhyHeldElsewhere, DecisionLeave, "nothing above applies, and another program has the session open or is driving it; no line carries it yet"},
	{WhyUsageLimit, DecisionWouldAct, "a session stopped or stalled on a usage limit whose reset time has passed would be brought back; no line carries it as a reason yet"},
	{WhyRequestFailed, DecisionWouldAct, "a session stopped or stalled on a server error would be brought back; no line carries it yet"},
	{WhyHostRestarted, DecisionWouldAct, "a session that was working when its host restarted would be brought back; no line carries it yet"},
	{WhyIdleRetired, DecisionWouldAct, "a session that stopped while idle and has work queued for it would be brought back; no line carries it yet"},
	{WhyProcessDied, DecisionWouldAct, "a session whose process died would be brought back; no line carries it yet"},
	{WhyWorkInFlight, DecisionLeave, "a live stalled session still has work of its own running, which a stop would end; no line carries it yet"},
	{WhyInFlightUnreadable, DecisionCantTell, "whether a live stalled session still has work of its own running couldn't be read; no line carries it yet"},
	{WhyCauseChanged, DecisionLeave, "right before a session was to be brought back, its cause was no longer the one decided on; no line carries it yet"},
}
