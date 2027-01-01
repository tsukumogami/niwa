package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retaskInterruptFlag is the flag that lets retask stop a worker mid-turn.
const retaskInterruptFlag = "interrupt"

// retaskJSONFlag is the flag that makes retask print a document on standard
// output instead of its human lines.
const retaskJSONFlag = "json"

func init() {
	retaskCmd.Flags().Bool(retaskInterruptFlag, false, "stop a worker that is in the middle of a turn and wake it in place, instead of refusing it as busy")
	retaskCmd.Flags().Bool(retaskJSONFlag, false, "print a niwa.retask/v1 document, or a niwa.refusal/v1 document on a refusal")
	retaskCmd.SetFlagErrorFunc(documentingFlagError(verbRetask, retaskJSONFlag))
	rootCmd.AddCommand(retaskCmd)
}

var retaskCmd = &cobra.Command{
	Use:   "retask [--interrupt] [--json] <target> <prompt>",
	Short: "Hand a dispatched worker its next task, or a review a follow-up, in the same session",
	Long: `Hand a worker niwa dispatch launched its next task, in the same session:
same session id, same job entry, same short id, and the context of its
earlier work.

The target names the worker by its instance name, its full instance path, its
session id, its session name, its short id or its dispatch id, matched exactly
and never by prefix. Pass a prompt that begins with a dash after "--".

Retask owns a worker whose instance is there and whose job entry Claude Code
still lists, whether it is live and idle or stopped. A stopped worker is woken
in place, with no stop: one niwa stop or an earlier retask left stopped, and
one that stopped with a question it asked in its last turn, which the prompt
then answers (--json reports open_ask, never the question). So is one whose job
state reads failed, as a crash of the host leaves it, when Claude Code's records
of its processes show none still running the session; retask refuses it when it
can't tell. So, after the same look, is one whose turn is over (done, idle,
nothing queued, no question to a person open) and that has no process, when its
job state still counts in-process helpers and nothing else but self-wakes: the
helpers went with the process. Any other kind of task left over still reads as busy, since a
background shell can outlive the session.

Retask writes a stop note under .niwa-launch/stop-notes/ naming the tool calls
left unanswered, stops a live worker, waits until Claude Code shows the stop settled (the
listing shows no process and the job state reads done or stopped), and wakes
the session with
"claude --bg --resume <session id> -- <prompt>" from the instance, with no
other argument, so Claude Code re-applies the options it saved with the job.
The wake's environment carries ANTHROPIC_MODEL set to the saved --model, which
a copy Claude Code might start takes its model from; a session saved with no
--model is woken without the caller's own ANTHROPIC_MODEL, and one whose saved
--model can't be carried is refused as options-drift before any stop. A worker
that has a stop note from an earlier retask or from niwa stop, and that reads
busy with no process, is woken like a stopped one.
It then checks from Claude Code's listing that the same session is running,
removes a copy the wake started instead, checks the options Claude Code saved
for the woken session against the launch record again, and writes nothing:
the session mapping, the launch record and the short id stay as they were. A
wake whose saved options differ afterwards is stopped and refused. The check,
before the stop and after the wake, compares the permission mode, the
settings document and the plugin directories, and refuses a flag niwa never
launches a worker with. It doesn't compare --model or --name: a session
whose saved model or name changed after launch is woken with the saved ones.

The wake runs on the saved --model, and Claude Code doesn't always save a
switch made while the session ran, so a worker can come back on another
model than the one it last ran on. Retask never refuses for that and can't
change it: it names both models, on a "model:" line or in the --json
document's models object, also when it can't tell whether the two are the
same. No such report means niwa can tell no difference, not that the two are
the same: a short name such as opus counts as any version in its family, a
suffix such as [1m] is ignored, and nothing is said when the worker has no
saved --model or the end of its transcript names none.

A worker waiting on a person isn't refused. One blocked on a permission
prompt, with an AskUserQuestion or ExitPlanMode call still open, or whose job
state or listing reads as waiting, is stopped without --interrupt, settled and
woken like any other. Retask never approves, denies or answers a call: nothing
it does lets a call run, and Claude Code records each call still open as
interrupted when the session resumes, so the worst a retask does is cancel one.

Once the stop settles, retask reads the transcript again and puts a fixed
block ahead of your prompt. It names each call that was open, under one of two
headings. "Declined while waiting for approval (not run)" is a call that was
waiting on a person and never ran. "Cut while running (may have partly run;
check the state before any repeat)" is a call that was running when the stop
landed, or one retask can't show was waiting. The block says the calls were
declined and not answered, tells the worker not to run them again as written,
and fences each call's input as data copied from the transcript. Your prompt
follows the block unchanged; with nothing declined, the worker's task is your
prompt byte for byte. The block takes up to 4096 bytes of the one argument the
task travels in, so a prompt can be that much shorter. The result says how
many calls were declined, by tool and label and never by input.

The task opens with one line saying the turn resumes the session to deliver a
new message, not a fresh start, ahead of the block; your prompt stays the
exact end of the task, so the session gets it as an ordinary user message. A
Claude worker's authority block goes ahead of everything only when the
session's context doesn't already hold the same block since its last
compaction.

What retask can't read costs names, not the wake. A transcript that can't be
read after the stop gets the worker woken with a line in the block saying calls
it declined may not be named, a stop note that can't be read only drops one
reason to label a call waiting, and retask no longer reads koto questions.

A worker that truly can't move until a person answers says so itself: run
inside the session, "niwa wait set --reason <text>" records a hold, and retask
refuses that worker with held-for-person, before any stop and again after a
stop settles (leaving it stopped), quoting the reason, how long ago it was set,
and both ways to lift it: "niwa wait clear" from the session, or
"niwa wait clear --session <id>" from a terminal outside any session. A hold record that
can't be read refuses the same way. A worker that other live sessions were
dispatched by can't hold. niwa stop and niwa resume keep a hold; reap and
destroy remove it with the session.

A worker whose job entry or instance is gone is niwa resume's: retask refuses
it and names niwa resume. Retask also refuses, before it stops anything, a
worker that is in the middle of a turn (it doesn't queue the task), a Claude
Code build older than 2.1.314, saved options that
differ from the launch record, a current permission policy that doesn't let the
worker go on in its recorded mode, another session rooted in the instance, and
another command or program acting on the instance. Every refusal names one
stable state word.
A worker refused as busy may have no process at all; the refusal then says so
and names what wakes it: niwa stop, then niwa retask. Before it wakes a worker
that reads busy with no process, retask looks for a running process of the
session, and refuses with state-unknown when it finds one or can't tell.

A worker that another program has open is refused as open-elsewhere:
Claude Code would answer the wake by starting a copy beside it. Close the
session in that program, then retask again. When retask had already stopped
the worker's job before it saw this, the refusal says so.

A worker is refused as held-by-program, before anything is stopped, while a
program that hosts Claude Code holds its session or its instance. The program
ends its hold, or a person does with niwa hold end. No flag waives it,
--interrupt included.

--interrupt is for a worker whose turn is stuck, a tool call that never
returns for example: retask stops the turn instead of refusing the worker as
busy, then settles, wakes and checks it exactly as it does an idle worker.
It refuses a worker that reads busy with no process, whose turn it can't stop,
unless a plain niwa retask would wake that worker.
Whatever the stopped turn was doing is cut off; the stop note names the call
it cut, so the next retask wakes the worker.

A prompt that begins with /compact or /clear is refused: a woken session takes
it as its task, not as a command on its own conversation. To compact a worker,
stop it, run claude -p --resume <session id> --model <its model> "/compact"
from its instance, then wake it with niwa retask. A refusal after the wake quotes, as data, what
Claude Code printed on standard error, which is where it says why it started a
copy.

The target can also name a review niwa watch staged, by its handle, its
session id or its short id: retask then sends the review session your prompt
as its next turn, a follow-up, byte for byte. A follow-up runs under the
containment a review's continuation runs under: it checks the review's launch
options and instance settings against the digests its staged record holds, and
re-applies the review's settings. The only change to the staged record is its
settings digest, when that re-apply rewrote .claude/settings.json, so the
review's draft, drafted commit and dispatched head stay as they were. It
refuses, sending nothing and leaving the review as it was, a review instance
another command or program holds (review-locked), a review in the middle of a turn
(review-working), a record with no session id (no-session-id) or no launch
options digest (invalid-record, until a niwa watch pass records one), saved
options that changed (options-drift) and instance settings that changed
(settings-drift). --interrupt is refused for a review.

--json prints one niwa.retask/v1 document on a delivered retask and one
niwa.refusal/v1 document on a refusal, whose reason is the state word.
Standard error and the exit code are the same with or without it.

The prompt appears in the process table and in Claude Code's transcripts, so
it must not carry secrets. A declined call's input rides the same argument, up
to 512 bytes of it per call, so the block can carry what the call held.`,
	Args: usageRefusingArgs(verbRetask, retaskJSONFlag, cobra.ExactArgs(2)),
	RunE: runRetask,
}

// usageRefusingArgs is check, cobra's argument check for verb. Under the
// command's --json flag (jsonFlag) a wrong count also prints a usage refusal
// document naming the target, the first argument, when there is one; the
// error it returns is cobra's own either way, so standard error and the exit
// code are what they are without the flag.
func usageRefusingArgs(verb, jsonFlag string, check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		err := check(cmd, args)
		if err == nil {
			return nil
		}
		jsonOut, _ := cmd.Flags().GetBool(jsonFlag)
		request := map[string]string{}
		if len(args) > 0 {
			request["target"] = args[0]
		}
		_ = emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verb, request, &commandLineError{err: err})
		return err
	}
}

// commandLineError gives a command-line error, a wrong argument count or a
// prompt the command refuses, the usage reason in a niwa.refusal/v1 document.
// It is only handed to emitRefusalIfJSON: the command returns the error it
// holds, so the text and exit code stay that error's. It has no Unwrap, so
// the document doesn't read a held refusal's empty state word as failed.
type commandLineError struct{ err error }

func (e *commandLineError) Error() string { return e.err.Error() }

// RefusalReason is the usage word.
func (e *commandLineError) RefusalReason() string { return clidoc.ReasonUsage }

// retaskDoc is the niwa.retask/v1 document. StoppedFirst is true when retask
// stopped a live worker before it woke the session. OpenAsk is true when the
// worker's job state carried a question it had put in prose (needsAsk), which
// the follow-up then answered; the question's text is never carried. Declined
// lists the calls the stop declined, by tool and label and never by input, and
// NamesLost says the transcript couldn't be read, so calls it doesn't list may
// have been declined too. Both are left out when there is nothing to report.
// Models names the model the worker was woken on and the one its session last
// ran on, and is left out when niwa can tell no difference between them.
type retaskDoc struct {
	Schema       string            `json:"schema"`
	Session      clidoc.Session    `json:"session"`
	StoppedFirst bool              `json:"stopped_first"`
	OpenAsk      bool              `json:"open_ask"`
	Declined     []declinedSummary `json:"declined,omitempty"`
	NamesLost    bool              `json:"names_lost,omitempty"`
	Models       *modelDifference  `json:"models,omitempty"`
}

// retaskSessionIdentity is the session object of a niwa.retask/v1 document:
// the worker's identity from its launch record (its mapping when there is
// none), each field cleaned and format-checked as stop's are, and left out
// when unknown.
func retaskSessionIdentity(v workerView) clidoc.Session {
	c := sessionlist.Candidate{
		SessionID:     v.SessionID,
		ShortID:       v.ShortID,
		InstanceName:  filepath.Base(v.InstancePath),
		InstancePath:  v.InstancePath,
		WorkspaceRoot: v.Root,
	}
	switch {
	case v.Record != nil:
		c.DispatchID = v.Record.DispatchID
		c.SessionName = v.Record.SessionName
		c.InstanceName = v.Record.InstanceName
		c.Agent = v.Record.Agent
	case v.Mapping != nil:
		c.DispatchID = v.Mapping.DispatchID
		c.SessionName = v.Mapping.SessionName
		c.InstanceName = v.Mapping.InstanceName
		c.Agent = v.Mapping.Agent
	}
	return sessionlist.Identity(c)
}

// The state words. Every retask refusal carries exactly one, right after the
// target ("niwa: error: cannot retask "<target>": <word>: ..."), and the
// words are a stable contract: scripts and the guide read them, so one is
// never renamed or dropped, and retaskStateWords lists exactly these.
//
// Two refusals carry a word from outside this list, in retask's text and
// resume's alike. A recorded launch environment whose directories no longer
// pass dispatch's checks gives dispatch's own environment-unusable
// (clidoc.ReasonEnvironmentUnusable, checkRecordedEnvironmentDirs), and a
// session a program holds gives the held-by-program every command refuses a
// hold with (clidoc.ReasonHeldByProgram, refuseHeldStart). Neither is a retask
// word, so neither is listed here.
const (
	retaskUnknownTarget    = "unknown-target"
	retaskAmbiguousTarget  = "ambiguous-target"
	retaskInvalidRecord    = "invalid-record"
	retaskInstanceGone     = "instance-gone"
	retaskInstanceOccupied = "instance-occupied"
	retaskTranscriptGone   = "transcript-gone"
	// retaskTranscriptDirGone is a session whose transcript is whole and
	// whose directory, a worktree since removed, is gone: a wake from
	// anywhere else wouldn't find it.
	retaskTranscriptDirGone = "transcript-dir-gone"
	// retaskHooksMissing is a session that can only be continued in a
	// directory where the hooks the workspace configuration declares, a tool
	// gate among them, aren't all in force (launchplan.CheckStartDirHooks).
	retaskHooksMissing = "hooks-missing"
	// retaskDirNotTrusted is a session that can only be continued in a
	// directory Claude Code won't start in, because its user configuration
	// trusts neither it nor its repository (launchplan.CheckStartDirTrust).
	retaskDirNotTrusted    = "dir-not-trusted"
	retaskJobEntryGone     = "job-entry-gone"
	retaskStateUnknown     = "state-unknown"
	retaskHeldForPerson    = "held-for-person"
	retaskBusy             = "busy"
	retaskPolicyTightened  = "policy-tightened"
	retaskOptionsDrift     = "options-drift"
	retaskStraySession     = "stray-session"
	retaskOpenElsewhere    = "open-elsewhere"
	retaskConcurrency      = "concurrency"
	retaskAgentUnsupported = "agent-unsupported"
	retaskBuildForks       = "build-forks"
	retaskStopFailed       = "stop-failed"
	retaskSettleTimeout    = "settle-timeout"
	retaskCopyStarted      = "copy-started"
	retaskCopyLeft         = "copy-left"
	// retaskCopyKept is a copy retask stopped and left in place, because its
	// job directory, which the removal would delete, holds unsaved work or
	// couldn't be checked for it. Resume refuses with it too, for a resumed
	// job it withdraws.
	retaskCopyKept        = "copy-kept"
	retaskWakeUnconfirmed = "wake-unconfirmed"
	// retaskWokeWithDrift is a wake that continued the same session but left
	// saved options that differ from the launch record. The model isn't one
	// of the options compared: a difference there is reported, never refused
	// (modelDifference).
	retaskWokeWithDrift = "woke-with-drift"
	// retaskHoldUnreadable is a session whose hold record is there but
	// can't be read, or, for a caller whose AdmitHeld checks a held
	// session's dialog, one whose needs or open calls couldn't be read for
	// it: retask can't tell whether it asked not to be woken, and nothing is
	// stopped or woken.
	retaskHoldUnreadable = "hold-unreadable"
)

