package observe

// The reasons a reading gives. Every reading carries one, and a can't tell
// reading's reason names the source that fell short, so a person reading the
// record can see why. reasonTable below says what each means; the guide
// prints it (RenderReasonTable).
const (
	ReasonListingUnreadable         = "listing-unreadable"
	ReasonDuplicateRows             = "duplicate-rows"
	ReasonUnusableField             = "unusable-field"
	ReasonRemovalGone               = "removal-gone"
	ReasonInstanceGone              = "instance-gone"
	ReasonNoRowLive                 = "no-row-live"
	ReasonLivenessUnreadable        = "liveness-unreadable"
	ReasonBusyLivePID               = "busy-live-pid"
	ReasonWaitingPermission         = "waiting-permission"
	ReasonPromptCallRunning         = "prompt-call-running"
	ReasonNoEarlierSize             = "no-earlier-transcript-size"
	ReasonListingTranscriptDisagree = "listing-transcript-disagree"
	ReasonRecordPermission          = "status-record-permission"
	ReasonWaitingQuestion           = "waiting-question"
	ReasonUnknownWaitingFor         = "unknown-waiting-for"
	ReasonIdleAsked                 = "idle-asked"
	ReasonIdleNotAsked              = "idle-not-asked"
	ReasonIdleRateLimitLine         = "idle-rate-limit-line"
	ReasonIdleRequestErrorLine      = "idle-request-error-line"
	ReasonIdleWaitingFor            = "idle-waiting-for"
	ReasonNoJobEntry                = "no-job-entry"
	ReasonJobStateUnreadable        = "job-state-unreadable"
	ReasonUnknownStatus             = "unknown-status"
	ReasonTreeBusy                  = "tree-busy"
	ReasonTreeUnreadable            = "tree-unreadable"
	ReasonStatusNoPID               = "status-no-pid"
	ReasonPIDLive                   = "pid-live"
	ReasonProcessUnreadable         = "process-unreadable"
	ReasonDaemonLogUnreadable       = "daemon-log-unreadable"
	ReasonDaemonRunning             = "daemon-running"
	ReasonDaemonRetiring            = "daemon-retiring"
	ReasonUnknownSettle             = "unknown-settle"
	ReasonSettledCrashed            = "settled-crashed"
	ReasonStoppedByReboot           = "stopped-by-reboot"
	ReasonWorkingNoProcess          = "working-no-process"
	ReasonRunnerRelaunched          = "runner-relaunched"
	ReasonPIDGone                   = "pid-gone"
	ReasonRateLimitLine             = "rate-limit-line"
	ReasonRequestErrorLine          = "request-error-line"
	ReasonUnknownErrorLine          = "unknown-error-line"
	ReasonRetiredThenDone           = "retired-then-done"
	ReasonDoneQuietTree             = "done-quiet-tree"
	ReasonNoCleanTurnEnd            = "no-clean-turn-end"
	ReasonTranscriptUnreadable      = "transcript-unreadable"
	ReasonStoppedKilled             = "stopped-killed"
	ReasonNoLiveProcess             = "no-live-process"
)

// reasonRow is one reason, the class it gives and what it means.
type reasonRow struct {
	reason  string
	class   Class
	meaning string
}

