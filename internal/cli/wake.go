package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(wakeCmd)
	wakeCmd.AddCommand(wakeRunCmd)
	wakeCmd.AddCommand(wakeOnCmd)
	wakeCmd.AddCommand(wakeOffCmd)
	wakeCmd.AddCommand(wakeLogCmd)
	wakeCmd.AddCommand(wakeStatusCmd)
}

// wakePassBudget bounds the time one pass spends running the workspaces'
// waits commands.
const wakePassBudget = 60 * time.Second

var wakeCmd = &cobra.Command{
	Use:   "wake",
	Short: "Give dispatched sessions whose koto wait came true their next turn",
	Long: `Give dispatched sessions whose koto wait came true their next turn.

A dispatched session that declared a koto wait and then stopped is woken
once an item of that wait is met, with a fixed turn naming the wait and
what came true. niwa reads the wait only through the workspace's
[session.answers.waits] command; it never runs koto itself.

The wake pass is off on every host until a person runs niwa wake on.`,
}

var wakeRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Run one wake pass",
	Long: `Run one wake pass over the dispatched sessions and niwa watch reviews of every
registered workspace.

For each session the pass asks the workspace's [session.answers.waits]
command for its koto wait. A stopped session whose wait is in effect with a
met item gets one turn through niwa retask's path, once per wait: the
session's wake record, under ~/.niwa/wake/sessions/, says which wait was
woken, and a later pass sends nothing more for it. A session whose
instance lock another command or program holds, one whose wait can't be read, and
one another program has open (open-elsewhere) are left as they are; a later
pass tries again.

The pass never stops a live idle or busy session. One live and idle with a
met item is held, with reason running, and sent nothing; once its process
ends the next pass wakes it as any stopped session. Held running for the
same wait for six minutes, three of the pass's two-minute intervals, it is
marked running-overdue, and a person is alerted. A session busy mid-turn is
refused and nothing is held.

A session whose turn is over but that a background shell or a Monitor keeps
up is listed busy by Claude Code. When its listing, job state and
transcript all say the turn is over and only such tasks are left, it is
held, with reason kept-up, and never stopped, since the stop would kill the
task; once its process ends the next pass wakes it. Held kept-up for the
same wait for six minutes it is marked kept-up-overdue, and a person is
alerted. A niwa watch review kept up this way is refused, not held.

The one live session the pass stops is one waiting on a question dialog
whose need was settled elsewhere, and only on a host a person armed with
niwa observe arm. Every open call must be an AskUserQuestion carrying a
[need <identity>] tag, the wait's met need items must name every need
tagged, the workspace's needs read, when one is configured, must not list
one of them as non-blocking, and no PermissionRequest hook in the session's
plugin directories may own its dialogs. The pass then stops the session
through retask's path and sends the same turn a stopped session gets. On a
host not armed the session is held, with reason not-armed, and while its
wait holds a task item that hasn't ended it is held own-task, since the
stop would end the task. Any other session waiting on a person, a
permission prompt or a plan dialog among them, is refused and nothing is
held, and so is a niwa watch review waiting on any dialog.

The pass reads niwa watch reviews too, found through their watch mappings
and the record niwa watch staged for each. A stopped review whose wait has a
met item gets its turn as a session does, once the checks of a review's
follow-up pass. It is held head-moved when its pull request's head is past
the commit it was dispatched for, since niwa watch continues it there,
held pull-closed when its pull request is merged or closed, and held
invalid-record, no-session-id, options-drift or settings-drift when it no
longer matches what it was staged with; the hold goes on the first pass
that finds it does. A pass that reads nothing from GitHub, because the last
one did under 120 seconds ago, leaves a review for a later pass.

The pass reads every session's wait first, then hands every due wake to
retask's path, at most eight at the same time and never two at once for
sessions of one instance, so each hold is recorded with its own reason. At
most eight wakes are sent a pass: a wake takes a send just before it
claims, so a held wake takes none. A session deferred by the last pass goes
first, then the earliest met time item, and the sends go in that order. A
wake never waits for its send under the instance lock: while an earlier
wake hasn't settled, it lets the lock go, waits, and runs again from the
start, at most three times and 60 seconds in all; past that it takes any
send left. A wake that finds all eight sends taken is logged deferred,
reason pass-full, and sent first by the next pass.

After every wake is delivered, outside every instance lock, the pass alerts
a person over the route niwa observe alert set keeps, once per session,
kind and key, for a session running-overdue, kept-up-overdue, attached-overdue
or attach-unknown-overdue, a wake lost
(outcome-lost) and a session at the wake limit. With the switch off only a
lost wake's alert goes out, since that wake was claimed while the switch was
on; the others wait for niwa wake on. The alert always withholds text: it names
the short session id, the host, the wait id and the kind. A send that ends
unreachable or timed-out is tried again on the next pass, up to three tries;
any other fault isn't. With no route set nothing is sent or marked. The
marks live under ~/.niwa/wake/alerts/, and a pass on a host whose files
can't be locked sends no alert.

A due wake is held, and nothing sent, when the session's unit is marked
over (unit-over), somebody stopped it with niwa stop and nobody has taken it
up again since (stopped-on-purpose), somebody stopped it that way and niwa
can't tell whether anybody has (release-unknown), it has been woken 10 times since a person
last typed in it (wake-limit), or a person typed in it within the last 15
minutes, or may have, in an entry niwa can't count (quiet-period). These are
read before the switch, so turning the switch on releases none of them; niwa
wake status says what does.

With the switch off (niwa wake on was never run, or niwa wake off was), a
due wake is recorded held, with reason switch-off, and nothing is sent; the
first pass after niwa wake on sends it. A wake a run claimed and never
settled, because the run died, is marked spent and logged outcome-lost, and
is never sent. Each outcome is a line of niwa wake log; a refusal or hold
met again with the same wait and reason isn't logged again.

A checks item, which koto reads as unknown, is decided here from GitHub:
it is met once every check it names has finished on its pull request, or
the pull request is merged or closed. The name *, alone, stands for every
check on the pull request. Only a ref of exactly
https://github.com/<owner>/<repo>/pull/<n> in a repository the workspace
declares is read, with the token GITHUB_TOKEN, GH_TOKEN or gh auth token
gives. The forge is read only when the last pass that read it started 120
seconds ago or more, for at most 10 pull requests and 30 GitHub requests a
pass, with 10 seconds a request, and not at all while its last answer left
under 20% of the rate limit before the reset. A pass that can't keep that
spacing, because ~/.niwa/wake/forge.json can't be read or written or this
host's files can't be locked, reads nothing from GitHub. An item that can't
be read is logged unknown, with a reason, and wakes nothing.

Only one pass runs on a host at a time: a pass started while another holds
~/.niwa/wake/pass.lock says so, reads nothing and exits 0.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		return runWakePass(ctx, home, cmd.OutOrStdout())
	},
}

var wakeOnCmd = &cobra.Command{
	Use:   "on",
	Short: "Turn the wake pass on for this host",
	Long: `Turn the wake pass on for this host.