// retaskStateWords is the table of state words, in the order the guide lists
// them.
var retaskStateWords = []string{
	retaskUnknownTarget,
	retaskAmbiguousTarget,
	retaskInvalidRecord,
	retaskInstanceGone,
	retaskInstanceOccupied,
	retaskTranscriptGone,
	retaskTranscriptDirGone,
	retaskHooksMissing,
	retaskDirNotTrusted,
	retaskJobEntryGone,
	retaskStateUnknown,
	retaskHeldForPerson,
	retaskHoldUnreadable,
	retaskBusy,
	retaskPolicyTightened,
	retaskOptionsDrift,
	retaskStraySession,
	retaskOpenElsewhere,
	retaskConcurrency,
	retaskAgentUnsupported,
	retaskBuildForks,
	retaskStopFailed,
	retaskSettleTimeout,
	retaskCopyStarted,
	retaskCopyLeft,
	retaskCopyKept,
	retaskWakeUnconfirmed,
	retaskWokeWithDrift,
}

// The settle and verify bounds. Settling polls the listing until the stopped
// worker's row shows no pid and no status, since a wake issued before then
// starts a copy; verifying polls it until the woken session is running, or a
// copy or a vanished row decides the outcome sooner. A new session under the
// worker's own short id is judged only when the bound passes.
const (
	retaskSettleInterval = 250 * time.Millisecond
	retaskSettleWindow   = 15 * time.Second
	retaskVerifyInterval = 500 * time.Millisecond
	retaskVerifyWindow   = 20 * time.Second
)

// The bounds as the core reads them, so a test can shorten them.
var (
	retaskSettlePoll  = retaskSettleInterval
	retaskSettleBound = retaskSettleWindow
	retaskVerifyPoll  = retaskVerifyInterval
	retaskVerifyBound = retaskVerifyWindow
)

// retaskMinClaudeVersion is the oldest Claude Code build retask wakes a
// worker on. An older build refuses before anything is stopped; on any build
// the copy check after the wake is what catches a copy.
var retaskMinClaudeVersion = [3]int{2, 1, 314}

// The caller kinds the core serves.
const (
	retaskCallerCLI   = "cli"
	retaskCallerWatch = "watch"
	// retaskCallerObserve is the session observer getting a session that
	// stands on a dialog with nobody there moving again. It runs the CLI's
	// checks and the caller's hooks, and is never given --interrupt.
	retaskCallerObserve = "observe"
	// retaskCallerAuthorityChange is niwa authority change telling the
	// session it changed. Its task is the notice the core composes from the
	// record, and nothing else; it sets no hook and no ledger actor, and its
	// wake's ledger entry is an ordinary retask entry, since an older niwa may
	// refuse a kind it doesn't know. Who made the change is in the record's
	// history.
	retaskCallerAuthorityChange = "authority-change"
	// retaskCallerWake is the wake pass giving a session whose koto wait has a
	// met item its turn (wake.go). It runs the CLI's checks for a worker
	// with a launch record, and its hooks (wake_hooks.go) read the switch
	// and the wait again and write the session's wake record, all under the
	// instance lock. It never stops a live idle or busy session, and is never
	// given --interrupt. The one live session it stops is one waiting on a
	// person, on a host a person armed, to clear a question dialog whose need
	// was settled elsewhere; its hooks decide which dialog that is.
	retaskCallerWake = "wake"
	// retaskCallerReviewFollowup is niwa retask handing a niwa watch review a
	// person's follow-up (review_followup.go). Its target is a staged review,
	// not a launch record's worker: it runs no launch record checks, and its
	// hooks re-read the staged record, check the session is idle and re-apply
	// the review's settings under the instance lock, as a continuation's do.
	// Its task is the person's text, and its ledger entry an ordinary retask
	// entry. It is never given --interrupt.
	retaskCallerReviewFollowup = "review-followup"
)

// The words a refusal against a niwa watch review carries, beside retask's
// state words. They aren't in retaskStateWords: no dispatched worker is ever
// refused with them, and a watch continuation never meets them (see
// reviewGuard). A review is also refused with retask's own invalid-record and
// options-drift, and with any other core state word.
const (
	// retaskReviewLocked is a follow-up whose review instance's lock another
	// niwa command holds.
	retaskReviewLocked = "review-locked"
	// retaskReviewWorking is a follow-up to a review session in the middle of
	// a turn.
	retaskReviewWorking = "review-working"
	// retaskNoSessionID is a review whose staged record holds no session id
	// to resume.
	retaskNoSessionID = "no-session-id"
	// retaskSettingsDrift is a review whose instance settings differ from the
	// digest its staged record holds, or which the review's settings gate
	// refused.
	retaskSettingsDrift = "settings-drift"
	// retaskNotDispatched is a review named to a caller kind that has no
	// review handling: the CLI's dispatched-worker path, the observer or
	// authority change.
	retaskNotDispatched = clidoc.ReasonNotDispatched
)

// wakeStopArmed reports whether this host's observer is armed, under the
// armed marker's strict read: the condition retaskCore holds the wake to,
// whatever its hooks decided, before it stops a live waiting session. A var
// so a test can answer it.
var wakeStopArmed = func() bool {
	_, err := observe.ReadArmed(enginebase.HomeDir())
	return err == nil
}

// wakeStopDialogRefusal is retaskCore's own check of the dialog a wake would
// clear, read fresh from the transcript at path: nil when every open call is
// an AskUserQuestion, and otherwise the refusal. A transcript that can't be
// read is cant-tell; no open call, or any other open call (a permission
// prompt's tool call, ExitPlanMode), is running.
func wakeStopDialogRefusal(path string) *retaskHookRefusal {
	calls, err := readPendingCallsFunc(path)
	if err != nil {
		return &retaskHookRefusal{Reason: wakeReasonCantTell, Detail: fmt.Sprintf("the session's open dialog can't be read from its transcript (%v), so the wake pass doesn't stop it", err)}
	}
	if len(calls) == 0 {
		return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: "the session is waiting on a person with no open question dialog; the wake pass doesn't stop it"}
	}
	for _, call := range calls {
		if call.Name != "AskUserQuestion" {
			return &retaskHookRefusal{Reason: wakeReasonRunning, Detail: fmt.Sprintf("the session is waiting on a %s call, not a question dialog; the wake pass never clears a permission prompt or a plan approval", safeText(call.Name))}
		}
	}
	return nil
}

// observeUnstickPrompt is the observer's whole task for the session it wakes,
// set after retask's decline block. It is fixed: no session-written text
// reaches a wake the observer sends. It speaks of background work and
// timers because a stop can end them, and a session waiting on one would sleep on.
const observeUnstickPrompt = "niwa's observer stopped this session because a dialog stood with nobody there to answer it. Nothing was approved and no question was answered. Don't retry the declined call or reach its result another way. The stop may also have ended background commands, monitors, timers, scheduled tasks or a self-paced loop you had started. If you had any, first check what is still running and list your scheduled tasks. Start again only what is missing, still needed and safe to repeat. Then carry on with work that doesn't need the declined call, or end your turn if you can't."

// retaskLockCommand is the command the core names as the instance lock's
// holder. A destroy, reap, resume or watch prune that finds the lock held
// reports the holder, and a user who never ran `niwa retask` should be told
// it is `niwa watch` continuing a review, or the observer getting a stuck
// session moving. A review follow-up is niwa retask's own, so it holds the
// lock as retask.
func retaskLockCommand(kind string) string {
	switch kind {
	case retaskCallerWatch:
		return "watch"
	case retaskCallerObserve:
		return "observe"
	case retaskCallerAuthorityChange:
		return "authority change"
	case retaskCallerWake:
		return "wake"
	}
	return verbRetask
}

// retaskHookRefusal is how a caller's hook refuses with a reason word of its
// own. The core passes it back unchanged and puts the word in the result's
// State, so the caller reads its own word rather than a generic failure.
type retaskHookRefusal struct {
	Reason string // the caller's reason word
	Detail string
	// Answer marks a refusal the observer's answer gate gave (removalpass.AnswerGate):
	// its decision line names Question and Command, and quotes Detail.
	Answer   bool
	Question string
	Command  string
	// Stale is what a wake-stale refusal found (observe.UnstickResult.Stale).
	Stale string
	// Doubt is the turn in doubt behind a refusal, for its decision line.
	Doubt observe.Doubt
}

func (e *retaskHookRefusal) Error() string {
	if e.Detail == "" {
		return e.Reason
	}
	return e.Reason + ": " + e.Detail
}

// RefusalReason is the reason word, as a refusal document names it.
func (e *retaskHookRefusal) RefusalReason() string { return e.Reason }

// Seams over what the core reads and runs, so a test can answer them.
var (
	// retaskClaudeVersionFunc runs `<bin> --version` and returns its output.
	retaskClaudeVersionFunc = realRetaskClaudeVersion
	// readSavedOptionsFunc reads the options Claude Code saved with the job.
	readSavedOptionsFunc = readSavedOptions
	// retaskDelivererFor picks the deliverer an agent's declaration names,
	// nil for none.
	retaskDelivererFor = defaultRetaskDeliverer
)

// workerView is one dispatched worker as the core sees it. The ids are
// validated and the instance path is derived by niwa, never read raw from a
// file. A CLI caller sets Record and Mapping; watch sets Staged instead.
type workerView struct {
	SessionID string // validated full id
	ShortID   string // the job handle, validated
	// RunningID is the id the session runs under now, when its agent resumed
	// it under a new id (removalpass.ResumedRunningID); empty means SessionID. The agent
	// lists the session, writes its transcript and runs its commands under
	// it, so the listing, the transcript, the wake, the ledger entry, the
	// activity checkpoint and a hold the session set read it, while the
	// launch record, the session mapping, the job state and retask's own stop
	// note stay under SessionID. Only a view built from a launch record sets
	// it: watch's staged view leaves it empty. Use running().
	RunningID    string
	InstancePath string                    // derived by niwa, never read raw
	Record       *workspace.LaunchRecord   // CLI only
	Mapping      *workspace.SessionMapping // CLI only
	Staged       *watch.StagedRecord       // watch only

	// Root is the workspace root, where the launch store and the session
	// store live.
	Root string
	// Spec is the worker's agent declaration.
	Spec agentplan.LaunchSpec
	// HostMode is the machine's [global] dispatch_permission_mode, and
	// ConfigPosture the permissions posture the workspace configuration gives
	// now. Together with the instance's recorded posture they are the mode
	// current policy gives a new dispatch, which the recorded mode is held to
	// (launchplan.ModeAtWake).
	HostMode      string
	ConfigPosture string
	// Unset is the workspace's [session.dispatch_env] unset list, kept out of
	// the wake's environment as it is kept out of a dispatch's.
	Unset []string
	// WithholdCredentials keeps every credential-shaped name but the model's
	// out of the wake's environment (launchplan.EnvShape.WithholdCredentials).
	// Only watch sets it: a review's continuation is withheld what its stage
	// was.
	WithholdCredentials bool

	// transcripts holds the transcript reads the observer keeps between
	// passes. Only observerStopFacts sets it, for what it records; nil, as
	// everywhere niwa acts, reads the file each time.
	transcripts *transcriptMemory
}

// running is the id the worker's session runs under now: RunningID, or
// SessionID when it has none.
func (v workerView) running() string {
	if v.RunningID != "" {
		return v.RunningID
	}
	return v.SessionID
}

// workerState is what the core classified a worker as, once it passed every
// check that could refuse it.
type workerState int

const (
	// liveIdle is a worker whose process is alive and idle: it is stopped,
	// left to settle, then woken.
	liveIdle workerState = iota + 1
	// stoppedWithEntry is a stopped worker whose job entry Claude Code still
	// lists: it is woken as it is.
	stoppedWithEntry
	// liveBusy is a worker in the middle of a turn, taken only when the CLI
	// caller passed --interrupt: its turn is stopped, left to settle, then
	// woken, exactly as a live idle worker is.
	liveBusy
	// liveWaiting is a worker whose process is alive and that is waiting on a
	// person: a permission prompt or another waiting job state, or an open
	// AskUserQuestion or ExitPlanMode call. It isn't in a turn, and the call
	// it waits on is what the stop declines, so it is stopped without
	// --interrupt, settled and woken like an idle worker.
	liveWaiting
)

// stopsFirst reports whether the core stops the worker before the wake.
func (s workerState) stopsFirst() bool { return s == liveIdle || s == liveBusy || s == liveWaiting }

func (s workerState) String() string {
	switch s {
	case liveIdle:
		return "live idle"
	case stoppedWithEntry:
		return "stopped"
	case liveBusy:
		return "live busy"
	case liveWaiting:
		return "live waiting"
	}
	return "unclassified"
}

// workerSnapshot is what the core read about the worker, handed to the
// caller's hooks and to the deliverer.
type workerSnapshot struct {
	View     workerView
	State    workerState
	Row      removalpass.ClaudeSessionRow
	Activity watch.JobActivity
	Options  []string // the job's saved options
	// Proc is the process behind Row's pid, with its start time, and zero when
	// there is none.
	Proc workerProcess
	// WakeDir is the directory the worker's transcript belongs to, where the
	// wake starts. Empty means the instance root.
	WakeDir string
	// Transcript is the path of the worker's transcript, "" when it isn't
	// known. The wake reads it to tell whether the session already holds its
	// authority block (claudeWakePrompt).
	Transcript string
	// InFlight is the job state's inFlight as the last classification read
	// it: what the worker still has running or queued.
	InFlight jobstate.InFlight
	// Sending, when set, is called with the wake's prompt right before the
	// wake: the text exactly as the agent gets it, with everything niwa put
	// around the task (recordTurn).
	Sending func(prompt string)
}

// wakeDir is where the wake starts: WakeDir, or the instance root.
func (s workerSnapshot) wakeDir() string {
	if s.WakeDir != "" {
		return s.WakeDir
	}
	return s.View.InstancePath
}

// retaskCaller is who asked for the retask and what it adds. The CLI sets no
// hook; watch and a review follow-up set PreStop, PreWake, PreDeliver and
// PostCommit, the observer PreStop, PreStopFinal and PreDeliver, and the wake
// pass PreStop, PreStopFinal, PreDeliver and PostCommit, and PreWake as well
// for a niwa watch review. Each hook runs under the instance's
// lock. A hook that refuses with a *retaskHookRefusal ends the run with its
// reason word.
type retaskCaller struct {
	// Kind is "cli", "watch", "observe", "authority-change", "wake" or
	// "review-followup" (the retaskCaller* constants).
	Kind   string
	Prompt string
	// Target is what the caller named the worker by, for messages. Empty
	// names it by its session id.
	Target string
	// Interrupt lets a CLI caller retask a worker in the middle of a turn:
	// the turn is stopped and the worker woken in place. Without it a busy
	// worker refuses. Watch and the observer never set it.
	Interrupt bool
	// AdmitHeld decides whether a session that set a readable hold may be
	// retasked anyway, given the calls left open, read before the stop and
	// again after it (readErr non-nil when they couldn't be read). Its
	// verdict admits the session, or refuses it with a reason word, which
	// the result's Reason carries: hold-unreadable refuses with that state
	// word, any other with held-for-person. A hold that can't be read
	// refuses hold-unreadable before it is asked. Nil refuses every readable
	// hold, as the CLI and watch do. Only the observer sets it.
	AdmitHeld func(open []sources.PendingCall, readErr error) holdVerdict
	// PreStop runs after classification and before the stop. For watch it
	// runs in place of the CLI's saved-options and policy checks; for the
	// observer it runs after them.
	PreStop func(ctx context.Context, s workerSnapshot) error
	// PreWake runs after the settle and before the final re-read, with the
	// saved options read again after the stop.
	PreWake func(ctx context.Context, s workerSnapshot) error
	// PreDeliver runs after the final re-read and before the wake's ledger
	// entry, so a refusal there leaves no entry and wakes nothing.
	PreDeliver func(ctx context.Context, s workerSnapshot) error
	// PostCommit runs after verify and copy removal, and also, with a
	// refused result, when the final re-read, PreDeliver or the ledger entry
	// refuses after PreWake returned nil, so the caller can undo what PreWake
	// wrote.
	PostCommit func(ctx context.Context, s workerSnapshot, r retaskResult) error
	// PreStopFinal is the caller's last read of its own conditions before
	// the stop, after the listing and the job state were read again. The
	// wake pass sets it, and the core runs it for a live idle worker only.
	// The observer sets it for every stop, and the core runs it as the last
	// thing before the stop note.
	PreStopFinal func(ctx context.Context, s workerSnapshot) error
	// Actor names who is acting, for the wake's ledger entry and the
	// instance lock's holder. Only the observer sets it.
	Actor *workspace.LedgerActor
}