// reasonTable is every reason Classify gives, in the order it checks them.
// TestEveryReasonIsReached fails when Classify gives a reason missing here,
// or never gives one listed here.
var reasonTable = []reasonRow{
	{ReasonListingUnreadable, ClassCantTell, "the listing couldn't be read or decoded this pass, so no session is classified from it"},
	{ReasonDuplicateRows, ClassCantTell, "the listing holds more than one row for the session"},
	{ReasonUnusableField, ClassCantTell, "the row carried a value too long or odd to be one the watcher knows"},
	{ReasonRemovalGone, ClassGone, "no row, removal's verdict is gone (no job entry and nothing rooted in the instance), and the tree is quiet"},
	{ReasonInstanceGone, ClassGone, "no row, removal's verdict is gone, and the process listing couldn't be read but the instance directory no longer exists, so no process can be working in it"},
	{ReasonNoRowLive, ClassCantTell, "no row, but removal finds the session live: the sources disagree"},
	{ReasonLivenessUnreadable, ClassCantTell, "no row, and removal reached no verdict on the session"},
	{ReasonRunnerRelaunched, ClassProcessDied, "a live row whose transcript gained, since the last recorded pass, the runner's note that it restarted the session after its process exited unexpectedly: the stop in between was a process that died"},
	{ReasonBusyLivePID, ClassWorking, "a live process the runner reports busy"},
	{ReasonWaitingPermission, ClassPermissionPrompt, "a live process waiting on a sandbox request, or on a permission prompt whose transcript hasn't grown since the last recorded pass"},
	{ReasonPromptCallRunning, ClassWorking, "a live process the listing shows at a permission prompt whose transcript grew since the last recorded pass and holds a tool call with no result yet: it is running that call"},
	{ReasonRecordPermission, ClassPermissionPrompt, "a live process at a permission prompt the transcript can't decide (no earlier transcript size, a transcript that disagrees with the listing, or one that can't be read), whose Claude Code status record (sessions/<pid>.json) names the session and reads waiting on a permission prompt"},
	{ReasonNoEarlierSize, ClassCantTell, "a live process at a permission prompt on the observer's first pass over it, with no earlier transcript size to compare with, and a status record that doesn't read waiting on a permission prompt"},
	{ReasonListingTranscriptDisagree, ClassCantTell, "a live process at a permission prompt whose transcript grew since the last recorded pass but holds no tool call waiting on a result, so the listing and the transcript disagree, and a status record that doesn't read waiting on a permission prompt"},
	{ReasonWaitingQuestion, ClassQuestionDialog, "a live process waiting on input, an open dialog or a goal proposal"},
	{ReasonUnknownWaitingFor, ClassCantTell, "a waiting row whose waitingFor is missing or a value the watcher doesn't know"},
	{ReasonIdleRateLimitLine, ClassUsageLimit, "a live idle process whose transcript's last turn is the runner's usage-limit error line: the session is still there, stalled on the limit"},
	{ReasonIdleRequestErrorLine, ClassFailedRequest, "a live idle process whose transcript's last turn is the runner's error line for a failed request: the session is still there, stalled on the error"},
	{ReasonIdleAsked, ClassTurnEndedAsked, "a live idle process whose job state holds a question open (needsAsk)"},
	{ReasonIdleNotAsked, ClassTurnEndedIdle, "a live idle process whose job state holds no question"},
	{ReasonIdleWaitingFor, ClassCantTell, "an idle row that also says what it waits for: the sources disagree"},
	{ReasonNoJobEntry, ClassCantTell, "a live idle row with no job entry: the sources disagree"},
	{ReasonJobStateUnreadable, ClassCantTell, "a live idle row whose job state couldn't be read"},
	{ReasonUnknownStatus, ClassCantTell, "a live row whose status is a value the watcher doesn't know"},
	{ReasonTreeBusy, ClassCantTell, "no live process for the session, but a live process still works in its instance"},
	{ReasonTreeUnreadable, ClassCantTell, "no live process for the session, and the process listing couldn't be read"},
	{ReasonStatusNoPID, ClassCantTell, "a row with a status but no pid: the sources disagree"},
	{ReasonPIDLive, ClassCantTell, "a row with a pid but no status whose pid is still a live process: the sources disagree"},
	{ReasonProcessUnreadable, ClassCantTell, "a row with a pid but no status, and whether the pid lives couldn't be read"},
	{ReasonDaemonLogUnreadable, ClassCantTell, "the daemon log exists but couldn't be read"},
	{ReasonWorkingNoProcess, ClassProcessDied, "the row is working with no pid and no status, the tree is quiet, the daemon log last claimed the job with no settle after, and the watcher saw the session live since its last settle: its process died mid-run, which the runner never settles"},
	{ReasonStoppedByReboot, ClassProcessDied, "no live process and a quiet tree, the daemon log last claimed the job before the machine last started with no settle after, and the record's last line on the session from before that start shows it live: the reboot stopped it"},
	{ReasonDaemonRunning, ClassCantTell, "the daemon log last claimed the job with no settle after, so it still counts it running: the sources disagree"},
	{ReasonDaemonRetiring, ClassCantTell, "the daemon log retired the job and hasn't settled it since"},
	{ReasonUnknownSettle, ClassCantTell, "the daemon log settled the job with a reason the watcher doesn't know"},
	{ReasonSettledCrashed, ClassProcessDied, "the daemon log settled the job crashed"},
	{ReasonPIDGone, ClassProcessDied, "the row's pid is in no process of the pass's listing"},
	{ReasonRateLimitLine, ClassUsageLimit, "no live process, and the transcript's last turn is the runner's usage-limit error line"},
	{ReasonRequestErrorLine, ClassFailedRequest, "no live process, and the transcript's last turn is the runner's error line for a failed request"},
	{ReasonUnknownErrorLine, ClassCantTell, "the transcript's last turn is a runner error of a kind the watcher doesn't know"},
	{ReasonTranscriptUnreadable, ClassCantTell, "the transcript couldn't be read: for a session with no live process, whether it ends on an error line is unknown; for one at a permission prompt whose status record doesn't read waiting on a permission prompt, whether it grew or holds a pending tool call is"},
	{ReasonRetiredThenDone, ClassRetired, "the daemon log retired the job, then settled it done"},
	{ReasonDoneQuietTree, ClassFinished, "the row is done and the transcript's last turn ended cleanly"},
	{ReasonNoCleanTurnEnd, ClassCantTell, "the row is done, but the transcript's last turn didn't end cleanly"},
	{ReasonStoppedKilled, ClassStoppedOnPurpose, "the row is stopped and the daemon log settled the job killed"},
	{ReasonNoLiveProcess, ClassCantTell, "no live process, and nothing above settles which stop it was"},
}