Turning it on is a person's decision: from then on niwa sends dispatched
sessions a turn of its own when their koto wait comes true. A session that
has ended is started again with its turn; one that is up but idle, with no
dialog open, nothing in the background, no message queued and no person's
turn in the last 15 minutes, is stopped and resumed with it, the way niwa
retask does it. A session with a terminal attached is never stopped: niwa
holds its turn until the terminal is gone. on shows these terms before it
asks for the code, and the
marker records which terms were accepted: a marker written under older
terms still wakes ended sessions but stops no running one. on refuses,
writing nothing, unless niwa places its caller as a person at a terminal,
outside every agent session. It shows a code on the controlling terminal
and goes on only once you type it, then writes ~/.niwa/wake/on, readable by
you only, naming your operating-system user, the principal niwa's global
config declares, and that niwa placed you as a person. A marker that
doesn't record a person reads as off.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		place := wakeOnPlace()
		if err := wakeOnRefusalFor(place); err != nil {
			return err
		}
		by, err := wakeOnBy()
		if err != nil {
			return err
		}
		by.Attribution = place
		s, err := wake.TurnOn(home, by, confirmWakeOn, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "the wake pass is on for this host since %s\n", s.OnAt.Format(time.RFC3339))
		return nil
	},
}

var wakeOffCmd = &cobra.Command{
	Use:   "off",
	Short: "Turn the wake pass off for this host",
	Long: `Turn the wake pass off for this host.

off removes ~/.niwa/wake/on. Unlike on, it is open to every caller, an
agent session included, since turning the pass off only leaves sessions
where they are.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		if err := wake.TurnOff(home); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "the wake pass is off for this host")
		return nil
	},
}

var wakeLogCmd = &cobra.Command{
	Use:   "log",
	Short: "Print the wake log",
	Long: `Print the wake log, ~/.niwa/wake/log.jsonl: one niwa.wake.log/v1 JSON
object per line, oldest first, with at, event, wait_id, session_id,
workspace, reason, met and outcome.

The events are held, delivered, sent-unconfirmed, refused, outcome-lost,
cant-tell, unknown, deferred and alerted. A deferred line is a due wake the
pass didn't send because it had sent its eight, with reason pass-full; the
next pass sends it first. An alerted line is one try of an alert to a
person: its reason is the alert's kind (outcome-lost, wake-limit,
running-overdue, kept-up-overdue, attached-overdue or attach-unknown-overdue)
and its outcome is sent or the fault the try ended with,
and it never names the route's URL or token. An unknown line is a
session the pass didn't wake while a checks item of its wait couldn't be
read; its reason is one word, such as repo-outside-workspace, no-token or
rate-limited, and the same wait and reason aren't logged again.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		entries, err := wake.ReadLog(home)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		for _, e := range entries {
			if err := enc.Encode(e); err != nil {
				return err
			}
		}
		return nil
	},
}

var wakeStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the wake switch and each dispatched session's wake state",
	Long: `Show whether the wake pass is on for this host, who turned it on and
when, and one line for each session that has a wake record:
its state (held, claimed, delivered, sent-unconfirmed, spent, or unknown
when the record can't be read), the reason, the wait and since when.

A held line says what releases the hold: switch-off is sent by the first
pass after a person runs niwa wake on; running says the session is still
running and is woken once its process ends; running-overdue says what the
owner can do (look at the session and end what keeps it running or let it
go on, send the turn by hand with niwa retask, which stops the session and
kills its background work, or end it with niwa stop); kept-up says the
session's turn is over, a background shell or Monitor keeps it up, and it
is woken once its process ends; kept-up-overdue says the same choices as
running-overdue, with ending the background task if it is done; attached says
a terminal is attached and the turn is sent once it closes; attach-unknown says
niwa can't tell whether one is, and what it read; their overdue forms say
the same and that ending or retasking the session would lose anything typed
into an attached terminal; quiet-period gives
the time the quiet period ends; stopped-on-purpose and release-unknown are
released by a turn a person types in the session, niwa retask or niwa resume;
wake-limit is released by a person's next turn in the session; for unit-over the
removal takes the unit; not-armed says the need the session's question
dialog asks is settled, that the dialog can be answered or dismissed by
hand, and that niwa observe arm lets the pass clear it; own-task names the
task that keeps the hold and says the hold is released when that task ends;
head-moved says the session is a niwa watch review whose pull request has a
new head, where niwa watch continues it; pull-closed says its pull request
is merged or closed, so the review can be dismissed; and invalid-record,
no-session-id, options-drift and settings-drift say a niwa watch review no
longer matches what it was staged with, and what puts that right. A spent
outcome-lost line says niwa retask delivers the lost turn.

A running-overdue, kept-up-overdue, attached-overdue, attach-unknown-overdue,
wake-limit or outcome-lost line then
says how its alert to a person stands: alert sent at a time; alert failed
with the fault, and isn't tried again; alert to be tried again, with the
tries made of 3 and the fault; no alert sent because the wake pass is off
on this host (never for outcome-lost); no alert sent because no alert route
is set; or alert not sent
yet, the next pass sends it. When the session's alert marks can't be read
it says niwa can't tell whether the alert was sent.

Then one line for each dispatched session whose last wake log line is
unknown: a checks item of its wait niwa couldn't read, the reason word,
the wait and since when. And one line for each whose last wake log line
is refused or deferred and newer than its wake record, or that has no
record: the event, the reason word, the wait and when.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		return printWakeStatus(home, cmd.OutOrStdout(), cmd.ErrOrStderr())
	},
}

// printWakeStatus writes the switch line and one line per dispatched session
// with a wake record.
func printWakeStatus(home string, out, errOut io.Writer) error {
	s, err := wake.ReadSwitch(home)
	switch {
	case err == nil:
		by := safeText(s.OnBy.User)
		if s.OnBy.Principal != "" {
			by += " (principal " + safeText(s.OnBy.Principal) + ")"
		}
		fmt.Fprintf(out, "switch: on, turned on by %s at %s\n", by, s.OnAt.UTC().Format(time.RFC3339))
		if !s.StopsIdle() {
			fmt.Fprintln(out, "switch: on under older terms, which don't let niwa stop an idle session; ended sessions are still woken; run niwa wake on again to accept the current terms")
		} else if _, b := wake.StopsAllowed(home, s); b != nil {
			fmt.Fprintln(out, stopsBlockedStatus(b))
		}
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "switch: off; nobody has turned the wake pass on for this host")
	default:
		fmt.Fprintf(out, "switch: off; the marker can't be read as a person's: %s\n", safeText(err.Error()))
	}
	cands, err := wakeCandidates(home, errOut)
	if err != nil {
		return err
	}
	for _, c := range cands {
		f := sessionlist.WakeFact(home, c.SessionID)
		if f == nil {
			continue
		}
		line := c.SessionID + ": " + safeText(f.State)
		if f.Reason != "" {
			line += " (" + safeText(f.Reason) + ")"
		}
		if f.WaitID != "" {
			line += " for wait " + f.WaitID
		}
		if f.Since != "" {
			line += " since " + f.Since
		}
		switch {
		case f.State == wake.StateHeld:
			line += wakeReleaseText(home, c.SessionID, f.Reason)
		case f.State == wake.StateSpent && f.Reason == wakeReasonOutcomeLost:
			line += "; the wake was lost, and niwa retask delivers the lost turn"
		case f.State == wake.StateSpent && f.Reason == wakeReasonWaitClearedUnsent:
			line += "; the review's koto wait was ended for a turn that wasn't sent, and niwa retask sends the turn by hand"
		case f.State == wake.StateSpent && f.Reason == wakeReasonWaitClearUnknown:
			line += "; niwa couldn't tell whether the review's koto wait ended for a turn that wasn't sent, and niwa retask sends the turn by hand"
		}
		if rec, err := wake.ReadRecord(home, c.SessionID); err == nil {
			line += stoppedLiveStatus(rec)
			line += wakeAlertStatus(home, c.SessionID, rec)
		}
		fmt.Fprintln(out, line)
	}
	// A session whose last log line is unknown is waiting on a checks item
	// niwa can't read: say which wait and why, so it doesn't wait unseen.
	entries, err := wake.ReadLog(home)
	if err != nil {
		fmt.Fprintf(errOut, "niwa wake: the wake log can't be read, so no checks item's state, refusal or deferral is shown: %s\n", safeText(err.Error()))
		return nil
	}
	last := map[string]wake.Entry{}
	for _, e := range entries {
		if e.SessionID != "" {
			last[e.SessionID] = e
		}
	}
	for _, c := range cands {
		e, ok := last[c.SessionID]
		if !ok || !wake.ValidWaitID(e.WaitID) {
			continue
		}
		switch e.Event {
		case wake.EventUnknown:
			fmt.Fprintf(out, "%s: checks unknown (%s) for wait %s since %s\n", c.SessionID, safeText(e.Reason), e.WaitID, e.At.UTC().Format(time.RFC3339))
		case wake.EventRefused, wake.EventDeferred:
			// A refusal or deferral the record already shows past, because
			// the record was written after it, is not news.
			if newerThanRecord(home, c.SessionID, e.At) {
				fmt.Fprintf(out, "%s: %s (%s) for wait %s at %s\n", c.SessionID, e.Event, safeText(e.Reason), e.WaitID, e.At.UTC().Format(time.RFC3339))
			}
		}
	}
	return nil
}

// stoppedLiveStatus says, for a record of a wake that stopped the session
// while it was live and idle, what the stop did beyond the state word.
func stoppedLiveStatus(rec wake.Record) string {
	if !rec.StoppedLive {
		return ""
	}
	s := ""
	switch rec.State {
	case wake.StateDelivered:
		s = "; niwa stopped it while it was idle and resumed it with its turn"
	case wake.StateSentUnconfirmed:
		if rec.Reason == retaskDirNotTrusted {
			s = "; niwa stopped it while it was idle, and Claude Code refused to start it again in a directory it doesn't trust; its turn is saved and arrives when the session next starts"
		} else {
			s = "; niwa stopped it while it was idle, and its turn wasn't confirmed"
		}
	}
	if rec.CutShort {
		s += "; a message reached it right before the stop, and the stop cut that turn short"
	}
	return s
}

// stopsBlockedStatus is the status line for a stops block: which session's
// stop wasn't confirmed, and what lets stops go on.
func stopsBlockedStatus(b *wake.StopsBlocked) string {
	if b.SessionID == "" {
		return "stops: blocked, the block can't be read (" + safeText(b.Reason) + "); niwa stops no running session until niwa wake on is run again; ended sessions are still woken"
	}
	what := "niwa stopped session " + b.SessionID + " and its turn wasn't confirmed"
	if b.TurnSaved {
		what = "niwa stopped session " + b.SessionID + ", and Claude Code refused to start it again in a directory it doesn't trust; its turn is saved and arrives when the session next starts"
	}
	return "stops: blocked since " + b.At.UTC().Format(time.RFC3339) + ": " + what + "; niwa stops no running session until niwa wake on is run again; ended sessions are still woken"
}

// attachLossText is what the attach holds' overdue status lines and alerts
// say instead of suggesting niwa retask or niwa stop.
const attachLossText = "Ending or retasking the session would lose anything typed into an attached terminal and not sent"

// attachReadOf is what an attach-unknown hold of sessionID read, from its
// record, cleaned for the terminal.
func attachReadOf(home, sessionID string) string {
	if r, err := wake.ReadRecord(home, sessionID); err == nil && r.AttachRead != "" {
		return safeText(r.AttachRead)
	}
	return "what was read isn't recorded"
}

// wakeReleaseText is what releases a held wake, as the end of its status
// line: empty for a reason no person's act releases.
func wakeReleaseText(home, sessionID, reason string) string {
	switch reason {
	case wakeReasonSwitchOff:
		return "; sent once niwa wake on is run"
	case wakeReasonRunning:
		return "; still running; woken once its process ends"
	case wakeReasonAttached:
		return "; a terminal is attached to it, and niwa never stops a session with one attached; its turn is sent once the terminal closes"
	case wakeReasonAttachedOverdue:
		return "; a terminal has been attached to it past three passes with a met wait, and niwa never stops a session with one attached; its turn is sent once the terminal closes, or send it from that terminal. " + attachLossText
	case wakeReasonAttachUnknown:
		return "; niwa can't tell whether a terminal is attached to it (" + attachReadOf(home, sessionID) + "), so it doesn't stop it; its turn is sent once Claude Code's status record says no terminal is attached, or once its process ends"
	case wakeReasonAttachUnknownOverdue:
		return "; niwa can't tell whether a terminal is attached to it (" + attachReadOf(home, sessionID) + "), and hasn't stopped it for three passes with a met wait; its turn is sent once Claude Code's status record says no terminal is attached, or once its process ends, and if a terminal is attached the turn can be sent from there. " + attachLossText
	case wakeReasonStopsBlocked:
		return "; idle with nothing in flight, but niwa stops no running session on this host since a stop's turn wasn't confirmed; niwa wake on lets stops go on, or it is woken once its process ends"
	case wakeReasonTurnUnconfirmed:
		return "; niwa stopped it while it was idle, and its turn wasn't confirmed, so the turn may have arrived; no pass sends it again on its own: look at the session, and niwa wake on lets a wake go to it again"
	case wakeReasonTranscriptDirGone:
		return "; its transcript directory is gone, so niwa can't wake it; niwa retask names what to do"
	case wakeReasonHooksMissing:
		return "; its instance's niwa hooks are missing, so niwa can't wake it; niwa apply in its instance puts them back"
	case wakeReasonDirNotTrusted:
		if r, err := wake.ReadRecord(home, sessionID); err == nil && r.State == wake.StateSentUnconfirmed {
			return ""
		}
		return "; Claude Code doesn't trust the directory it would start in, so niwa can't wake it; niwa retask names how to have it trusted"
	case wakeReasonRunningOverdue:
		return "; still running past three passes with a met wait: look at the session and end what keeps it running, or let it go on; niwa retask sends the turn by hand, and stops the session and kills its background work; or niwa stop ends the session"
	case wakeReasonKeptUp:
		return "; its turn is over and a background shell or Monitor keeps it up; woken once its process ends"
	case wakeReasonKeptUpOverdue:
		return "; a background shell or Monitor has kept it up past three passes with a met wait: look at the session and end the background task if it is done, or let it go on; niwa retask sends the turn by hand, and stops the session and kills its background work; or niwa stop ends the session"
	case wakeReasonQuietPeriod:
		if r, err := wake.ReadRecord(home, sessionID); err == nil && r.QuietUntil != nil {
			return "; quiet until " + r.QuietUntil.UTC().Format(time.RFC3339) + ", 15 minutes after the last turn in it that is, or may be, a person's"
		}
		return "; quiet until 15 minutes after the last turn in it that is, or may be, a person's"
	case wakeReasonStoppedOnPurpose:
		return "; stopped with niwa stop; a turn a person types in the session, niwa retask or niwa resume releases it"
	case wakeReasonReleaseUnknown:
		return "; stopped with niwa stop, and niwa can't tell whether anybody has taken it up again since; a turn a person types in the session, niwa retask or niwa resume releases it"
	case wakeReasonWakeLimit:
		return fmt.Sprintf("; woken %d times since a person last typed in it, and their next turn in the session releases it", wakeLimit)
	case wakeReasonUnitOver:
		return "; its unit is marked over, and the removal takes the unit"
	case wakeReasonNotArmed:
		return "; the need its question dialog asks is settled, and the dialog can be answered or dismissed by hand; niwa observe arm lets the pass clear it"
	case wakeReasonOwnTask:
		task := "a task"
		if r, err := wake.ReadRecord(home, sessionID); err == nil && r.Task != "" {
			task = "task " + safeText(r.Task)
		}
		return "; its wait holds " + task + " that hasn't ended, which a stop would end; the hold is released when that task ends"
	case wakeReasonHeadMoved:
		return "; a niwa watch review whose pull request has a new head; niwa watch continues it there, and the first pass after that sends the wake"
	case wakeReasonPullClosed:
		return "; a niwa watch review whose pull request is merged or closed; dismiss the review session, and the next niwa watch pass discards the review, or the wake is sent once the pull request is open again"
	case wakeReasonOwnWords:
		return "; a person answered the review's need in their own words, which niwa doesn't pass on; send them with niwa retask, and that follow-up is the review's turn"
	case wakeReasonAnswerMismatch:
		return "; the review's need was answered in a form niwa didn't raise it in, so niwa doesn't pass the answer on; tell the review with niwa retask, and that follow-up is the review's turn"
	case wakeReasonKotoUnreadable:
		return "; koto's list of the review's needs can't be read; the next pass tries again, and a person is alerted once it has stood for 6 minutes"
	case retaskInvalidRecord:
		return "; a niwa watch review whose staged record niwa can't check it against; a missing launch options digest is recorded by the next niwa watch pass that finds the review idle, and any other cause, such as that an older niwa staged the review, is settled by a person with niwa watch discard, from a terminal, so a later pass stages a fresh one"
	case retaskNoSessionID:
		return "; a niwa watch review whose staged record holds no session id, so there is no session to wake; dismiss the review session, and a later niwa watch pass stages a fresh one"
	case retaskOptionsDrift:
		return "; a niwa watch review whose saved launch options aren't the ones it was staged with; dismiss the review session, and a later niwa watch pass stages a fresh one"
	case retaskSettingsDrift:
		return "; a niwa watch review whose instance settings aren't the ones it was staged with, or whose instance one of niwa's checks refused, for a login stored in a clone's git configuration, say. The refusal of a niwa retask prints the cause: for changed settings put them back, for anything else do what it says, or dismiss the review session, and a later niwa watch pass stages a fresh one"
	}
	return ""
}

// newerThanRecord reports whether at is after the time the session's wake
// record says, or the session has no record. A record that can't be read
// shows nothing past, so the line is shown.
func newerThanRecord(home, sessionID string, at time.Time) bool {
	r, err := wake.ReadRecord(home, sessionID)
	if err != nil {
		return true
	}
	since := r.Since()
	return since == nil || at.After(*since)
}

// wakeOnPlace places the caller of niwa wake on, as observe arm does. A
// variable so a test can place its caller.
var wakeOnPlace = func() attribution.Attribution { return observeArmPlace() }

// wakeOnBy names who is turning the wake pass on: the operating-system user,
// from the account database or else $USER, and the principal niwa's global
// config declares. A global config that can't be read, or declares an
// invalid principal, refuses rather than turn the pass on under no
// principal. A variable so a test can name its caller.
var wakeOnBy = func() (wake.OnBy, error) {
	var by wake.OnBy
	if u, err := user.Current(); err == nil {
		by.User = u.Username
	}
	if by.User == "" {
		by.User = os.Getenv("USER")
	}
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return by, fmt.Errorf("the wake pass stays off: niwa's global config can't be read to name the principal turning it on: %w", err)
	}
	if by.Principal, err = gc.Principal(); err != nil {
		return by, fmt.Errorf("the wake pass stays off: %w", err)
	}
	return by, nil
}

// wakeOnRefusalFor is the refusal for a caller that isn't a person, or nil
// for a person.
func wakeOnRefusalFor(a attribution.Attribution) error {
	switch a.Kind {
	case attribution.Person:
		return nil
	case attribution.Agent:
		return fmt.Errorf("the wake pass stays off: turning it on is a person's decision, and this runs in an agent session (%s); ask a person to turn it on; nothing was written", a.Evidence)
	}
	return fmt.Errorf("the wake pass stays off: turning it on is a person's decision, and niwa can't place this caller as a person at a terminal (%s); nothing was written", a.Evidence)
}

// confirmWakeOn asks the person at the controlling terminal to type the code
// before the switch is written.
// wakeOnTerms is what niwa wake on shows a person before they type the code:
// the current terms, wake.CurrentTerms, which the switch file records.
const wakeOnTerms = `This is for this host only, and nothing else needs it turned on to work.