// lockHolder is the instance lock's holder name for the caller: the command,
// and for the observer the user who armed the host.
func (c retaskCaller) lockHolder() string {
	h := instancelock.Holder(retaskLockCommand(c.Kind))
	if c.Actor != nil && c.Actor.ArmedByUser != "" {
		h += " armed by " + c.Actor.ArmedByUser
	}
	return h
}

// runsOptionChecks reports whether the caller kind runs the saved-options and
// policy checks before the stop and the drift check after the wake: the CLI,
// the observer and authority change, which act on a launch record's worker,
// and the wake pass when its target has a launch record. A wake of a niwa
// watch review has none, as watch's own continuation hasn't, and doesn't run
// them: the launch record checks have nothing to read.
func runsOptionChecks(kind string, v workerView) bool {
	switch kind {
	case retaskCallerCLI, retaskCallerObserve, retaskCallerAuthorityChange:
		return true
	case retaskCallerWake:
		return v.Record != nil
	}
	return false
}

// retaskOutcome is how a retask ended.
type retaskOutcome int

const (
	// retaskDelivered: the same session took the task.
	retaskDelivered retaskOutcome = iota
	// retaskRefused: nothing was woken (a stop may have happened).
	retaskRefused
	// retaskCopyRemoved: the wake started a copy, which was removed.
	retaskCopyRemoved
	// retaskUnconfirmed: the wake ran and its outcome couldn't be
	// confirmed, or a copy it started couldn't be removed or was kept.
	retaskUnconfirmed
)

// retaskResult is the core's answer.
type retaskResult struct {
	Outcome retaskOutcome
	State   string // the stable state word; empty when delivered
	// Reason is the reason word of a hold refusal: an AdmitHeld verdict's
	// reason, or hold-unreadable for a hold record that can't be read.
	// Empty otherwise.
	Reason  string
	Stopped bool   // the core stopped a live worker before the outcome
	CopyID  string // the copy's short id, set when a copy was found
	// CopyDirLeft names the job directories that removed copies left behind,
	// and what to do with them. Empty when there are none.
	CopyDirLeft string
	// OpenAsk is whether the worker's job state carried a question it put
	// in prose (needsAsk) when retask read it. The question's text is never
	// kept.
	OpenAsk bool
	// Declined are the calls the wake's task names as declined, by tool and
	// label; their input stays in the task. NamesLost is whether the
	// transcript couldn't be read, so calls it holds may be declined unnamed.
	Declined  []declinedSummary
	NamesLost bool
	// Models is the model the worker was woken on and the one its session
	// last ran on, nil when niwa can tell no difference (model_difference.go).
	Models *modelDifference
	// StoppedAt is when the stop this run made settled, and TurnID the uuid
	// of the transcript's last turn as it read then. Both are set only once a
	// stop settled and the hold re-check after it passed; a worker woken
	// without a stop carries neither.
	StoppedAt time.Time
	TurnID    string
	// SecondStop is the stop checkAfterWake made, nil when it made none. One
	// whose command failed is not settled.
	SecondStop *observe.SecondStop
	// CutShort says the transcript's last turn changed between the read
	// right before the stop and the read after it: a message reached the
	// worker in between, and the stop cut its turn short. Only a wake's stop
	// of a live idle worker sets it.
	CutShort bool
	// TurnSaved says Claude Code refused to start the stopped worker again
	// in a directory it doesn't trust: the task is saved and arrives when
	// the session next starts.
	TurnSaved bool
}

// safeRetaskHandle reports whether a short id may become an argument of a
// claude verb: the staged-record charset, and no leading dash, which a verb
// would read as a flag.
func safeRetaskHandle(h string) bool {
	return watch.IsSafeHandle(h) && !strings.HasPrefix(h, "-")
}

func runRetask(cmd *cobra.Command, args []string) error {
	target, prompt := args[0], args[1]
	// A command without the flags (a test's bare cobra.Command) reads false
	// for each.
	jsonOut, _ := cmd.Flags().GetBool(retaskJSONFlag)
	request := map[string]string{"target": target}
	if err := checkRetaskPrompt(target, prompt); err != nil {
		_ = emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbRetask, request, &commandLineError{err: err})
		return err
	}
	// A command without the flag (a test's bare cobra.Command) reads false.
	interrupt, _ := cmd.Flags().GetBool(retaskInterruptFlag)
	// A niwa watch review named by its handle, session id or short id gets a
	// follow-up (review_followup.go); any other name is a dispatched worker.
	if m, found, err := lookupRetaskReview(target); err != nil {
		return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbRetask, request, err)
	} else if found {
		return runReviewFollowup(cmd, m, target, prompt, jsonOut, interrupt)
	}
	t, err := resolveWorkerTarget(cmd, verbRetask, target)
	if err != nil {
		return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbRetask, request, err)
	}
	v, err := retaskViewFor(t, target)
	if err != nil {
		return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbRetask, request, err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := retaskCore(ctx, v, retaskCaller{Kind: retaskCallerCLI, Prompt: prompt, Target: target, Interrupt: interrupt})
	if err != nil {
		return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbRetask, request, err)
	}
	refreshActivityCheckpointAs(ctx, v.Root, v.SessionID, v.running(), verbRetask, cmd.ErrOrStderr())
	out := cmd.OutOrStdout()
	if jsonOut {
		return clidoc.Encode(out, retaskDoc{
			Schema:       clidoc.KindRetask,
			Session:      retaskSessionIdentity(v),
			StoppedFirst: res.Stopped,
			OpenAsk:      res.OpenAsk,
			Declined:     res.Declined,
			NamesLost:    res.NamesLost,
			Models:       res.Models,
		})
	}
	fmt.Fprintf(out, "Retasked session %s\n", v.SessionID)
	fmt.Fprintf(out, "  instance: %s\n", v.InstancePath)
	printModelDifference(out, res.Models)
	if res.OpenAsk {
		fmt.Fprintf(out, "  open ask: the worker had asked a question in its last turn; the follow-up went to it as the answer\n")
	}
	if n := len(res.Declined); n > 0 {
		fmt.Fprintf(out, "  declined %d call(s): the worker's task names them, and none was approved or answered\n", n)
	}
	if res.NamesLost {
		fmt.Fprintf(out, "  names lost: the transcript couldn't be read, so calls it declined may not be named\n")
	}
	for _, line := range retaskFollowHints(target) {
		fmt.Fprintf(out, "  %s\n", line)
	}
	return nil
}

// retaskFollowHints are the niwa commands printed after a retask, for
// following the worker it woke: what it said last, and how to stop it. They
// name the target as given, quoted for a shell; a target a shell or terminal
// would reinterpret prints none.
func retaskFollowHints(target string) []string {
	t := shellword.Token(target)
	if !printableToken(t) {
		return nil
	}
	return []string{
		"niwa sessions " + t + " --last-message",
		"niwa stop " + t,
	}
}

// maxRetaskPromptBytes is the longest prompt retask takes. The wake's task is
// the prompt behind the decline block, which takes at most declineBlockCap
// bytes, so a composed task always fits one argument and a prompt's size can
// never refuse a retask after the stop.
const maxRetaskPromptBytes = maxArgStringBytes - declineBlockCap

// checkRetaskPrompt refuses a prompt that can't travel as one argument:
// empty or only whitespace, longer than maxRetaskPromptBytes, or holding a
// NUL byte, and one that opens with /compact or /clear, which a wake takes as
// the task and not as a command on the worker's conversation. It runs before
// anything else, so a bad prompt invokes nothing.
// Unlike dispatch, retask never spills a long prompt to a file: the wake must
// carry the caller's prompt, behind the decline block when one is needed, and
// nothing else.
func checkRetaskPrompt(target, prompt string) error {
	switch {
	case strings.TrimSpace(prompt) == "":
		return resumeRefusal(verbRetask, target, "the prompt must not be empty")
	case len(prompt) > maxRetaskPromptBytes:
		return resumeRefusal(verbRetask, target, "the prompt is longer than %d bytes, the most retask takes: one argument carries %d, and %d are kept for the block that names the calls retask declines", maxRetaskPromptBytes, maxArgStringBytes, declineBlockCap)
	case strings.ContainsRune(prompt, 0):
		return resumeRefusal(verbRetask, target, "the prompt holds a NUL byte, which no argument can carry")
	}
	if f := strings.Fields(prompt); len(f) > 0 && (f[0] == "/compact" || f[0] == "/clear") {
		return resumeRefusal(verbRetask, target, "retask can't run %s in the worker: a woken background session takes it as its task, not as a command on its own conversation, and Claude Code may run it in a copy instead, so the worker's own transcript would not show it. To compact a worker, stop it, run claude -p --resume <session id> --model <its model> \"/compact\" from its instance, then wake it with niwa retask", f[0])
	}
	return nil
}

// resolveRetaskTarget resolves target, under the workspace at root, to the
// worker retask acts on, without a cobra command. It reads the machine's
// dispatch permission mode as the cobra path does (machineHostMode), so the
// policy check sees the host's mode.
func resolveRetaskTarget(root, target string) (workerView, error) {
	hostMode, err := machineHostMode()
	if err != nil {
		return workerView{}, err
	}
	wsConfig, err := loadWorkerWorkspaceConfig(root, verbRetask, target)
	if err != nil {
		return workerView{}, err
	}
	t, err := resolveWorkerAt(root, wsConfig, verbRetask, target)
	if err != nil {
		return workerView{}, err
	}
	t.HostMode = hostMode
	return retaskViewFor(t, target)
}

// retaskViewFor builds the view of a resolved worker. The short id comes
// from the session mapping dispatch wrote, which must name the record's
// session and hold a handle a claude verb can take.
func retaskViewFor(t workerTarget, target string) (workerView, error) {
	rec := t.Record
	m, err := workspace.ReadSessionMapping(t.Root, rec.SessionID)
	if err != nil {
		// The read error can quote a value from the session record (a parse
		// error names it), so the document names the record and not the error.
		doc := "the session record of the session can't be read"
		if workspace.ValidSessionID(rec.SessionID) {
			doc = fmt.Sprintf("the session record of session %s can't be read", rec.SessionID)
		}
		return workerView{}, &workerRefusal{
			Verb:      verbRetask,
			Target:    target,
			State:     retaskInvalidRecord,
			Detail:    fmt.Sprintf("no readable session mapping records the short id of session %s (%v)", rec.SessionID, err),
			DocDetail: doc,
		}
	}
	if !workspace.ValidSessionID(m.SessionID) || m.SessionID != rec.SessionID {
		return workerView{}, workerRefuse(verbRetask, target, retaskInvalidRecord,
			"the session mapping of session %s doesn't name that session", rec.SessionID)
	}
	if !safeRetaskHandle(m.Handle) {
		return workerView{}, workerRefuse(verbRetask, target, retaskInvalidRecord,
			"the session mapping of session %s records no usable short id", rec.SessionID)
	}
	// The wake puts the recorded dispatch mode back, so a value that isn't
	// one of the two refuses here rather than reach the worker.
	if rec.DispatchMode != "" && !config.ValidDispatchMode(rec.DispatchMode) {
		return workerView{}, workerRefuse(verbRetask, target, retaskInvalidRecord,
			"launch record %s holds a dispatch mode that is neither %q nor %q", rec.DispatchID, config.DispatchModeInteractive, config.DispatchModeAuto)
	}
	return workerView{
		SessionID:     rec.SessionID,
		ShortID:       m.Handle,
		RunningID:     removalpass.ResumedRunningID(rec.SessionID, t.InstancePath, t.Root),
		InstancePath:  t.InstancePath,
		Record:        &rec,
		Mapping:       &m,
		Root:          t.Root,
		Spec:          t.Spec,
		HostMode:      t.HostMode,
		ConfigPosture: workspace.PermissionsPosture(t.WSConfig),
		Unset:         t.Unset,
	}, nil
}

// retaskRun is one run of the core.
type retaskRun struct {
	ctx     context.Context
	v       workerView
	c       retaskCaller
	target  string
	jobsDir string
	// wakeOut holds the wake's standard error once the wake has run, and is
	// nil before it.
	wakeOut *wakeTail
	// transcript is the worker's transcript path, and wakeDir the directory
	// it belongs to (findWorkerTranscript).
	transcript, wakeDir string
	// pending are the calls the transcript's last turn left unanswered when
	// classify read it before the stop, which the stop note names and which
	// are label evidence only. A read that failed leaves it empty.
	pending []sources.PendingCall
	// waitingPrior is the prior class the stop note records when the core
	// stops a live waiting worker: attached when the job state reads blocked
	// on an attached person, awaiting-input otherwise.
	waitingPrior string
	// targetOpts are the options Claude Code saved for the worker, read before
	// the stop.
	targetOpts []string
	// declined are the calls the post-stop read found open, labelled, and
	// namesLost whether that read failed, so calls may be declined unnamed.
	declined  []declinedCall
	namesLost bool
	// callsUnread is whether the last read of the open calls failed. A refusal
	// after the stop says so (sayCallsUnread), and classify then keeps a count
	// of leftover helpers.
	callsUnread bool
	// busyState is the job state the last classification read of a worker the
	// command wakes though that state reads busy with no live process, nil for
	// any other worker (retask_leftover.go).
	busyState *sessionlist.JobState
	// wakeAt is the time of the wake's ledger entry (recordWake).
	wakeAt time.Time
	res    retaskResult
}

// retaskCore hands the worker v names its next task in the same session, for
// the caller c. It runs the review guard first (reviewGuard), before the
// lock, then these steps in order, all under the instance's lock:
//
//  1. take the lock, re-read the launch record and mapping, check the
//     instance and the transcript, and refuse a session or an instance a
//     program that hosts Claude Code holds;
//  2. check the Claude Code build (`claude --version`) before any stop;
//  3. list once, read the job state and the transcript and classify the
//     worker as live idle, live waiting on a person, live busy (under
//     --interrupt), stopped with its job entry, or a refusal; refuse a stray
//     session, then ask the deliverer whether it accepts the state;
//  4. check the saved options and the permission policy (the CLI), run
//     PreStop (watch), or both in that order (the observer); then refuse
//     while a niwa stop stands, for every caller but niwa retask itself
//     (checkStanding), which step 5 asks again before it writes its own stop
//     note and step 7 right before the wake;
//  5. for a live worker, list it, find its transcript and classify it again
//     unless it is busy under --interrupt (recheckBeforeStop), and refuse
//     when a turn started or anything else changed since step 3; run
//     PreStopFinal (the observer, last of all, and the wake pass); stop it by
//     its short id after matching the row's full session id, wait for the
//     stop to settle, and find the transcript once more, noting the stop's
//     time and the transcript's last turn id;
//     then, for every worker, read the transcript again: the calls it still
//     holds open are what the wake declines, labelled and composed into the
//     task ahead of the caller's prompt;
//  6. run PreWake, then read the saved model and the one the session last ran
//     on, which only the result reports: neither read refuses anything;
//  7. re-read the listing and the job state, check a launch record's
//     environment again now the worker can't write its instance
//     (checkRecordedEnvironmentDirs), for a job that reads failed, or
//     busy with no live process, look for a process still running the session
//     (checkFailed, checkBusyState), and snapshot the sessions rooted at the
//     instance, run PreDeliver, then append the wake's entry
//     to the session-state ledger (retask, watch-continue or observe),
//     refusing with concurrency when the state lock isn't taken in time;
//  8. deliver the composed task: the commit point;
//  9. verify from the listing, remove a copy the wake started, run
//     PostCommit, and release the lock.
//
// A non-nil error is always the refusal or outcome the result names.
func retaskCore(ctx context.Context, v workerView, c retaskCaller) (res retaskResult, err error) {
	// Every claude agents and claude rm the run makes runs from an empty
	// directory under ~/.niwa/w-<key>/scratch/, and removeCopy's claude rm
	// waits on the vet of the copy's job directory.
	cc := newClaudeCalls(v.Root)
	defer cc.Close()
	ctx = removalpass.WithClaudeCalls(ctx, cc)
	r := &retaskRun{ctx: ctx, v: v, c: c, target: c.Target}
	defer func() { r.sayCallsUnread(err) }()
	if r.target == "" {
		r.target = v.SessionID
	}
	r.res.Outcome = retaskRefused

	// (0) The review guard, before anything else: a niwa watch review is
	// refused to a caller kind with no review handling, and checked before a
	// follow-up or a wake touches it. Nothing is locked, written or run.
	if res, err := r.reviewGuard(); err != nil {
		return res, err
	}

	if !workspace.ValidSessionID(v.SessionID) || !workspace.ValidSessionID(v.running()) || !safeRetaskHandle(v.ShortID) {
		return r.refuse(retaskInvalidRecord, "the worker's session id or short id isn't one niwa passes to a command")
	}
	if v.InstancePath == "" || !filepath.IsAbs(v.InstancePath) {
		return r.refuse(retaskInvalidRecord, "the worker's instance path isn't one niwa derived")
	}

	// (1) The lock is taken before anything else is read or run, and held
	// until the core returns. A platform without flock refuses: retask's stop
	// and wake must not race a destroy, a reap or a resume. A review
	// follow-up names the lock its own word.
	release, err := instancelock.TryFunc(v.InstancePath, c.lockHolder())
	if err != nil {
		if c.Kind == retaskCallerReviewFollowup {
			return r.refuse(retaskReviewLocked, "%s, so the follow-up wasn't sent", instancelock.Reason(err))
		}
		return r.refuse(retaskConcurrency, "%s", instancelock.Reason(err))
	}
	if release != nil {
		defer release()
	}
	// resume names retask only for a worker the checks from here to (4b) pass
	// for the command, and runs them through retaskWouldTake: a check added
	// here for the command goes there too. The hold check below is the
	// exception: resume has asked for the hold itself, under the same lock.
	if res, err := r.rereadUnderLock(); err != nil {
		return res, err
	}
	// The hold is asked for every caller, before the checks below that depend on
	// who calls: a session a program holds is neither stopped nor started. No
	// dispatch id is given: it only serves to ask about an instance whose folder
	// is gone, which rereadUnderLock has refused.
	if err := refuseHeldStart(verbRetask, r.target, v.Root, v.InstancePath, "", v.SessionID, v.running()); err != nil {
		return r.fail(err)
	}
	// (1a) niwa authority change wakes a session only to tell it of a
	// change. When another wake has told it already, nothing is stopped.
	if c.Kind == retaskCallerAuthorityChange && !r.noticePending() {
		return r.refuse(retaskNoticeDelivered, "the session has been told of every change to its authority")
	}

	// (1b) A session that set a hold, or whose hold can't be read, is left
	// alone: nothing is stopped or woken. It runs before the classification,
	// which would otherwise refuse such a session as waiting for an answer.
	if res, err := r.checkHold(false); err != nil {
		return res, err
	}

	// (2) The build check, once, before any stop.
	if res, err := r.checkBuild(); err != nil {
		return res, err
	}

	// (3) One listing, the job state, and the classification.
	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return r.refuse(retaskStateUnknown, "could not list Claude Code's sessions (%v)", err)
	}
	snap, res, err := r.classify(rows)
	if err != nil {
		return res, err
	}
	d := retaskDelivererFor(v.Spec)
	if d == nil || !d.Accepts(snap.State, c.Kind) {
		return r.refuse(retaskAgentUnsupported, "the %s agent's delivery can't hand a %s worker its next task", agentNameOf(v), snap.State)
	}

	// (4) The saved options and the permission policy (the CLI and the
	// observer), then PreStop (watch and the observer). The CLI sets no
	// PreStop; watch checks no launch record.
	if runsOptionChecks(c.Kind, v) {
		if res, err := r.checkOptionsAndPolicy(&snap); err != nil {
			return res, err
		}
	}
	if c.Kind != retaskCallerCLI && c.PreStop != nil {
		if err := c.PreStop(ctx, snap); err != nil {
			return r.hookFailed(err)
		}
	}

	// (4a) A niwa stop that stands is left standing by every caller that acts
	// by itself: nothing is stopped or woken. It comes after PreStop so the
	// wake pass's own hold is recorded first.
	if res, err := r.checkStanding(); err != nil {
		return res, err
	}

	// (4b) The wake carries the saved --model in ANTHROPIC_MODEL, which is
	// what a copy Claude Code might start takes its model from. A saved
	// --model the wake can't carry would give a copy the machine's default,
	// so it is refused before any stop.
	if snap.Options == nil {
		opts, err := readSavedOptionsFunc(r.jobsDir, v.SessionID)
		if err != nil {
			return r.refuse(retaskOptionsDrift, "the options Claude Code saved for session %s can't be read (%v), so retask can't tell which model a wake must carry", v.SessionID, err)
		}
		snap.Options = opts
	}
	if res, err := r.checkSavedModel(snap.Options); err != nil {
		return res, err
	}
	r.targetOpts = snap.Options

	// (5) Stop a live worker, idle, waiting on a person or (under
	// --interrupt) mid-turn, and wait for the stop to settle: a wake before
	// then starts a copy.
	if snap.State.stopsFirst() {
		// The wake pass stops two kinds of live session. One waiting on a
		// person, to clear a dialog whose need was settled, only on a host a
		// person armed: its PreStop decides which question dialog may be
		// cleared (the need tags, the met items, the needs read), and this
		// guard holds the state, the arm and the kind of dialog whatever a
		// hook does. A permission prompt or a plan approval is never cleared,
		// so every open call the transcript shows must be an AskUserQuestion,
		// read as the observer reads them, and a transcript that can't be
		// read refuses. And one live and idle with nothing in flight, only
		// while the switch's terms allow it and no unconfirmed stop blocks
		// it: this guard holds the switch and the block, and once the worker
		// is read again below, the job state's two counts. A busy session is
		// mid-turn and never stopped.
		if c.Kind == retaskCallerWake {
			switch snap.State {
			case liveWaiting:
				if !wakeStopArmed() {
					return r.hookFailed(&retaskHookRefusal{Reason: wakeReasonNotArmed, Detail: "the wake pass stops a session waiting on a person only on a host a person armed with niwa observe arm"})
				}
				if refusal := wakeStopDialogRefusal(r.transcript); refusal != nil {
					return r.hookFailed(refusal)
				}
			case liveIdle:
				if refusal := wakeStopIdleRefusal(v, snap); refusal != nil {
					return r.hookFailed(refusal)
				}
			default:
				return r.hookFailed(&retaskHookRefusal{Reason: wakeReasonRunning, Detail: fmt.Sprintf("the wake pass doesn't stop a %s session", snap.State)})
			}
		}
		fresh, res, err := r.recheckBeforeStop(rows, &snap)
		if err != nil {
			return res, err
		}
		rows = fresh
		// The wake pass and the observer don't stop a worker another process
		// has open too: a refusal after the stop would leave the session
		// stopped with its wake unsent, and for the pass block the host's
		// stops, while waiting for a later pass costs nothing. A person's
		// retask stops the job and says so.
		if (c.Kind == retaskCallerWake || c.Kind == retaskCallerObserve) && runsBesideJob(rows, v.running(), v.ShortID) {
			return r.refuseBesideJob()
		}
		// The wake's stop of a live idle worker: the guard again on the fresh
		// read, both counts included, then the pass's own last read, and the
		// transcript's last turn, which the read after the stop compares.
		idleWake := c.Kind == retaskCallerWake && snap.State == liveIdle
		var turnBefore string
		if idleWake {
			if refusal := wakeStopIdleRefusal(v, snap); refusal != nil {
				return r.hookFailed(refusal)
			}
			if c.PreStopFinal != nil {
				if err := c.PreStopFinal(ctx, snap); err != nil {
					return r.hookFailed(err)
				}
			}
			// Without the turn before, the read after the stop couldn't say
			// whether a message reached the session in between, so it isn't
			// stopped.
			var terr error
			if turnBefore, terr = sources.ReadLastTurnID(r.transcript); terr != nil || turnBefore == "" {
				why := "it holds no turn"
				if terr != nil {
					why = terr.Error()
				}
				return r.hookFailed(wakeRefusal(wakeReasonCantTell, "the last turn of session %s's transcript can't be read before the stop (%s), so a message reaching it right before the stop couldn't be told; it wasn't stopped", v.SessionID, why))
			}
		}
		row, ok := findSessionRow(rows, v.running())
		if !ok || row.SessionID != v.running() || row.ID != v.ShortID {
			return r.refuse(retaskStateUnknown, "the listing no longer matches session %s to short id %s", v.running(), v.ShortID)
		}
		// The stop note about to be written replaces the one there, so a niwa
		// stop's is looked for once more.
		if res, err := r.checkStanding(); err != nil {
			return res, err
		}
		prior := stopPriorIdle
		switch snap.State {
		case liveBusy:
			prior = stopPriorBusy
		case liveWaiting:
			prior = r.waitingPrior
		}
		note := seenStopNote(r.transcript, v.SessionID, prior, c.Kind, r.pending)
		// The observer stops a session for the dialog its pass saw, so the
		// look at that dialog comes last: whatever is read after it only
		// widens the time in which somebody can answer. That's why the note
		// has read its calls already and is only written after it.
		if c.Kind == retaskCallerObserve && c.PreStopFinal != nil {
			if err := c.PreStopFinal(ctx, snap); err != nil {
				return r.hookFailed(err)
			}
		}
		if err := writeStopNoteFunc(v.Root, note); err != nil {
			return r.refuse(retaskStateUnknown, "the stop note for session %s couldn't be written (%v), and a later retask needs it to tell a call that waited on approval from one cut mid-run, so retask didn't stop it", v.SessionID, err)
		}
		// Read before the stop: the stopped row no longer shows the pid.
		proc := observeWorkerProcess(row.PID)
		if err := stopSessionFunc(ctx, v.ShortID); err != nil {
			r.res.Stopped = true
			return r.refuse(retaskStopFailed, "Claude Code's stop of session %s failed (%v). %s", v.ShortID, err, r.stoppedNote())
		}
		r.res.Stopped = true
		switch st := r.waitStopped(v.running(), v.ShortID); st {
		case waitSettled:
		case waitGone:
			// Nothing is woken either way, so a listing that can't be read
			// leaves the refusal below, and niwa resume lists again.
			if rows, err := removalpass.ListClaudeSessionsFunc(ctx); err == nil {
				if res, err := r.refuseOpenElsewhere(rows); err != nil {
					return res, err
				}
			}
			return r.refuse(retaskJobEntryGone, "Claude Code stopped listing session %s after the stop, so there is no job entry to wake; niwa resume %s <prompt> brings it back", v.SessionID, shellword.Token(r.target))
		default:
			return r.refuse(retaskSettleTimeout, "session %s still showed a live process %s after Claude Code's stop, and a wake before the stop settles starts a copy, so retask didn't wake it. %s",
				v.SessionID, retaskSettleBound, r.stoppedNote())
		}
		// The listing shows no process, but Claude Code releases the session
		// only when its job state reads done or stopped; a wake before that
		// starts a copy.
		if last, ok := r.waitJobSettled(); !ok {
			return r.refuse(retaskSettleTimeout, "Claude Code's job state for session %s still read %s after its process stopped, and a wake before Claude Code releases the session starts a copy, so retask didn't wake it. %s",
				v.SessionID, last, r.stoppedNote())
		}
		// Both can read settled while the worker's own process is still
		// writing its exit hand-off, and Claude Code counts the session as
		// running until that process exits; a wake before then starts a copy.
		if !waitWorkerExited(r.ctx, proc, retaskSettleBound, retaskSettlePoll) {
			return r.refuse(retaskSettleTimeout, "the process of session %s (pid %d) was still running %s after Claude Code's stop, and a wake before it exits starts a copy, so retask didn't wake it. %s",
				v.SessionID, proc.pid, retaskSettleBound, r.stoppedNote())
		}
		// (5a) The hold again: the session can set one between the first
		// check and the stop. A refusal leaves the worker stopped and wakes
		// nothing.
		if res, err := r.checkHold(true); err != nil {
			return res, err
		}
		// (5a') Where the transcript is now that nothing writes to it.
		if res, err := r.relocateTranscript(); err != nil {
			return res, err
		}
		snap.WakeDir, snap.Transcript = r.wakeDir, r.transcript
		// (5c) The stop's time and the turn it left the transcript on, for a
		// caller that finishes the wake later. A transcript that can't be
		// read leaves the turn id empty.
		r.res.StoppedAt = time.Now()
		r.res.TurnID, _ = sources.ReadLastTurnID(r.transcript)
		// A turn that started between the last read and the stop was cut
		// short by it. The worker is still woken: its turn is due, and the
		// cut message stays in the transcript for the session to see. A read
		// after the stop that finds no turn can't rule one out, so it counts
		// as cut short too: that case is never silent.
		if idleWake && r.res.TurnID != turnBefore {
			r.res.CutShort = true
		}
	}

	// (5b) The calls the wake declines, from a read of the transcript now that
	// the worker is stopped: the read that matches what Claude Code records as
	// interrupted on the resume. A call answered since the first read is left
	// out, and one made since is named. A stopped worker's read is the same
	// read, taken just before its wake.
	r.decline(snap.State == liveWaiting)

	// (6) PreWake, with the saved options as they read after the stop.
	if c.PreWake != nil {
		opts, err := readSavedOptionsFunc(r.jobsDir, v.SessionID)
		if err != nil {
			return r.refuse(retaskOptionsDrift, "the options Claude Code saved for session %s can't be read again after the stop (%v)", v.SessionID, err)
		}
		snap.Options = opts
		if res, err := r.checkSavedModel(opts); err != nil {
			return res, err
		}
		if err := c.PreWake(ctx, snap); err != nil {
			return r.hookFailed(err)
		}
	}

	// (6a) Both models, read after the stop and before the woken session adds
	// its turns, and before the final re-read so this adds no delay between
	// that and the wake. The saved options are read again, since a switch
	// saved while the worker stopped is the model the wake runs on; options
	// that can't be read say nothing.
	if opts, err := readSavedOptionsFunc(r.jobsDir, v.SessionID); err == nil {
		if saved, _, ok := savedModel(opts); ok {
			r.res.Models = readModelDifference(saved, r.transcript, v.Spec.KnownModels)
		}
	}

	// (7) The final re-read. A refusal from here on tells PostCommit, so a
	// caller can undo what PreWake wrote.
	before, res, err := r.finalReread()
	if err == nil && c.PreDeliver != nil {
		// (7a) PreDeliver, after the final re-read and before the ledger
		// entry, so its refusal leaves no entry.
		if herr := c.PreDeliver(ctx, snap); herr != nil {
			res, err = r.hookFailed(herr)
		}
	}
	// (7a') A pending authority notice, taken after PreDeliver so a caller's
	// own hook can't replace it, and before the ledger entry. Every caller's
	// wake carries one: the CLI's, watch's and the observer's ahead of their
	// prompt, and niwa authority change's as its whole task. noticed advances
	// now and is rolled back below when the wake doesn't deliver, so a
	// notice is never lost; at worst it is told twice.
	notice, undoNotice := "", func() {}
	if err == nil {
		room := maxRetaskPromptBytes - len(c.Prompt) - len("\n\n")
		n, undo, nerr := r.takeNotice(room)
		switch {
		case c.Kind == retaskCallerAuthorityChange && nerr != nil:
			if errors.Is(nerr, workspace.ErrAuthorityRecordBusy) {
				res, err = r.refuse(retaskConcurrency, "another niwa command held the authority record's lock, so the notice wasn't taken and the session wasn't woken%s", r.stoppedSuffix())
			} else {
				res, err = r.refuse(retaskStateUnknown, "the authority record couldn't be read or written (%v), so the notice wasn't taken and the session wasn't woken%s", nerr, r.stoppedSuffix())
			}
		case c.Kind == retaskCallerAuthorityChange && n == "":
			res, err = r.refuse(retaskNoticeDelivered, "the session has been told of every change to its authority%s", r.stoppedSuffix())
		case undo != nil:
			notice, undoNotice = n, undo
		}
	}
	if err == nil {
		// (7a'') The niwa stop again, right before the wake. niwa stop takes
		// the instance lock this run holds, so none can land after it.
		if res, err = r.checkStanding(); err != nil {
			undoNotice()
		}
	}
	if err == nil {
		// (7b) The ledger entry, the last check before the delivery: Claude
		// Code labels the wake's prompt like a person's typing, and the entry
		// is how the activity read tells it apart. A wake refused before this
		// point leaves no entry; one that can't be recorded isn't sent. The
		// delivery of a niwa retask records its turn too (recordTurn).
		res, err = r.recordWake()
		if err != nil {
			undoNotice()
		}
	}
	if err != nil {
		if c.PostCommit != nil {
			// The refusal is the run's result; a hook that couldn't undo
			// what it wrote is said on stderr, never returned in its place.
			if perr := c.PostCommit(ctx, snap, res); perr != nil {
				fmt.Fprintf(retaskHookErrOut, "niwa retask: session %s (caller %s): the refused run's PostCommit hook failed: %v\n", v.SessionID, c.Kind, perr)
			}
		}
		return res, err
	}

	// (8) The commit point. The deliverer sends the resume with the task and
	// nothing else: nothing approves, denies or answers a call. A worker
	// whose last turns ran in a niwa worktree is told which one, unless the
	// wake brings it back there, and a message sent to a worker through niwa
	// retask opens with the line that says the turn is a resume carrying a
	// new message (withResumeLine).
	task := composeTask(noticeTask(c.Kind, notice, c.Prompt), r.declined, r.namesLost)
	if wt := workerWorktree(v.InstancePath, r.transcript); wt != "" && !removalpass.PathWithin(workspace.CanonicalPath(snap.wakeDir()), workspace.CanonicalPath(wt)) {
		task = worktreeNote(wt, v.InstancePath, snap.wakeDir()) + task
	}
	if retaskSendsResumeLine(c.Kind) {
		task = withResumeLine(r.res.Stopped, task)
	}
	r.wakeOut = newWakeTail()
	if c.Kind == retaskCallerCLI {
		snap.Sending = r.recordTurn
	}
	deliverErr := d.Deliver(ctx, snap, task, r.wakeOut)

	// (9) Verify, remove a copy, and tell PostCommit.
	res, err = r.settleOutcome(before, deliverErr)
	if res.Outcome != retaskDelivered {
		// Refused after the wake, a copy removed, or unconfirmed: the notice
		// may not have reached the session, so it stays pending. Telling it
		// twice is safer than losing a removal.
		undoNotice()
	}
	if c.PostCommit != nil {
		if perr := c.PostCommit(ctx, snap, res); perr != nil {
			if err == nil {
				return res, perr
			}
			// The run's own error is the one returned; the hook's is said
			// rather than dropped.
			fmt.Fprintf(retaskHookErrOut, "niwa retask: session %s (caller %s): the PostCommit hook failed: %v\n", v.SessionID, c.Kind, perr)
		}
	}
	return res, err
}