Turning the wake pass on lets niwa give a dispatched session a turn of
its own when its koto wait comes true:
  - A session that has ended is started again with that turn.
  - A session that is still up but idle is stopped and resumed with
    that turn, the way niwa retask does it, but only when no dialog is
    open, nothing runs in the background, no message is queued, and
    nobody has sent it anything in the last 15 minutes. A session with
    a terminal attached is never stopped: niwa holds its turn until the
    terminal is gone. Another viewer of the session sees it stop and
    start again.
  - A session with background work or an open dialog, and a niwa watch
    review, is never stopped. niwa holds its turn and alerts a person
    when an alert route is set.
  - If niwa stops a session and can't confirm it started again, it
    alerts a person and stops no more running sessions on this host
    until you run niwa wake on again. Ended sessions are still woken.
niwa wake off turns all of this off.
`

func confirmWakeOn() error {
	switch err := confirmOnTerminal(wakeOnTerms, "turn the wake pass on"); {
	case err == nil:
		return nil
	case errors.Is(err, errNoTerminal):
		return errors.New("the wake pass stays off: turning it on needs a code typed at the terminal, and there is no controlling terminal; nothing was written")
	case errors.Is(err, errNotConfirmed):
		return errors.New("the wake pass stays off: the code typed didn't match; nothing was written")
	default:
		return fmt.Errorf("the wake pass stays off: %w", err)
	}
}

// wakeRetaskCore delivers one wake, a variable so a test can replace it.
var wakeRetaskCore = retaskCore

// wakeResolve builds the view of one dispatched session, a variable so a test
// can replace it.
var wakeResolve = resolveRetaskTarget

// wakeCandidate is one dispatched session the pass found.
type wakeCandidate struct {
	Root      string
	SessionID string
	// Review is a niwa watch review, found through its watch mapping, and
	// Instance the instance that mapping names. Its wake also makes the
	// checks a review's follow-up makes.
	Review   bool
	Instance string
}

// wakeCandidates are the dispatched sessions and niwa watch reviews of every
// workspace the registry under home names: each root's session mappings
// whose origin is dispatch or watch, ordered by root and session id. A
// registry that can't be read is an error; a root whose store can't be read
// is skipped with a line on errOut.
func wakeCandidates(home string, errOut io.Writer) ([]wakeCandidate, error) {
	gc, err := config.LoadGlobalConfigFrom(removalpass.GlobalConfigPathUnder(home))
	if err != nil {
		return nil, fmt.Errorf("the workspace registry can't be read: %w", err)
	}
	var roots []string
	for _, name := range gc.RegisteredNames() {
		if r := gc.Registry[name].Root; filepath.IsAbs(r) {
			roots = append(roots, filepath.Clean(r))
		}
	}
	sort.Strings(roots)
	var out []wakeCandidate
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		maps, err := workspace.ListSessionMappingsOrNone(root)
		if err != nil {
			fmt.Fprintf(errOut, "niwa wake: the sessions of workspace %s can't be read: %v\n", root, err)
			continue
		}
		for _, m := range maps {
			if !workspace.ValidSessionID(m.SessionID) {
				continue
			}
			switch m.Origin {
			case workspace.MappingOriginDispatch:
				out = append(out, wakeCandidate{Root: root, SessionID: m.SessionID})
			case workspace.MappingOriginWatch:
				out = append(out, wakeCandidate{Root: root, SessionID: m.SessionID, Review: true, Instance: m.InstancePath})
			}
		}
	}
	return out, nil
}

// wakeDeliveriesPerPass is the most wakes one pass sends, all at once. A
// constant with no configuration key.
const wakeDeliveriesPerPass = 8

// runWakePass runs one pass in two phases. First, one session at a time, it
// reads each dispatched session's wait, and keeps each one due: a wait in
// effect with a met item that the session's record doesn't show woken. Then
// it puts the due wakes in order and hands each to retaskCore, at most
// wakeDeliveriesPerPass at the same time and never two at once for sessions
// of one instance, starting them in the pass's order.
// The hooks hold a wake under its own reason, and a wake about to send takes
// one of the pass's wakeDeliveriesPerPass slots just before it claims, in the
// pass's order whatever the timing (see wakeSlots); one
// that finds none left is logged deferred and the next pass sends it first.
// The pass writes no record; the wake's hooks do, under the
// instance lock. It prints one line per session it acted on or couldn't
// read.
//
// The pass first takes the host-wide pass lock without waiting: a second
// pass while one runs reads nothing and returns nil. A host whose files
// can't be locked runs without it, reading waits and waking sessions for
// other items, but with nothing to keep two passes apart it can't keep the
// forge reads spaced, so it reads no checks item from GitHub.
func runWakePass(ctx context.Context, home string, out io.Writer) error {
	if err := wake.EnsureTree(home); err != nil {
		return err
	}
	locked := false
	release, err := wakeTryPassLock(wake.PassLockPath(home), "niwa wake run")
	switch {
	case errors.Is(err, filelock.ErrLockHeld):
		fmt.Fprintln(out, "niwa wake: a pass is already running; nothing was read")
		return nil
	case errors.Is(err, filelock.ErrLockUnsupported):
	case err != nil:
		return fmt.Errorf("taking the wake pass lock: %w", err)
	default:
		locked = true
		defer release()
	}
	cands, err := wakeCandidates(home, os.Stderr)
	if err != nil {
		return err
	}
	out = &lockedWriter{w: out}
	gate := newAnswerGate(home, wakePassBudget)
	checks := newWakeChecks(home, gate, out, os.Stderr)
	checks.unlocked = !locked
	var due []dueWake
	for _, c := range cands {
		if d, ok := readWake(ctx, home, gate, checks, c, out); ok {
			due = append(due, d)
		}
	}
	orderDue(home, due)
	for i := range due {
		due[i].index = i
	}
	deliverWakes(ctx, home, checks, &wakeSlots{left: wakeDeliveriesPerPass}, due, out)
	checks.finish()
	// The alerts go after every delivery, outside every instance lock, and
	// only under the pass lock, which their marks' writes need: with nothing
	// keeping two passes apart, two could send the same alert.
	if locked {
		sendWakeAlerts(ctx, home, wake.HeldPassLock(home), cands, os.Stderr)
	} else if len(wakeAlertsDue(home, cands, nil)) > 0 {
		fmt.Fprintln(os.Stderr, "niwa wake: this host's files can't be locked, so the pass sends no alert")
	}
	return nil
}

// wakeSlotWait bounds how long, in all, a wake waits for the wakes before it
// in the pass's order to settle their slots; past it, the wake takes any
// slot left out of order. A variable so a test can shorten it.
var wakeSlotWait = wakePassBudget

// wakeSlotReruns is the most times a delivery runs its wake again after
// waiting for its slot. The last re-run takes out of order, so a wake never
// ends still waiting.
const wakeSlotReruns = 3

// wakeSlots are the sends a pass has left, handed out in the pass's order.
// Each due wake has its index in that order. A wake takes a slot at the last
// step of PreDeliver, just before its claim, so only a wake about to send
// takes one, and it takes one only once every wake before it has resolved
// its slot question: it took a slot, found none, or ended without reaching
// the slot step (held, refused, can't tell, an error, or retaskCore refusing
// before the hooks ran). PreDeliver runs under the instance lock, so it
// never waits for that: it refuses inside the pass, and the delivery waits
// outside the lock and runs the wake again from the start (see
// deliverWake). So the eight sends go to the first eight in order that reach
// the step, however the wakes in flight are timed, as long as the earlier
// ones settle within wakeSlotWait.
//
// A slot given back after a claim that sent nothing goes to whichever wake
// still unresolved takes next, the earliest such by index since takes go in
// index order; a wake that already found none left stays deferred.
type wakeSlots struct {
	mu       sync.Mutex
	left     int
	resolved map[int]bool
	next     int           // the lowest index not resolved yet
	changed  chan struct{} // closed and replaced whenever next or left moves
	// halted says a stop's turn wasn't confirmed and the stops block
	// couldn't be written, so the pass stops no more running sessions.
	halted bool
}

// haltStops keeps the rest of the pass from stopping any running session.
// It is the only thing that holds stops back when the stops block can't be
// written, and it lasts only as long as the pass.
func (s *wakeSlots) haltStops() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.halted = true
	s.mu.Unlock()
}

// stopsHalted reports whether haltStops ran in this pass.
func (s *wakeSlots) stopsHalted() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.halted
}

// changedLocked is the channel the next change closes.
func (s *wakeSlots) changedLocked() chan struct{} {
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return s.changed
}

// signalLocked wakes every take waiting for a change.
func (s *wakeSlots) signalLocked() {
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// resolveLocked marks index i resolved and moves next past every resolved
// index.
func (s *wakeSlots) resolveLocked(i int) {
	if s.resolved == nil {
		s.resolved = map[int]bool{}
	}
	if s.resolved[i] {
		return
	}
	s.resolved[i] = true
	for s.resolved[s.next] {
		s.next++
	}
	s.signalLocked()
}

// resolve marks index i resolved without a slot, if it isn't already: the
// wake ended without reaching the slot step. Every wake's delivery calls it
// as it ends, on every path.
func (s *wakeSlots) resolve(i int) {
	s.mu.Lock()
	s.resolveLocked(i)
	s.mu.Unlock()
}

// slotAnswer is what a try for a send slot found.
type slotAnswer int

const (
	// slotGot: the wake took a slot.
	slotGot slotAnswer = iota
	// slotNone: no slot is left, so the wake is deferred pass-full.
	slotNone
	// slotNotYet: a wake before this one in the pass's order hasn't
	// resolved its slot question yet.
	slotNotYet
)

// tryTake never waits: it is called under the instance lock. Once every
// index before i is resolved it takes a slot, or finds none left, and marks
// i resolved either way. While one isn't, it reports slotNotYet and leaves i
// unresolved. force skips the order: a wake whose wait for the earlier ones
// ran out takes whichever slot is left.
func (s *wakeSlots) tryTake(i int, force bool) slotAnswer {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !force && s.next < i {
		return slotNotYet
	}
	ok := s.left > 0
	if ok {
		s.left--
	}
	s.resolveLocked(i)
	if ok {
		return slotGot
	}
	return slotNone
}

// wait blocks until every index before i is resolved, reporting true, or
// until deadline passes or ctx ends, reporting false. The delivery calls it
// outside every lock, so a wake waiting for its slot never holds its
// instance's lock.
func (s *wakeSlots) wait(ctx context.Context, i int, deadline time.Time) bool {
	timeout := time.NewTimer(time.Until(deadline))
	defer timeout.Stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.next < i {
		ch := s.changedLocked()
		s.mu.Unlock()
		select {
		case <-ch:
			s.mu.Lock()
		case <-timeout.C:
			s.mu.Lock()
			return false
		case <-ctx.Done():
			s.mu.Lock()
			return false
		}
	}
	return true
}

// give hands back a slot a wake took and then sent nothing with.
func (s *wakeSlots) give() {
	s.mu.Lock()
	s.left++
	s.signalLocked()
	s.mu.Unlock()
}

// dueWake is one session the read phase found due: its view and the wait
// the pass read, with what the order reads.
type dueWake struct {
	c wakeCandidate
	v workerView
	a wake.Answer
	// metAt is the earliest met time item's at, nil when no time item is
	// met or none parses.
	metAt *time.Time
	// deferredAt is the time of the session's last log line when that line
	// is deferred for this wait, nil otherwise.
	deferredAt *time.Time
	// index is the wake's place in the pass's order, which its slot take
	// keeps.
	index int
}

// readWakeView is the view of c the pass reads and wakes through: a
// dispatched worker's from its launch record, a review's from the staged
// record niwa watch wrote. A candidate with neither is skipped, said on out
// when its view can't be built.
func readWakeView(c wakeCandidate, out io.Writer) (workerView, bool) {
	if c.Review {
		v, err := wakeResolveReview(c.Root, c.SessionID, c.Instance)
		if err != nil {
			fmt.Fprintf(out, "%s: skipped: %s\n", c.SessionID, safeText(err.Error()))
			return workerView{}, false
		}
		return v, true
	}
	v, err := wakeResolve(c.Root, c.SessionID)
	if err != nil {
		fmt.Fprintf(out, "%s: skipped: %s\n", c.SessionID, refusalWord(err))
		return workerView{}, false
	}
	return v, v.Record != nil
}

// readWake reads one session's wait and reports whether it is due.
func readWake(ctx context.Context, home string, gate *removalpass.AnswerGate, checks *wakeChecks, c wakeCandidate, out io.Writer) (dueWake, bool) {
	// A workspace with no waits table has nothing for the pass to read.
	if !gate.WaitsConnected(c.Root) {
		return dueWake{}, false
	}
	v, ok := readWakeView(c, out)
	if !ok {
		return dueWake{}, false
	}
	m := observe.Marker{
		SessionID:     v.running(),
		DispatchID:    v.dispatchID(),
		WorkspaceRoot: c.Root,
		Instance:      v.InstancePath,
	}
	a := gate.Waits(m)
	if c.Review && a.Kind != wake.CantTell {
		// A review's wait ended for a turn that wasn't sent: the wake's own
		// dead claim, or a continuation refused after its clear.
		settleClearedReviewWait(ctx, home, c, v, a)
	}
	switch {
	case a.Kind == wake.CantTell:
		fmt.Fprintf(out, "%s: can't tell its wait: %s\n", c.SessionID, a.Reason)
		logWake(home, wake.Entry{Event: wake.EventCantTell, SessionID: c.SessionID, Workspace: c.Root, Reason: a.Reason})
		return dueWake{}, false
	case a.Kind == wake.NoWait:
		return dueWake{}, false
	}
	// A wait whose one wake is settled gets nothing more; the hooks check
	// this again under the lock. It is checked before the checks items, so
	// a settled wait costs no forge read. A claim isn't skipped here: under
	// the lock the hooks find it was left by a claimer that died, and mark
	// it spent.
	if rec, err := wake.ReadRecord(home, c.SessionID); err == nil && rec.WaitID == a.WaitID && wake.Settled(rec.State) {
		return dueWake{}, false
	}
	unknown := checks.evaluate(ctx, c.Root, &a)
	if len(a.MetItems()) == 0 {
		// An unknown item is never silent, and never wakes anything. The
		// same wait and reason met again on a later pass isn't logged again.
		if unknown != "" {
			fmt.Fprintf(out, "%s: wait %s has a checks item niwa can't read: %s\n", c.SessionID, a.WaitID, unknown)
			if _, err := wake.AppendLogChanged(home, wake.Entry{Event: wake.EventUnknown, WaitID: a.WaitID, SessionID: c.SessionID, Workspace: c.Root, Reason: unknown}); err != nil {
				fmt.Fprintf(os.Stderr, "niwa wake: %v\n", err)
			}
		}
		return dueWake{}, false
	}
	// A review's wake needs its pull request's head, read here since the hooks
	// make no request. A failed read is the hooks' to refuse.
	if c.Review && !checks.readHead(ctx, c.Root, *v.Staged) {
		fmt.Fprintf(out, "%s: wait %s is met, but its pull request's head isn't read this pass; a later pass reads it\n", c.SessionID, a.WaitID)
		return dueWake{}, false
	}
	return dueWake{c: c, v: v, a: a, metAt: earliestMetTime(a)}, true
}

// earliestMetTime is the earliest at of a's met time items, nil when none is
// met or none parses.
func earliestMetTime(a wake.Answer) *time.Time {
	var first *time.Time
	for _, it := range a.MetItems() {
		if it.Kind != "time" {
			continue
		}
		at, err := time.Parse(time.RFC3339, it.At)
		if err != nil {
			continue
		}
		if first == nil || at.Before(*first) {
			first = &at
		}
	}
	return first
}

// orderDue puts the due wakes in the order the pass sends them: a session
// whose last log line is deferred for the same wait first, oldest line
// first; then by the earliest met time item's at; then the waits with no met
// time item, by session id. Ties go by session id. A log that can't be read
// gives no session a deferred line, and is said on stderr.
func orderDue(home string, due []dueWake) {
	if len(due) == 0 {
		return
	}
	entries, err := wake.ReadLog(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: the wake log can't be read, so no deferred wake goes first: %v\n", err)
	}
	last := map[string]wake.Entry{}
	for _, e := range entries {
		if e.SessionID != "" {
			last[e.SessionID] = e
		}
	}
	for i := range due {
		if e, ok := last[due[i].c.SessionID]; ok && e.Event == wake.EventDeferred && e.WaitID == due[i].a.WaitID {
			at := e.At
			due[i].deferredAt = &at
		}
	}
	sort.SliceStable(due, func(i, j int) bool {
		a, b := due[i], due[j]
		if before, decided := earlier(a.deferredAt, b.deferredAt); decided {
			return before
		}
		if before, decided := earlier(a.metAt, b.metAt); decided {
			return before
		}
		return a.c.SessionID < b.c.SessionID
	})
}

// earlier orders two optional times, a set one before an unset one. decided
// is false when both are unset or equal.
func earlier(a, b *time.Time) (before, decided bool) {
	switch {
	case a != nil && b != nil:
		if a.Equal(*b) {
			return false, false
		}
		return a.Before(*b), true
	case a != nil:
		return true, true
	case b != nil:
		return false, true
	}
	return false, false
}

// deliverWakes hands every due wake to retaskCore, in the pass's order,
// with at most wakeDeliveriesPerPass in flight and never two at once for
// sessions of one instance, so a second session there never meets the
// instance lock. Each next wake started is the first in order whose
// instance is free; it returns once every wake has finished.
func deliverWakes(ctx context.Context, home string, checks *wakeChecks, slots *wakeSlots, due []dueWake, out io.Writer) {
	pending := append([]dueWake(nil), due...)
	busy := map[string]bool{}
	done := make(chan string)
	inFlight := 0
	for len(pending) > 0 || inFlight > 0 {
		for i := 0; i < len(pending) && inFlight < wakeDeliveriesPerPass; {
			d := pending[i]
			k := d.v.InstancePath
			if busy[k] {
				i++
				continue
			}
			busy[k] = true
			inFlight++
			pending = append(pending[:i], pending[i+1:]...)
			go func(d dueWake) {
				deliverWake(ctx, home, checks, slots, d, out)
				done <- d.v.InstancePath
			}(d)
		}
		busy[<-done] = false
		inFlight--
	}
}

// deliverWake wakes one due session through retaskCore. A run whose
// PreDeliver found a wake before it in the pass's order still unsettled
// ended with nothing written; the delivery waits for the earlier wakes here,
// outside every lock, and runs the wake again from the start with fresh
// hooks, so every limit and the quiet period are read again. One deadline,
// wakeSlotWait, bounds all its waits; once it has passed, or on the last of
// wakeSlotReruns re-runs, the re-run takes any slot left out of order.
func deliverWake(ctx context.Context, home string, checks *wakeChecks, slots *wakeSlots, d dueWake, out io.Writer) {
	// However the wake ends, its slot question is resolved, so no later
	// wake waits on it.
	defer slots.resolve(d.index)
	c, v, a := d.c, d.v, d.a
	var (
		w        *wakeRun
		res      retaskResult
		err      error
		deadline time.Time
		force    bool
		plan     reviewPlan
	)
	if c.Review {
		// Once per wake and outside the lock, as a follow-up resolves it.
		if plan, err = reviewFollowupPlanFunc(ctx); err != nil {
			fmt.Fprintf(out, "%s: not woken for wait %s: %s: the sandbox posture a review's settings are checked under can't be resolved (%s)\n", c.SessionID, a.WaitID, wakeReasonCantTell, safeText(err.Error()))
			logRefusedWake(home, c, a.WaitID, wakeReasonCantTell)
			return
		}
	}
	var answers *reviewWakeAnswers
	if c.Review {
		// The review's turn says what niwa may pass on of each met need, read
		// from koto here, before anything is claimed; the hooks hold the wake
		// when the read fails.
		answers = readReviewWakeAnswers(ctx, c.Root, *v.Staged, a)
	}
	for reruns := 0; ; reruns++ {
		w = newWakeRun(home, wakeTarget{Root: c.Root, SessionID: c.SessionID, DispatchID: v.dispatchID(), WaitID: a.WaitID}, checks)
		w.slots, w.slotIndex, w.slotForce = slots, d.index, force
		if c.Review {
			staged := *v.Staged
			w.review = &reviewFollowup{root: c.Root, rec: staged, inst: v.InstancePath, target: c.SessionID, sandbox: plan.sandbox, stderr: os.Stderr}
			w.head = func() headAnswer { return checks.cachedHead(staged) }
			w.answers = answers
		}
		res, err = wakeRetaskCore(ctx, v, w.caller(a))
		if !w.slotNotYet {
			break
		}
		if w.review != nil {
			// PreWake may have saved a new settings digest, which the re-run's
			// guard compares the instance with.
			staged := w.review.rec
			v.Staged = &staged
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(wakeSlotWait)
		}
		force = !slots.wait(ctx, d.index, deadline) || reruns+1 >= wakeSlotReruns
	}
	if !w.claimed {
		// A live idle session's run takes its slot before the stop; a run
		// refused before its claim hands it back.
		w.giveSlot()
	}
	switch {
	case err == nil && res.Outcome == retaskDelivered:
		refreshActivityCheckpointAs(ctx, v.Root, v.SessionID, v.running(), "wake", io.Discard)
		if res.CutShort {
			fmt.Fprintf(out, "%s: stopped and woken for wait %s; a message reached it right before the stop, and the stop cut that turn short\n", c.SessionID, a.WaitID)
		} else if w.stopIdle && res.Stopped {
			fmt.Fprintf(out, "%s: stopped and woken for wait %s\n", c.SessionID, a.WaitID)
		} else {
			fmt.Fprintf(out, "%s: woken for wait %s\n", c.SessionID, a.WaitID)
		}
		return
	}
	reason := res.State
	if reason == "" {
		reason = refusalWord(err)
	}
	if w.stopIdle && res.Stopped {
		// niwa stopped the session and its turn isn't confirmed: no more
		// running sessions are stopped on this host until a person allows
		// it, and the record makes the alert due on this pass.
		if serr := w.stopUnconfirmed(v, res); serr != nil {
			fmt.Fprintf(wakeStopsOut, "niwa wake: %v\n", serr)
		}
		fmt.Fprintf(out, "%s: stopped for wait %s, and its turn wasn't confirmed: %s; niwa stops no more running sessions on this host until niwa wake on is run again\n", c.SessionID, a.WaitID, reason)
		return
	}
	if held := w.settleKeptUp(ctx, v, reason); held != "" {
		reason = held
	}
	if held := w.settleStuck(v, reason, res); held != "" {
		reason = held
	}
	if reason == wakeReasonPassFull {
		fmt.Fprintf(out, "%s: deferred for wait %s: %s, the pass sends at most %d wakes; the next pass sends it first\n", c.SessionID, a.WaitID, wakeReasonPassFull, wakeDeliveriesPerPass)
	} else {
		fmt.Fprintf(out, "%s: not woken for wait %s: %s%s\n", c.SessionID, a.WaitID, reason, stateFileDetail(reason, err))
	}
	w.settleReviewRefusal(v, reason, err)
	if w.logged == "" {
		logRefusedWake(home, c, a.WaitID, reason)
	}
}

// stateFileDetail is what stateFileUsable's refusal says, for the pass's line:
// which state file stops the wake and why, since the word alone gives a person
// nothing to repair. It is empty for every other refusal. That holds because
// stateFileUsable is the one wake hook that refuses state-unknown with
// wakeRefusal: a review's checks and retask itself refuse with a
// workerRefusal.
func stateFileDetail(reason string, err error) string {
	var hr *retaskHookRefusal
	if reason != retaskStateUnknown || !errors.As(err, &hr) || hr.Reason != reason {
		return ""
	}
	return ": " + safeText(hr.Detail)
}

// logRefusedWake logs a refusal the hooks didn't. The same refusal met again
// on a later pass isn't logged again.
func logRefusedWake(home string, c wakeCandidate, waitID, reason string) {
	if _, err := wake.AppendLogChanged(home, wake.Entry{Event: wake.EventRefused, WaitID: waitID, SessionID: c.SessionID, Workspace: c.Root, Reason: reason}); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: %v\n", err)
	}
}

// lockedWriter writes one Write at a time, so the concurrent deliveries'
// lines don't interleave.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// logWake appends e to the wake log; a line that can't be written is said on
// stderr and lost, never a wake.
func logWake(home string, e wake.Entry) {
	if err := wake.AppendLog(home, e); err != nil {
		fmt.Fprintf(os.Stderr, "niwa wake: %v\n", err)
	}
}