// retaskHookErrOut is where retaskCore says an error it doesn't return, a
// PostCommit hook's or recordTurn's, a variable so a test can read it.
var retaskHookErrOut io.Writer = os.Stderr

// retaskLedgerKind is the ledger kind of a wake for caller kind: a watch
// continuation, the observer's wake, or a retask.
func retaskLedgerKind(callerKind string) string {
	switch callerKind {
	case retaskCallerWatch:
		return workspace.LedgerKindWatchContinue
	case retaskCallerObserve:
		return workspace.LedgerKindObserve
	}
	// The CLI, a review follow-up (a person's niwa retask, as the CLI's is)
	// and the wake pass write an ordinary retask entry. For a
	// wake that is deliberate: an older niwa may refuse a kind it doesn't
	// know, and where the wake came from is in the wake record and the wake
	// log, not the ledger.
	return workspace.LedgerKindRetask
}

// recordWake appends the wake's entry to the session-state ledger, dated now,
// under the session's state lock. A lock another writer holds past its
// timeout refuses with concurrency, any other failure with state-unknown;
// either way nothing is delivered. The entry stays once written, whatever the
// delivery does: a wake that ran and failed may still have reached the
// transcript. The entry goes under the id the session runs under now, the one
// the woken session reads its own state by.
func (r *retaskRun) recordWake() (retaskResult, error) {
	v := r.v
	id := v.running()
	r.wakeAt = time.Now()
	err := workspace.AppendSessionLedgerBy(r.ctx, v.Root, id, "niwa "+retaskLockCommand(r.c.Kind), retaskLedgerKind(r.c.Kind), r.wakeAt, r.c.Actor)
	switch {
	case err == nil:
		return r.res, nil
	case errors.Is(err, workspace.ErrSessionStateBusy):
		return r.refuse(retaskConcurrency, "another niwa command held session %s's state lock, so the wake couldn't be recorded and wasn't sent%s", id, r.stoppedSuffix())
	}
	return r.refuse(retaskStateUnknown, "the wake couldn't be recorded in session %s's state (%v), so it wasn't sent%s", id, err, r.stoppedSuffix())
}

// retaskPlace places the caller of a niwa retask. A variable so a test can say
// who it is.
var retaskPlace = retaskSender

// retaskSender is who a retask's record says sent the message. It judges the
// caller with callerplace.WhoseAct, as a dispatch does, so a person's program
// without a terminal is the person. The record differs in two ways: a caller
// niwa couldn't read completely is unknown, never a person, and an agent
// session with no caller key is named by its Claude Code session record.
//
// One look at the processes above the caller decides the kind. A second look
// only names an agent session, and never makes an agent anything else.
func retaskSender(root string) attribution.Attribution {
	caller := findCaller(root)
	act := callerplace.WhoseAct(caller)
	switch {
	case act.Kind == attribution.Agent && !act.Identified():
		if placed := callerplace.PlaceWithSessionRecord(root); placed.Kind == attribution.Agent {
			return placed // it names the session, or its evidence can say why not
		}
	case act.Kind == attribution.Person && caller.Unread != "":
		act.Kind = attribution.Unknown
	}
	return act
}

// recordTurn keeps who asked for the wake recordWake entered and the digest of
// prompt, the text the session is about to be sent, so a removal pass can tell
// the turn an agent's retask sent from one a person typed. Only niwa retask's
// own wakes are recorded. A record that can't be written stops nothing: the
// turn then keeps the instance as a person's does.
func (r *retaskRun) recordTurn(prompt string) {
	turn := workspace.RetaskTurn{At: r.wakeAt, By: retaskPlace(r.v.Root), TextSHA256: activity.TextDigest(prompt)}
	if err := workspace.RecordRetaskTurn(r.ctx, r.v.Root, r.v.running(), turn); err != nil {
		fmt.Fprintf(retaskHookErrOut, "niwa retask: who sent session %s its task couldn't be recorded (%v), so its instance will be kept for 72 hours as after a person's\n", r.v.SessionID, err)
	}
}

// refuse ends the run in state with a refusal. A refusal after the wake ends
// with what Claude Code printed on it (wakeTail.note); r.wakeOut is set just
// before the wake, so one before it gets none. The note goes in Detail, which
// the --json document carries too when DocDetail is unset, so a refusal
// after the wake must not set DocDetail.
func (r *retaskRun) refuse(state, format string, args ...any) (retaskResult, error) {
	r.res.State = state
	if r.res.Outcome == retaskDelivered {
		r.res.Outcome = retaskRefused
	}
	err := workerRefuse(verbRetask, r.target, state, format, args...)
	if note := r.wakeOut.note(); note != "" {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			wr.Detail += note
		}
	}
	return r.res, err
}

// fail ends the run with a refusal another function built, taking its state.
// It adds no wake note, so it is for refusals before the wake; one after the
// wake goes through refuse.
func (r *retaskRun) fail(err error) (retaskResult, error) {
	var wr *workerRefusal
	if errors.As(err, &wr) {
		r.res.State = wr.State
	}
	return r.res, err
}

// hookFailed ends the run with the error a caller's hook returned, refused. A
// *retaskHookRefusal puts its reason word in the result's State.
func (r *retaskRun) hookFailed(err error) (retaskResult, error) {
	r.res.Outcome = retaskRefused
	var hr *retaskHookRefusal
	if errors.As(err, &hr) {
		r.res.State = hr.Reason
		return r.res, err
	}
	return r.fail(err)
}

// rereadUnderLock is step 1 after the lock: the launch record and the
// mapping read again (a CLI caller's), then the instance and the transcript.
func (r *retaskRun) rereadUnderLock() (retaskResult, error) {
	v := r.v
	name := filepath.Base(v.InstancePath)
	if v.Record != nil {
		rec, err := workspace.ReadLaunchRecordChecked(v.Root, v.Record.DispatchID)
		if err != nil {
			// The read's own text can quote the record's schema or dispatch
			// id; the refusal's document detail names the record instead.
			if r.res.Outcome == retaskDelivered {
				r.res.Outcome = retaskRefused
			}
			return r.fail(strictReadRefusal(verbRetask, r.target, v.Record.DispatchID, err))
		}
		if rec.SessionID != v.SessionID || rec.InstanceName != v.Record.InstanceName || rec.Agent != v.Record.Agent {
			return r.refuse(retaskInvalidRecord, "launch record %s changed while retask was reading it", v.Record.DispatchID)
		}
		name = rec.InstanceName
	}
	if v.Mapping != nil {
		m, err := workspace.ReadSessionMapping(v.Root, v.SessionID)
		if err != nil || m.SessionID != v.SessionID || m.Handle != v.ShortID {
			return r.refuse(retaskInvalidRecord, "the session mapping of session %s changed or can't be read", v.SessionID)
		}
	}
	if v.Record != nil {
		// The tie to a running id is read again under the lock: an agent
		// record that changed since the view was built refuses rather than
		// have retask act on an id it no longer holds.
		if got := removalpass.ResumedRunningID(v.SessionID, v.InstancePath, v.Root); got != v.running() {
			return r.refuse(retaskInvalidRecord, "the id session %s runs under changed while retask was reading it", v.SessionID)
		}
	}
	present, transcript, err := checkWorkerInstance(verbRetask, r.target, v.InstancePath, name, v.running(), v.SessionID)
	if err != nil {
		return r.fail(err)
	}
	if !present {
		// No listing has been read yet, and resume refuses a session that
		// still runs, so the text says when resume takes it.
		return r.refuse(retaskInstanceGone, "instance %s is gone, and retask never restores one; once the session isn't running, niwa resume %s <prompt> restores it and brings the worker back",
			v.InstancePath, shellword.Token(r.target))
	}
	home := enginebase.HomeDir()
	// The job entries are where the agent declares its session records.
	r.jobsDir = removal.RecordStoreRoot(v.Spec.Records, home, os.Getenv)
	if r.jobsDir == "" {
		return r.refuse(retaskStateUnknown, "Claude Code's job state can't be read: %s", removal.StoreRootUnresolved(v.Spec.Records, home, os.Getenv))
	}
	return r.useTranscript(transcript)
}

// useTranscript takes found as the worker's transcript and its directory as
// where the wake starts.
func (r *retaskRun) useTranscript(found sessiontranscript.Found) (retaskResult, error) {
	v := r.v
	// A review's own settings, its withheld permissions among them, are in
	// the instance root's .claude, which Claude Code reads from the directory
	// it starts in. So a review is only ever woken at the root. Only a
	// review's view sets WithholdCredentials.
	if v.WithholdCredentials && found.Dir != filepath.Clean(v.InstancePath) {
		return r.refuse(retaskStateUnknown, "the transcript of review session %s is at %s, so a wake would start in %s, where the review's own settings don't apply%s", v.running(), found.Path, found.Dir, r.stoppedSuffix())
	}
	r.transcript, r.wakeDir = found.Path, found.Dir
	return r.res, nil
}

// relocateTranscript looks the transcript up again, right before a live
// worker's second classification and once it has stopped: Claude Code can have
// moved it to a worktree's folder since the last look.
func (r *retaskRun) relocateTranscript() (retaskResult, error) {
	v := r.v
	found, err := findWorkerTranscript(verbRetask, r.target, enginebase.HomeDir(), v.InstancePath, v.running(), v.SessionID)
	if err != nil {
		var wr *workerRefusal
		if errors.As(err, &wr) {
			wr.Detail += r.stoppedSuffix()
		}
		r.readCallsForRefusal(found.Path)
		return r.fail(err)
	}
	res, err := r.useTranscript(found)
	if err != nil {
		r.readCallsForRefusal(found.Path)
	}
	return res, err
}

// readCallsForRefusal reads the open calls at path, where a refusal after the
// stop found the transcript, or fails when it found none ("").
// The read before the stop doesn't settle what the stop cut, and a refusal
// here comes before decline's read. sayCallsUnread reports the failure.
func (r *retaskRun) readCallsForRefusal(path string) {
	if !r.res.Stopped {
		return
	}
	_, err := readPendingCallsFunc(path)
	r.callsUnread = err != nil
}

// checkBuild is step 2.
func (r *retaskRun) checkBuild() (retaskResult, error) {
	want := fmt.Sprintf("%d.%d.%d", retaskMinClaudeVersion[0], retaskMinClaudeVersion[1], retaskMinClaudeVersion[2])
	bin, err := lookAgentBinary(r.v.Spec.Binary)
	if err != nil {
		return r.refuse(retaskBuildForks, "%s binary not found in PATH, so its build can't be checked", r.v.Spec.Binary)
	}
	out, err := retaskClaudeVersionFunc(r.ctx, bin)
	ver, ok := parseClaudeVersion(out)
	if err != nil || !ok {
		return r.refuse(retaskBuildForks, "could not read the Claude Code build from %s --version; retask needs %s or later, since an older build starts a copy of the session instead of continuing it",
			r.v.Spec.Binary, want)
	}
	if versionBefore(ver, retaskMinClaudeVersion) {
		return r.refuse(retaskBuildForks, "Claude Code %d.%d.%d is older than %s, which retask needs: an older build starts a copy of the session instead of continuing it. Remove the worker with niwa cleanup %s, which keeps its transcript, then bring it back with niwa resume %s <prompt>",
			ver[0], ver[1], ver[2], want, shellword.Token(r.target), shellword.Token(r.target))
	}
	return r.res, nil
}

// turnOf reads whether a worker is waiting on a person and whether it is in
// the middle of a turn, from its observation and the calls its transcript
// leaves open.
func turnOf(obs workerObservation, pending []sources.PendingCall) (waiting, busy bool) {
	// A worker waiting on a person is one the job state or the listing reads
	// as waiting, or whose transcript ends on a call that waits on a person.
	waiting = obs.Activity == activityAwaitingInput || obs.Activity == activityAttached
	for _, c := range pending {
		if isPersonPromptTool(c.Name) {
			waiting = true
		}
	}
	// A job state that still reads working is idle only when nothing says
	// otherwise, and a call with no result in the transcript does: the worker
	// may be running it. A call that waits on a person was counted above.
	openCall := obs.EndedWorking && len(pending) > 0 && !waiting
	stopped := obs.JobStopped && !obs.LiveProcess
	return waiting, (obs.Activity == activityBusy || openCall) && !stopped
}

// classify is step 3: the worker's row and job state, observed, then
// retask's policy over the observation: a state or a refusal, then the stray
// check.
func (r *retaskRun) classify(rows []removalpass.ClaudeSessionRow) (workerSnapshot, retaskResult, error) {
	v := r.v
	snap := workerSnapshot{View: v, WakeDir: r.wakeDir, Transcript: r.transcript}
	fail := func(state, format string, args ...any) (workerSnapshot, retaskResult, error) {
		res, err := r.refuse(state, format, args...)
		return snap, res, err
	}

	// Before the checks that read one row for the session, since Claude Code
	// lists one open elsewhere twice and either row can come first.
	if res, err := r.refuseOpenElsewhere(rows); err != nil {
		return snap, res, err
	}

	// The job state stays under the id the job started under; the listing
	// shows the session under the id it runs under now.
	js, jsErr := readJobStateChecked(r.jobsDir, v.SessionID)
	obs := observeWorker(rows, jobStateRead{State: js, Err: jsErr}, workspace.SessionMapping{
		SessionID:    v.running(),
		Handle:       v.ShortID,
		InstancePath: v.InstancePath,
	})

	// Another session listed under the mapped short id would be the one a
	// stop by that id reaches, so it refuses before anything else.
	if obs.SharedShortID {
		return fail(retaskStateUnknown, "Claude Code lists short id %s for a session other than %s, so a stop by that id could reach the wrong session", v.ShortID, v.SessionID)
	}
	switch {
	case !obs.Listed && obs.JobStateKind == jobStateMissing:
		return fail(retaskJobEntryGone, "Claude Code no longer lists session %s; a worker whose job entry is gone is niwa resume's: niwa resume %s <prompt>", v.SessionID, shellword.Token(r.target))
	case !obs.Listed:
		return fail(retaskStateUnknown, "Claude Code doesn't list session %s, but its job state is still there", v.SessionID)
	case obs.JobStateKind == jobStateMissing:
		return fail(retaskStateUnknown, "Claude Code lists session %s but holds no job state for it", v.SessionID)
	case obs.JobStateKind == jobStateUnreadable:
		return fail(retaskStateUnknown, "the job state of session %s can't be used: %v", v.SessionID, obs.JobStateErr)
	}
	if !obs.ShortIDMatches {
		// With a row of the job's own listed too, the mismatch is only
		// another program's row listed first.
		if jobListed(rows, v.running(), v.ShortID) && runsBesideJob(rows, v.running(), v.ShortID) {
			res, err := r.refuseBesideJob()
			return snap, res, err
		}
		return fail(retaskStateUnknown, "Claude Code lists session %s under a short id other than the mapped %s", v.SessionID, v.ShortID)
	}
	snap.Row, snap.Activity, snap.InFlight = obs.Row, obs.JobActivity, js.InFlight
	snap.Proc = observeWorkerProcessFunc(obs.Row.PID)

	// A job Claude Code recorded stopped, with no live process, is a worker
	// stopped in place: niwa stop's, a copy-started refusal's, or one
	// stopped at its prompt. Nothing about a person being asked refuses it.
	// A job it recorded failed, with none, is what a crash of the host leaves,
	// and only niwa retask itself wakes one (retask_failed.go).
	failed := obs.JobFailed && !obs.LiveProcess
	wakeFailed := failed && r.wakesFailed()
	stopped := obs.JobStopped && !obs.LiveProcess || wakeFailed

	// The transcript's open calls before any stop: label evidence, and the
	// way an open AskUserQuestion or ExitPlanMode call shows a live worker is
	// waiting on a person before its job state says so. A transcript that
	// can't be read here costs the evidence, and the retask only of a worker
	// that counts leftover helpers (helpersLeft below): for any other, the read
	// after the stop names the calls, and the fallback line says when it can't.
	pending, err := readPendingCallsFunc(r.transcript)
	r.callsUnread = err != nil
	if err == nil {
		r.pending = pending
	}

	waiting, busy := turnOf(obs, r.pending)
	if wakeFailed {
		// The job state still says what the crash interrupted, and no process
		// is left to be doing it.
		busy = false
	}
	r.busyState = nil
	// A wake declines a question left open to a person, so the count is set
	// aside only when none is seen and the calls that would show one were read.
	helpersLeft := busy && !waiting && !r.callsUnread && !obs.LiveProcess && onlyHelpersLeft(js)
	if helpersLeft && r.c.Kind == retaskCallerCLI {
		// The helpers ran inside the process that is gone.
		busy = false
		r.busyState = &js
	}
	r.waitingPrior = stopPriorAwaitingInput
	if obs.Activity == activityAttached {
		r.waitingPrior = stopPriorAttached
	}

	// The row's own status counts on its own: a worker Claude Code reports
	// busy is busy even when its job state reads idle (see activityOf).
	switch obs.Activity {
	case activityUnknownStatus:
		return fail(retaskStateUnknown, "Claude Code reports session %s as %s, which retask doesn't act on", v.SessionID, strconv.Quote(removalpass.SanitizeRemovalGateText(obs.Row.Status, 40)))
	case activityAwaitingInput, activityAttached, activityBusy, activityIdle:
	default:
		if failed && !wakeFailed {
			return fail(retaskStateUnknown, "%s", failedNotWoken(v.SessionID))
		}
		if !stopped {
			return fail(retaskStateUnknown, "the job state of session %s doesn't read as idle", v.SessionID)
		}
	}

	switch {
	case waiting && obs.LiveProcess:
		snap.State = liveWaiting
	case busy && !obs.LiveProcess && r.hasStopNote():
		// A worker retask itself stopped, whose wake then started a copy, keeps
		// a job state that reads busy with no process behind it. Its stop note
		// says retask stopped it, so it is a stopped worker, woken in place.
		// So is one niwa stop left a note for. The command looks for a running
		// process of it first.
		snap.State = stoppedWithEntry
		if r.c.Kind == retaskCallerCLI {
			r.busyState = &js
		}
	case busy && r.c.Kind == retaskCallerReviewFollowup:
		// A review's turn is never interrupted: the follow-up waits for it.
		return fail(retaskReviewWorking, "the review session %s is in the middle of a turn; a follow-up is sent once the review is idle, and isn't queued", v.SessionID)
	case busy && !obs.LiveProcess:
		// Only a live process has a turn to stop. The word without --interrupt
		// stays busy, since a caller may hold its message on that word.
		word := retaskBusy
		if r.c.Interrupt {
			word = retaskStateUnknown
		}
		res, err := r.refuseBusyNoProcess(word, helpersLeft)
		return snap, res, err
	case busy && !r.c.Interrupt:
		return fail(retaskBusy, "session %s is in the middle of a turn; retask hands a worker its next task once it is idle and doesn't queue one. If the turn is stuck, niwa retask --interrupt %s <prompt> stops it and wakes the session in place", v.SessionID, shellword.Token(r.target))
	case busy:
		snap.State = liveBusy
	case obs.LiveProcess:
		snap.State = liveIdle
	default:
		snap.State = stoppedWithEntry
	}

	if failed && snap.State == stoppedWithEntry && !wakeFailed {
		return fail(retaskStateUnknown, "%s", failedNotWoken(v.SessionID))
	}

	if len(obs.Strays) > 0 {
		return fail(retaskStraySession, "%s; retask doesn't act on an instance holding a session it didn't dispatch, and leaves that session alone", strayNames(obs.Strays))
	}

	// A question the worker put in prose stays answerable by the retask's
	// prompt; it is reported, never its text.
	r.res.OpenAsk = sources.ReadAsk(r.jobsDir, v.SessionID) == sources.AskAsked
	return snap, r.res, nil
}

// recheckBeforeStop lists and classifies the worker again right before the
// core stops it, since step 4 can take a while and a turn may have started
// since step 3. It refuses a worker that now reads busy, as classify does,
// and one whose state or process changed. It returns the fresh listing and
// brings snap up to date. A worker already busy under --interrupt is stopped
// whatever it is doing, so it keeps the first reading.
//
// The session takes no niwa lock, so a turn can still start between this read
// and the stop.
func (r *retaskRun) recheckBeforeStop(rows []removalpass.ClaudeSessionRow, snap *workerSnapshot) ([]removalpass.ClaudeSessionRow, retaskResult, error) {
	if snap.State == liveBusy {
		return rows, r.res, nil
	}
	fresh, err := removalpass.ListClaudeSessionsFunc(r.ctx)
	if err != nil {
		res, err := r.refuse(retaskStateUnknown, "could not list Claude Code's sessions again before the stop (%v), so retask didn't stop session %s", err, r.v.SessionID)
		return nil, res, err
	}
	// The transcript can have moved to a worktree's folder since the first
	// look. Read at the old path, a call the worker has open now would go
	// unseen and the stop would cut it.
	if res, err := r.relocateTranscript(); err != nil {
		return nil, res, err
	}
	now, res, err := r.classify(fresh)
	if err != nil {
		return nil, res, err
	}
	if now.State != snap.State || now.Row.PID != snap.Row.PID || now.Proc != snap.Proc {
		res, err := r.refuse(retaskStateUnknown, "session %s changed while retask was checking it, from %s to %s or to another process, so retask didn't stop it; run it again", r.v.SessionID, snap.State, now.State)
		return nil, res, err
	}
	snap.Row, snap.Activity, snap.WakeDir, snap.Transcript, snap.InFlight = now.Row, now.Activity, now.WakeDir, now.Transcript, now.InFlight
	return fresh, r.res, nil
}

// checkSavedModel refuses a worker whose saved options carry a --model the
// wake can't pin in ANTHROPIC_MODEL: one with an unusual value, or more than
// one. A worker saved with no --model passes, since it runs on the machine's
// default in place and the wake gives a copy the same.
func (r *retaskRun) checkSavedModel(opts []string) (retaskResult, error) {
	if _, present, ok := savedModel(opts); ok || !present {
		return r.res, nil
	}
	return r.refuse(retaskOptionsDrift, "the --model Claude Code saved for session %s can't be carried into the wake, so a copy the wake might start would run on the machine's default model instead, and retask won't wake it%s", r.v.SessionID, r.stoppedSuffix())
}

// hasStopNote reports whether retask left a readable stop note for the worker.
func (r *retaskRun) hasStopNote() bool {
	_, err := workspace.ReadStopNote(r.v.Root, r.v.SessionID)
	return err == nil
}

// decline is step 5b: the calls the wake declines. It reads the transcript
// again, now that a live worker is stopped, and labels what it finds open;
// preStopWaiting says retask classified the worker as live waiting before the
// stop. A read that fails, or a tail too cut to walk, costs the names and not
// the wake: the calls the first read found are named, and the block says it
// couldn't read the transcript. A stop note that can't be read drops the
// third case of the labelling rule.
func (r *retaskRun) decline(preStopWaiting bool) {
	v := r.v
	post, err := readPendingCallsFunc(r.transcript)
	r.callsUnread = err != nil
	if err != nil {
		r.namesLost = true
		post = r.pending
	}
	ev := labelEvidence{PreStopWaiting: preStopWaiting, PreStopIDs: pendingIDs(r.pending)}
	if note, err := workspace.ReadStopNote(v.Root, v.SessionID); err == nil {
		ev.NotePrior, ev.NoteIDs = note.PriorClass, note.PendingCallIDs
	}
	r.declined = labelDeclined(post, ev)
	r.res.Declined = summarizeDeclined(r.declined)
	r.res.NamesLost = r.namesLost
}

// checkOptionsAndPolicy is step 4 for the CLI: the options Claude Code saved
// with the job must be the launch record's, since the wake re-applies them,
// and the recorded permission mode must be one the worker may keep under
// current policy, since a wake can't give it another.
func (r *retaskRun) checkOptionsAndPolicy(snap *workerSnapshot) (retaskResult, error) {
	v := r.v
	if v.Record == nil {
		return r.refuse(retaskInvalidRecord, "no launch record to check the worker's saved options against")
	}
	opts, err := readSavedOptionsFunc(r.jobsDir, v.SessionID)
	if err != nil {
		return r.refuse(retaskOptionsDrift, "the options Claude Code saved for session %s can't be checked against its launch record (%v)", v.SessionID, err)
	}
	if flag, why := savedOptionsDrift(opts, *v.Record); flag != "" {
		return r.refuse(retaskOptionsDrift, "the options Claude Code saved for session %s differ from its launch record at %s (%s), and a wake re-applies the saved options",
			v.SessionID, flag, why)
	}
	snap.Options = opts

	posture := ""
	if st, err := workspace.LoadState(v.InstancePath); err == nil && st.ClaudePermissions == v.ConfigPosture {
		posture = st.ClaudePermissions
	}
	current, _ := launchplan.DerivePermissionMode("", v.HostMode, posture, v.Spec.Flags)
	recorded := v.Record.PermissionMode
	if mode, kept := launchplan.ModeAtWake(recorded, current); !kept {
		return r.refuse(retaskPolicyTightened, "the worker runs in permission mode %s and current policy gives a new dispatch %s, %s; a wake keeps the recorded mode, so retask won't wake it. Continue its work with a new dispatch",
			displayMode(recorded), displayMode(current), policyAgainst(recorded, current, mode))
	}
	return r.res, nil
}

// waitStopped polls the listing until the row for sessionID, under short,
// shows no pid and no status, or is gone, or the settle bound passes. The
// listing goes through the seam on every poll, so a test that swaps the seam
// is read at each one.
func (r *retaskRun) waitStopped(sessionID, short string) waitResult {
	return waitSessionStopped(r.ctx, listJobRow(sessionID, short), sessionID, short, retaskSettleBound, retaskSettlePoll)
}

// waitJobSettled polls the job state until its state reads done or stopped,
// within the settle bound. When the bound passes it returns the state it last
// read, quoted, or a word for a read that failed.
func (r *retaskRun) waitJobSettled() (string, bool) {
	deadline := time.Now().Add(retaskSettleBound)
	last := "unreadable"
	for {
		js, err := readJobStateChecked(r.jobsDir, r.v.SessionID)
		if err == nil {
			if js.State == "done" || js.State == "stopped" {
				return js.State, true
			}
			last = strconv.Quote(removalpass.SanitizeRemovalGateText(js.State, 40))
		}
		if !time.Now().Before(deadline) || retaskSleep(r.ctx, retaskSettlePoll) != nil {
			return last, false
		}
	}
}

// finalReread is step 7: no other program has the session open, the worker is
// still listed and stopped, nothing else is rooted at the instance, and its
// job state is there, and checkFailed and checkBusyState let the wake go on. It
// returns the session ids rooted at the instance just before the wake.
func (r *retaskRun) finalReread() (map[string]bool, retaskResult, error) {
	v := r.v
	fail := func(state, format string, args ...any) (map[string]bool, retaskResult, error) {
		res, err := r.refuse(state, format, args...)
		return nil, res, err
	}
	rows, err := removalpass.ListClaudeSessionsFunc(r.ctx)
	if err != nil {
		return fail(retaskStateUnknown, "could not list Claude Code's sessions before the wake (%v)%s", err, r.stoppedSuffix())
	}
	if res, err := r.refuseOpenElsewhere(rows); err != nil {
		return nil, res, err
	}
	row, ok := findSessionRow(rows, v.running())
	if !ok {
		return fail(retaskJobEntryGone, "Claude Code stopped listing session %s before the wake; niwa resume %s <prompt> brings it back", v.running(), shellword.Token(r.target))
	}
	if row.Running() || row.ID != v.ShortID {
		return fail(retaskBusy, "session %s is running again, so retask didn't wake it%s", v.running(), r.stoppedSuffix())
	}
	if strays := removalpass.SessionsRootedAtInstance(rows, v.InstancePath, v.running()); len(strays) > 0 {
		return fail(retaskStraySession, "%s; retask doesn't act on an instance holding a session it didn't dispatch, and leaves that session alone%s", strayNames(strays), r.stoppedSuffix())
	}
	js, err := readJobStateChecked(r.jobsDir, v.SessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fail(retaskJobEntryGone, "the job entry of session %s is gone; niwa resume %s <prompt> brings it back", v.SessionID, shellword.Token(r.target))
		}
		return fail(retaskStateUnknown, "the job state of session %s can't be used: %v%s", v.SessionID, err, r.stoppedSuffix())
	}
	// The launch environment was checked before the stop, while a live
	// worker could still write its instance, and so the plugin copies in it.
	// Now that it is stopped, check again what the wake will load.
	if v.Record != nil {
		if err := checkRecordedEnvironmentDirs(verbRetask, r.target, v.InstancePath, *v.Record); err != nil {
			var wr *workerRefusal
			if errors.As(err, &wr) {
				wr.Detail += r.stoppedSuffix()
			}
			res, ferr := r.fail(err)
			return nil, res, ferr
		}
	}
	// Last of these reads, so little time passes between the look for a
	// running process and the wake. The notice, the standing-stop check and the
	// ledger write still come after it, and a process that starts meanwhile
	// isn't seen.
	if res, err := r.checkFailed(js.State); err != nil {
		return nil, res, err
	}
	if res, err := r.checkBusyState(); err != nil {
		return nil, res, err
	}
	before := map[string]bool{v.SessionID: true, v.running(): true}
	for _, x := range removalpass.SessionsRootedAtInstance(rows, v.InstancePath, "") {
		before[x.SessionID] = true
	}
	return before, r.res, nil
}

// settleOutcome is step 9 up to PostCommit: verify, then remove any copy.
func (r *retaskRun) settleOutcome(before map[string]bool, deliverErr error) (retaskResult, error) {
	v := r.v
	state, copies := r.verify(before)
	switch state {
	case "":
		if res, err := r.checkAfterWake(); err != nil {
			return res, err
		}
		// The woken session has answered the calls the stop cut, so the
		// note has nothing left to name. One left behind names only calls
		// that are answered now, which the guard never asks it about.
		_ = workspace.RemoveStopNote(v.Root, v.SessionID)
		r.res.Outcome = retaskDelivered
		r.res.State = ""
		return r.res, nil
	case retaskCopyStarted:
		return r.handleCopies(copies, before)
	default:
		r.res.Outcome = retaskUnconfirmed
		if deliverErr != nil && r.wakeDir != filepath.Clean(v.InstancePath) && r.wakeSaid(deliverErr, claudeNotTrusted) {
			r.res.TurnSaved = true
			return r.refuse(retaskWakeUnconfirmed, "the worker is stopped, and Claude Code refused to start session %s again because it doesn't trust %s. %sTo have it trusted, %s",
				v.SessionID, r.wakeDir, r.savedTaskNote(deliverErr), launchplan.StartDirTrustRemedy(v.InstancePath, r.wakeDir)+".")
		}
		why := "Claude Code didn't show it running"
		if deliverErr != nil {
			why = fmt.Sprintf("the wake reported %v", deliverErr)
		}
		return r.refuse(retaskWakeUnconfirmed, "retask woke session %s but couldn't confirm the same session took the task (%s). %s", v.SessionID, why, r.actedNote())
	}
}

// checkAfterWake reads the options Claude Code saved for the woken session
// and compares them with the launch record, as step 4 does before the stop,
// so the model and the name aren't compared here either. A mismatch stops
// the woken session, so it isn't left running on a permission mode, settings
// or plugin directories niwa didn't launch, and refuses naming the flag,
// never its value. Watch callers, which check no launch record, are not
// checked here.
func (r *retaskRun) checkAfterWake() (retaskResult, error) {
	v := r.v
	if !runsOptionChecks(r.c.Kind, v) || v.Record == nil {
		return r.res, nil
	}
	flag, why := "", ""
	opts, err := readSavedOptionsFunc(r.jobsDir, v.SessionID)
	if err != nil {
		flag, why = "its saved options", fmt.Sprintf("they can't be read after the wake (%v)", err)
	} else {
		flag, why = savedOptionsDrift(opts, *v.Record)
	}
	if flag == "" {
		return r.res, nil
	}
	r.res.Outcome = retaskUnconfirmed
	stopped := "retask stopped it again"
	if err := writeStopNoteFunc(v.Root, seenStopNote(r.transcript, v.SessionID, stopPriorBusy, r.c.Kind, r.pending)); err != nil {
		stopped = fmt.Sprintf("retask couldn't write its stop note (%v), so it didn't stop it; stop it yourself with niwa stop %s", err, shellword.Token(r.target))
	} else if err := stopSessionFunc(r.ctx, v.ShortID); err != nil {
		// A stop command that failed may have stopped the session all the same.
		r.noteSecondStop(false)
		stopped = fmt.Sprintf("retask could not stop it (%v); stop it with niwa stop %s", err, shellword.Token(r.target))
	} else if settled := r.secondStop(); !settled {
		stopped = fmt.Sprintf("retask stopped it, but the stop didn't settle in time; niwa stop %s stops it if it is still running", shellword.Token(r.target))
	}
	return r.refuse(retaskWokeWithDrift, "the wake continued session %s, but the options Claude Code saved for it afterwards differ from its launch record at %s (%s), so %s. Dispatch the work again. %s",
		v.SessionID, flag, why, stopped, r.actedNote())
}

// secondStop waits for the stop checkAfterWake made and notes it. It reports
// whether the stop settled.
func (r *retaskRun) secondStop() (settled bool) {
	settled = r.waitStopped(r.v.running(), r.v.ShortID) != waitTimedOut
	r.noteSecondStop(settled)
	return settled
}

// noteSecondStop notes when the stop checkAfterWake made was, the turn it left
// the transcript on, and whether it was seen to settle.
func (r *retaskRun) noteSecondStop(settled bool) {
	s := &observe.SecondStop{At: time.Now(), Settled: settled}
	s.TurnID, _ = sources.ReadLastTurnID(r.transcript)
	r.res.SecondStop = s
}

// handleCopies removes the copies the wake started and ends the run:
// copy-started when every copy is gone, copy-left with the commands that
// remove the rest by hand when one couldn't be removed, and copy-kept when the
// only ones still there hold unsaved work or couldn't be checked for it. Each
// of them also names the job directory a removed copy left behind. A session
// listed under the worker's own short id is copy-left too, and is never named
// by that id as one to remove: the id is the worker's job entry's.
func (r *retaskRun) handleCopies(copies []removalpass.ClaudeSessionRow, before map[string]bool) (retaskResult, error) {
	v := r.v
	// A copy's saved options are read before any removal, which deletes its
	// job entry.
	lost := r.lostFlags(copies)
	var left []removalpass.ClaudeSessionRow
	var reasons []string
	var kept []*keptSession
	var dirsLeft []string
	var taken []removalpass.ClaudeSessionRow
	for _, cp := range copies {
		gone, why, k := r.removeCopy(cp, before)
		switch {
		case gone && k != nil:
			dirsLeft = append(dirsLeft, k.dirLeft)
		case gone:
		case k != nil:
			kept = append(kept, k)
		case cp.ID == v.ShortID:
			taken = append(taken, cp)
		default:
			left = append(left, cp)
			reasons = append(reasons, why)
		}
	}
	r.res.CopyID = copyHandle(copies[0])
	r.res.CopyDirLeft = strings.Join(dirsLeft, ". ")
	dirsNote := ""
	if len(dirsLeft) > 0 {
		dirsNote = " " + r.res.CopyDirLeft + "."
	}
	lostNote := ""
	if len(lost) > 0 {
		lostNote = fmt.Sprintf(" The copy saved its launch without %s (or with another value), so it doesn't run as the worker does.", joinWords(lost))
	}
	if len(left) == 0 && len(kept) == 0 && len(taken) == 0 {
		r.res.Outcome = retaskCopyRemoved
		return r.refuse(retaskCopyStarted, "Claude Code started a copy of session %s, short id %s, instead of continuing it, and retask removed the copy.%s %s%s %s",
			v.SessionID, copyHandle(copies[0]), dirsNote, r.copyStartedNote(), lostNote, r.actedNote())
	}
	r.res.Outcome = retaskUnconfirmed
	if len(taken) > 0 {
		return r.shortIDTaken(taken[0], left, kept, lostNote, dirsNote)
	}
	if len(left) == 0 {
		r.res.CopyID = kept[0].short
		res, err := r.refuse(retaskCopyKept, "Claude Code started a copy of session %s instead of continuing it.%s%s%s %s While a kept copy is still there, niwa retask refuses the worker with %s. %s",
			v.SessionID, keptNotes(kept), dirsNote, lostNote, r.copyStartedNote(), retaskStraySession, r.actedNote())
		return res, withKept(err, kept)
	}
	// The copy to remove by hand, never one kept for the work it holds.
	r.res.CopyID = copyHandle(left[0])
	var lines strings.Builder
	for _, cp := range left {
		h := copyHandle(cp)
		fmt.Fprintf(&lines, "\nshort id %s", h)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Claude Code started a copy of session %s instead of continuing it, and retask could not remove it (%s).", v.SessionID, strings.Join(reasons, "; "))
	b.WriteString(lostNote)
	b.WriteString(" No niwa command reaches a copy, which has no session record, so a person stops and removes it in Claude Code:")
	b.WriteString(lines.String())
	if len(kept) > 0 {
		fmt.Fprintf(&b, "\nAnother copy is still there because of what it may hold:%s", keptNotes(kept))
	}
	if len(dirsLeft) > 0 {
		fmt.Fprintf(&b, "\nAnother copy is removed.%s", dirsNote)
	}
	fmt.Fprintf(&b, "\n%s %s", r.stoppedNote(), r.actedNote())
	res, err := r.refuse(retaskCopyLeft, "%s", b.String())
	return res, withKept(err, kept)
}

// shortIDTaken ends a run whose wake left another session listed under the
// worker's own short id. It gives no id to remove by: the short id names the
// worker's job entry, and the result carries no CopyID for the same reason.
// Any other copy still there is named after it.
func (r *retaskRun) shortIDTaken(cp removalpass.ClaudeSessionRow, left []removalpass.ClaudeSessionRow, kept []*keptSession, lostNote, dirsNote string) (retaskResult, error) {
	v := r.v
	r.res.CopyID = ""
	id := "another session"
	if workspace.ValidSessionID(cp.SessionID) {
		id = "session " + cp.SessionID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Claude Code started a copy of session %s instead of continuing it, and lists the copy, %s, under the worker's own short id %s. retask left it alone, since a stop or a removal by that short id would reach the worker's own job entry.%s While Claude Code lists it there, niwa retask refuses the worker with %s; a person looks at both sessions in Claude Code before stopping or removing anything.",
		v.SessionID, id, v.ShortID, lostNote, retaskStateUnknown)
	if len(left) > 0 {
		b.WriteString(" retask could not remove another copy either; a person stops and removes that one in Claude Code:")
		for _, x := range left {
			fmt.Fprintf(&b, "\nshort id %s", copyHandle(x))
		}
	}
	if len(kept) > 0 {
		fmt.Fprintf(&b, "\nAnother copy is still there because of what it may hold:%s", keptNotes(kept))
	}
	fmt.Fprintf(&b, "%s %s", dirsNote, r.actedNote())
	res, err := r.refuse(retaskCopyLeft, "%s", b.String())
	return res, withKept(err, kept)
}

// keptNotes says of each kept copy which it is, why it was left in place, how
// to save what it holds and how to remove it afterwards.
func keptNotes(kept []*keptSession) string {
	var b strings.Builder
	for _, k := range kept {
		did := fmt.Sprintf("retask stopped the copy with short id %s and left it in place", k.short)
		if k.ended {
			did = fmt.Sprintf("the copy with short id %s had already stopped, and retask left it in place", k.short)
		}
		fmt.Fprintf(&b, " %s, because %s. %s", did, k.why(), k.wayOut())
	}
	return b.String()
}

// lostFlags names the flags among --permission-mode, --name, --model and
// --settings that the worker saved and a copy lacks or holds with another
// value. A read that fails costs the names, quietly.
func (r *retaskRun) lostFlags(copies []removalpass.ClaudeSessionRow) []string {
	target := savedFlagValues(r.targetOpts)
	if len(target) == 0 {
		return nil
	}
	lost := map[string]bool{}
	for _, cp := range copies {
		if !workspace.ValidSessionID(cp.SessionID) {
			continue
		}
		opts, err := readSavedOptionsFunc(r.jobsDir, cp.SessionID)
		if err != nil {
			continue
		}
		got := savedFlagValues(opts)
		for name, want := range target {
			if have, ok := got[name]; !ok || have != want {
				lost[name] = true
			}
		}
	}
	var names []string
	for _, name := range retaskCheckedOptions {
		if lost[name] {
			names = append(names, name)
		}
	}
	return names
}

// savedFlagValues reads the checked flags and their values from saved
// options, "--flag value" and "--flag=value" alike.
func savedFlagValues(opts []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if !slices.Contains(retaskCheckedOptions, name) {
			continue
		}
		if !joined {
			if i+1 >= len(opts) {
				break
			}
			i++
			value = opts[i]
		}
		out[name] = value
	}
	return out
}

// joinWords renders names as "a", "a and b" or "a, b and c".
func joinWords(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// verify polls the listing after the wake. A new session rooted at the
// instance under another short id than the worker's is a copy, at once,
// whatever the mapped row shows. One under the worker's own short id is a copy
// only when it still stands as the bound passes: Claude Code can briefly list
// a waking session under another session id, as seen on 2.1.358 (niwa#1929).
// Until then the mapped row may be missing. When both kinds are listed, both
// are returned, since the wait isn't over for the second. With no new session,
// the mapped row running is delivered; the mapped row gone, or the bound
// passing, is unconfirmed. A listing that can't be read changes nothing: the
// last one read stands. It returns "" when delivered.
func (r *retaskRun) verify(before map[string]bool) (string, []removalpass.ClaudeSessionRow) {
	v := r.v
	deadline := time.Now().Add(retaskVerifyBound)
	// ownShort holds the new sessions the last listing showed under the
	// worker's own short id.
	var ownShort []removalpass.ClaudeSessionRow
	for {
		if rows, err := removalpass.ListClaudeSessionsFunc(r.ctx); err == nil {
			ownShort = nil
			var copies []removalpass.ClaudeSessionRow
			for _, x := range removalpass.SessionsRootedAtInstance(rows, v.InstancePath, v.running()) {
				if !before[x.SessionID] {
					copies = append(copies, x)
					if x.ID == v.ShortID {
						ownShort = append(ownShort, x)
					}
				}
			}
			if len(copies) > len(ownShort) {
				return retaskCopyStarted, copies
			}
			if len(ownShort) == 0 {
				row, ok := findSessionRow(rows, v.running())
				if !ok {
					return retaskWakeUnconfirmed, nil
				}
				if row.Running() && row.ID == v.ShortID {
					return "", nil
				}
			}
		}
		if !time.Now().Before(deadline) {
			if len(ownShort) > 0 {
				return retaskCopyStarted, ownShort
			}
			return retaskWakeUnconfirmed, nil
		}
		if retaskSleep(r.ctx, retaskVerifyPoll) != nil {
			return retaskWakeUnconfirmed, nil
		}
	}
}

// removeCopy removes a copy the wake started, only when all six hold: its
// ids pass niwa's validators; a fresh listing taken just before the removal
// still lists it; its working directory is inside the instance; it isn't the
// worker's own session; it isn't listed under the worker's own short id; and
// it wasn't rooted at the instance before the wake.
// A copy that is running is stopped first, and each process it was listed
// with before the stop left to exit. Its job directory, which the removal
// deletes, is then judged as the other removals judge one, and a copy whose
// directory holds unsaved work or can't be checked, or whose process no
// listing showed, is kept. It reports whether the copy is gone, why it was
// left, or the kept copy. A copy that is gone comes with a keptSession when its
// job directory stayed (removedDirLeft).
func (r *retaskRun) removeCopy(cp removalpass.ClaudeSessionRow, before map[string]bool) (bool, string, *keptSession) {
	v := r.v
	// unjudged leaves the copy before anything looked at its job directory.
	unjudged := func(why string) (bool, string, *keptSession) { return false, why + lookFirst, nil }
	if !safeRetaskHandle(cp.ID) || !workspace.ValidSessionID(cp.SessionID) {
		return unjudged("Claude Code reported it under an id niwa won't pass to a command")
	}
	if cp.SessionID == v.SessionID || cp.SessionID == v.running() {
		return false, "it is the worker's own session", nil
	}
	// The branch can be listed under the worker's own short id (niwa#728),
	// where a stop or a removal by that id reaches the worker's job entry.
	if cp.ID == v.ShortID {
		return false, "it is listed under the worker's own short id", nil
	}
	if before[cp.SessionID] {
		return unjudged("it was rooted at the instance before the wake")
	}
	// Read from the first sight of the copy: one that stops by itself before
	// the listing below shows no pid there, and can still be writing.
	var procs []workerProcess
	if p := observeExtraProcess(cp.PID); p.pid > 0 {
		procs = append(procs, p)
	}
	rows, err := removalpass.ListClaudeSessionsFunc(r.ctx)
	if err != nil {
		return unjudged("Claude Code's sessions could not be listed again")
	}
	fresh, ok := findSessionRow(rows, cp.SessionID)
	if !ok || fresh.ID != cp.ID {
		return unjudged("Claude Code no longer lists it as it did")
	}
	// A copy running with no pid is in a process no listing has shown, even
	// when cp's pid is known: that process may have exited since.
	unseen := cp.PID == 0 || fresh.PID == 0 && fresh.Running()
	if unseen {
		if fresh, ok = sightExtraProcess(r.ctx, fresh); !ok {
			return unjudged("Claude Code no longer lists it as it did")
		}
	}
	if !rootedAt(fresh.Cwd, v.InstancePath) {
		return unjudged("its working directory is outside the instance")
	}
	listed, stopped := true, false
	var dirLeft *keptSession
	// afterRemoval is why the copy was left once claude rm ran.
	afterRemoval := func(why string) (bool, string, *keptSession) {
		if dirLeft != nil {
			why += "; " + dirLeft.found[0]
		}
		return false, why, nil
	}
	keep := func(k *keptSession) (bool, string, *keptSession) {
		k.ended = !stopped
		return false, "", k
	}
	if fresh.Running() {
		// Read before the stop: the stopped row no longer shows the pid. It
		// can be another process than the first sight's, which may not have
		// exited yet, so both are waited on.
		if p := observeExtraProcess(fresh.PID); p.pid > 0 {
			procs = append(procs, p)
		}
		if err := stopSessionFunc(r.ctx, cp.ID); err != nil {
			return unjudged("Claude Code's stop failed on it")
		}
		stopped = true
		switch r.waitStopped(cp.SessionID, cp.ID) {
		case waitTimedOut:
			return unjudged("its stop didn't settle")
		case waitGone:
			listed = false
		}
	}
	if listed {
		if unseen && fresh.PID == 0 {
			return keep(unseenSession(r.ctx, fresh))
		}
		if kept := waitExtraExited(r.ctx, fresh, procs...); kept != nil {
			return keep(kept)
		}
		kept, err := judgeExtraSession(r.ctx, v.Root, v.InstancePath, fresh)
		if kept != nil {
			return keep(kept)
		}
		if err != nil {
			return false, copyVetRefused(err.Error()), nil
		}
		if out, err := removalpass.RemoveClaudeSessionFunc(removalpass.WithRemovalSession(r.ctx, cp.SessionID), cp.ID); err != nil {
			if kept := inUseSession(r.ctx, cp.ID, err); kept != nil {
				return keep(kept)
			}
			dirLeft = removedDirLeft(cp.ID, err)
			// The vet's failure, which made no call, names the path; a call
			// that failed gives Claude Code's message.
			var vet *removal.VetError
			if errors.As(err, &vet) {
				return false, copyVetRefused(removalpass.FirstLine(out, err)), nil
			}
			if dirLeft == nil {
				return false, claudeRemovalFailed(err), nil
			}
		}
	}
	rows, err = removalpass.ListClaudeSessionsFunc(r.ctx)
	if err != nil {
		if !listed {
			return unjudged("Claude Code's sessions could not be listed after its stop")
		}
		return afterRemoval("Claude Code's sessions could not be listed after its removal")
	}
	if _, still := findSessionRow(rows, cp.SessionID); still {
		if !listed {
			// It left the listing after the stop, so nothing was removed.
			return unjudged("Claude Code listed it differently after the stop, so niwa didn't remove it")
		}
		return afterRemoval("Claude Code still lists it after its removal")
	}
	return true, "", dirLeft
}

// copyVetRefused is why a copy whose job directory failed its vet with reason
// was left. The check for unsaved work reads only a directory that passed, so
// the text says nobody looked for any.
func copyVetRefused(reason string) string {
	return "niwa's check before asking Claude Code to remove it refused it, since niwa removes only a job no one else could have written into: " +
		removal.ScrubEvidence(reason, 400) + lookFirst
}

// stoppedNote is what a run that may have stopped the worker says about it.
func (r *retaskRun) stoppedNote() string {
	note := "The worker may have been left stopped; it stays resumable with another niwa retask."
	if r.v.Mapping != nil && r.v.Mapping.KeepAlive {
		note += " Its keep-alive self-wake is silent until the next wake."
	}
	return note
}

// copyStartedNote is what a removed copy leaves: the worker itself wasn't
// continued, so it is stopped, and retask wakes a stopped worker in place.
// Resuming it with claude --bg --resume instead would skip retask's checks.
func (r *retaskRun) copyStartedNote() string {
	note := fmt.Sprintf("The worker itself is left stopped; niwa retask %s <prompt> wakes it in place.", shellword.Token(r.target))
	if r.v.Mapping != nil && r.v.Mapping.KeepAlive {
		note += " Its keep-alive self-wake is silent until the next wake."
	}
	return note
}

// stoppedSuffix is stoppedNote for a refusal after the stop, "" before it.
func (r *retaskRun) stoppedSuffix() string {
	if !r.res.Stopped {
		return ""
	}
	return ". " + r.stoppedNote()
}

// callsUnreadNote is what a refusal after the stop says when the last read of
// the session's open calls failed. A run that goes on to the wake says it in
// its names lost line instead.
const callsUnreadNote = "niwa couldn't read which tool calls the session had open, so a call that was waiting on a person may have been cut."

// sayCallsUnread adds callsUnreadNote to err when retask stopped the worker
// without being able to read its open calls. Every refusal after the stop
// passes through here, so none of them leaves it out.
func (r *retaskRun) sayCallsUnread(err error) {
	var wr *workerRefusal
	if !r.res.Stopped || !r.callsUnread || !errors.As(err, &wr) {
		return
	}
	wr.Detail = strings.TrimSuffix(wr.Detail, ".") + ". " + callsUnreadNote
	if wr.DocDetail != "" {
		wr.DocDetail = strings.TrimSuffix(wr.DocDetail, ".") + ". " + callsUnreadNote
	}
}

// wakeSaid reports whether Claude Code printed words on a wake that failed with
// deliverErr, which has them as printed; wakeOut has them scrubbed.
func (r *retaskRun) wakeSaid(deliverErr error, words string) bool {
	return strings.Contains(childoutput.Text(deliverErr), words) || strings.Contains(r.wakeOut.String(), words)
}

// savedTaskNote is what a run whose wake Claude Code refused says about the
// task when Claude Code printed that it saved it, else "".
func (r *retaskRun) savedTaskNote(deliverErr error) string {
	if !r.wakeSaid(deliverErr, claudeSavedTask) {
		return ""
	}
	return "Claude Code reported saving the task to deliver when the session next starts, so sending it again could deliver it twice. "
}

// actedNote is what a run whose wake ran says about the prompt.
func (r *retaskRun) actedNote() string {
	return fmt.Sprintf("The prompt may already have been acted on: check niwa sessions %s --last-message before sending it again.", shellword.Token(r.target))
}

// findSessionRow returns the listing row for sessionID.
func findSessionRow(rows []removalpass.ClaudeSessionRow, sessionID string) (removalpass.ClaudeSessionRow, bool) {
	for _, x := range rows {
		if x.SessionID == sessionID {
			return x, true
		}
	}
	return removalpass.ClaudeSessionRow{}, false
}

// rootedAt reports whether cwd, made canonical, is the instance or lies
// under it at a separator boundary: the rule removalpass.SessionsRootedAtInstance uses.
func rootedAt(cwd, instancePath string) bool {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return false
	}
	return removalpass.PathWithin(workspace.CanonicalPath(cwd), workspace.CanonicalPath(instancePath))
}

// copyHandle is a copy's short id as a message prints it.
func copyHandle(cp removalpass.ClaudeSessionRow) string {
	if safeRetaskHandle(cp.ID) {
		return cp.ID
	}
	return "<its short id in Claude Code's agent view>"
}

// strayNames names the stray sessions by short id.
func strayNames(strays []removalpass.ClaudeSessionRow) string {
	names := make([]string, 0, len(strays))
	for _, s := range strays {
		if safeRetaskHandle(s.ID) {
			names = append(names, s.ID)
		} else {
			names = append(names, "one Claude Code lists under an unusable id")
		}
	}
	return fmt.Sprintf("another Claude Code session is rooted in the instance (%s)", strings.Join(names, ", "))
}

func agentNameOf(v workerView) string {
	if v.Spec.Binary != "" {
		return v.Spec.Binary
	}
	return "worker's"
}

// retaskSleep waits d, or until ctx is done.
func retaskSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// realRetaskClaudeVersion runs `<bin> --version`.
func realRetaskClaudeVersion(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, removalpass.ClaudeListTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	return string(out), err
}

// claudeVersionRe reads the build from `claude --version`, which prints
// "<major>.<minor>.<patch> (Claude Code)".
var claudeVersionRe = regexp.MustCompile(`^\s*(\d{1,6})\.(\d{1,6})\.(\d{1,6})(?:\s|$)`)

// parseClaudeVersion reads a build number, or reports it can't.
func parseClaudeVersion(out string) ([3]int, bool) {
	m := claudeVersionRe.FindStringSubmatch(out)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

// versionBefore reports whether a is an older build than b.
func versionBefore(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// The saved options a wake re-applies.
//
// retaskCheckedOptions are the value-taking flags a launch saves, each at
// most once. Two of them, --permission-mode and --settings, are compared
// with the launch record: each must be present exactly when the record has a
// value, and equal to it. --model and --name aren't compared. A person can switch a
// session's model or rename it after launch, and a wake re-applies the saved
// name and carries the saved model (see checkSavedModel), whatever the record
// says. A switch Claude Code didn't save is only reported (model_difference.go).
//
// retaskAllowedSavedOptions are the other flags a dispatch, or a resume of
// one, can leave in a worker's saved options, with whether each takes a
// value: --bg (the launch's leading argument), --agent (the subagent type
// dispatch forwards) and --resume (a worker niwa resume brought back). They
// aren't compared, since the record doesn't hold them, but any flag on
// neither list, and other than retaskPluginDirOption, refuses: a wake would
// re-apply something niwa never launched.
var (
	retaskCheckedOptions      = []string{"--permission-mode", "--name", "--model", "--settings"}
	retaskAllowedSavedOptions = map[string]bool{
		"--bg":     false,
		"--agent":  true,
		"--resume": true,
	}
)

// retaskPluginDirOption is the one saved option a launch can carry more than
// once: a dispatch with --environment passes one per plugin directory. Its
// values are compared with the record's plugin directories as a list, in
// order.
const retaskPluginDirOption = "--plugin-dir"

// retaskOptionNameRe is the shape a flag name must have to be printed in a
// refusal.
var retaskOptionNameRe = regexp.MustCompile(`^--[a-z0-9-]+$`)

// savedOptionsDrift compares the saved options with the launch record and
// returns the flag where they differ and why, or "" when they agree. Both
// "--flag value" and "--flag=value" are read. It never returns a value, since
// the settings document carries environment values. A saved --model or
// --name is read for its shape but never compared: a value that differs from
// the record, or one the record has none for, is the session's current
// setup, not drift.
func savedOptionsDrift(opts []string, rec workspace.LaunchRecord) (string, string) {
	saved := map[string]string{}
	var pluginDirs []string
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if !retaskOptionNameRe.MatchString(name) {
			return "an unrecognized option", "not a flag retask knows"
		}
		if name == retaskPluginDirOption {
			if !joined {
				if i+1 >= len(opts) {
					return name, "it has no value"
				}
				i++
				value = opts[i]
			}
			pluginDirs = append(pluginDirs, value)
			continue
		}
		checked := slices.Contains(retaskCheckedOptions, name)
		takesValue, allowed := retaskAllowedSavedOptions[name]
		if !checked && !allowed {
			return name, "not a flag niwa launches a worker with"
		}
		if checked {
			takesValue = true
		}
		switch {
		case takesValue && !joined:
			if i+1 >= len(opts) {
				return name, "it has no value"
			}
			i++
			value = opts[i]
		case !takesValue && joined:
			return name, "it takes no value"
		}
		if checked {
			if _, dup := saved[name]; dup {
				return name, "it is saved more than once"
			}
			saved[name] = value
		}
	}
	for _, f := range []struct{ name, recorded string }{
		{"--permission-mode", rec.PermissionMode},
		{"--settings", rec.Settings},
	} {
		value, ok := saved[f.name]
		switch {
		case ok && f.recorded == "":
			return f.name, "saved, but the record has none"
		case !ok && f.recorded != "":
			return f.name, "recorded, but not saved"
		case !ok:
		case f.name == "--settings":
			if !sameJSONDocument(value, f.recorded) {
				return f.name, "the saved document isn't the recorded one"
			}
		case value != f.recorded:
			return f.name, "the saved value isn't the recorded one"
		}
	}
	recordedDirs := launchplan.RecordedPluginDirs(rec)
	switch {
	case slices.Equal(pluginDirs, recordedDirs):
	case len(recordedDirs) == 0:
		return retaskPluginDirOption, "saved, but the record has none"
	case len(pluginDirs) == 0:
		return retaskPluginDirOption, "recorded, but not saved"
	default:
		return retaskPluginDirOption, "the saved directories aren't the recorded ones, in the recorded order"
	}
	return "", ""
}

// sameJSONDocument reports whether two settings documents hold the same
// JSON value, or, when either doesn't parse, the same bytes.
func sameJSONDocument(a, b string) bool {
	var av, bv any
	if json.Unmarshal([]byte(a), &av) != nil || json.Unmarshal([]byte(b), &bv) != nil {
		return a == b
	}
	return reflect.DeepEqual(av, bv)
}
