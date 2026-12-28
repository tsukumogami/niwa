package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbStop names niwa stop in its refusals and its lock holder line.
	verbStop = "stop"

	stopJSONFlag      = "json"
	stopWorkspaceFlag = "workspace"

	// stopShortIDShared refuses a stop whose short id Claude Code lists for
	// another session too. The other refusal words are retask's.
	stopShortIDShared = "short-id-shared"
)

// The prior states a niwa.stop/v1 document reports.
const (
	stopPriorBusy          = "busy"
	stopPriorIdle          = "idle"
	stopPriorAwaitingInput = "awaiting-input"
	stopPriorAttached      = "attached"
	stopPriorStopped       = "stopped"
)

func init() {
	rootCmd.AddCommand(newStopCmd())
}

// newStopCmd builds the niwa stop command. A function rather than a package
// variable so each test gets its own flags.
func newStopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop [--workspace <root-or-name>] [--json] <target>",
		Short: "Stop one Claude Code session niwa knows about",
		Long: `Stop one Claude Code session in a workspace, whatever it is doing: busy,
waiting for an answer, attached or idle.

The target names the session by its instance name, its full instance path,
its session id, its session name, its short id or its dispatch id, matched
exactly and never by prefix. A target that names more than one session is
refused. The workspace is the one the working directory is in, or the one
--workspace names by its root path or its registry name.

A person may stop any session. A dispatched session may stop
only a session in its own dispatch subtree: itself, the sessions it
dispatched, and theirs, including the sessions a dispatcher that has ended
dispatched. niwa identifies it by its caller key, or, for a
session dispatched before niwa minted caller keys, by its Claude Code session
record matched against the records its dispatch wrote. Any other agent session
is refused before anything is stopped, and the refusal names who can stop it.
A niwa stop typed after ! in an agent session runs as that session, so a
person runs it from a terminal outside any agent session.

A caller with no sign of an agent is the person: a desktop app, a script, a
cron job or a CI step with no terminal, and a caller with a process above it
that niwa can't read. Each use with no terminal is recorded in
~/.niwa/unattended.log with the program that asked, before the session is
looked at; one that can't be recorded is refused.

Stop takes the instance's lock, reads Claude Code's listing and the session's
job state, runs "claude stop <short id>" and waits until the listing shows the
session stopped. A session that is already stopped is a success with no stop
issued. A session whose agent isn't Claude, whose state can't be read, or
whose short id Claude Code lists for another session is refused before any
stop runs.

A stop holds: no part of niwa that acts by itself (the session watcher, the
wake pass, a niwa watch continuation) starts the session again until somebody
takes it up on purpose, with a turn typed in it, an answer to a permission
prompt, niwa retask or niwa resume. Claude Code or a person can still start
the session, and niwa doesn't stop it again. Run niwa stop on a session that
is already down to have it left down. A niwa stop that fails promises none of
this. While another command or program is acting on the session, stop fails at
once and the session isn't stopped: run it again once that is over.

A session that set a hold with niwa wait set keeps it: stop reports the hold
and leaves it, since a stop answers nothing.

--json prints one niwa.stop/v1 document on success and one niwa.refusal/v1
document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runStop,
	}
	cmd.Flags().StringP(stopWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(stopJSONFlag, false, "print a niwa.stop/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbStop, stopJSONFlag))
	return cmd
}

// stopDoc is the niwa.stop/v1 document.
type stopDoc struct {
	Schema     string         `json:"schema"`
	Session    clidoc.Session `json:"session"`
	PriorState string         `json:"prior_state"`
	StopIssued bool           `json:"stop_issued"`
}

// stopPlace places the caller of niwa stop against the workspace at root;
// unplacedAsPerson judges one it leaves unknown. A variable so a test can
// place its caller.
var stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// stopCallerRefusal is the refusal for a caller, placed as place, that may
// not stop c, or nil when it may (lineageCallerRefusal).
func stopCallerRefusal(c sessionlist.Candidate, target string, place attribution.Attribution) error {
	return lineageCallerRefusal(verbStop, "stops", "nothing was stopped", c, target, place)
}

// The two clauses every refusal of an agent niwa can't place carries. A
// manager dispatched before caller keys isn't such an agent: PlaceWithSessionRecord
// places it by its Claude Code session record against the mapping and launch
// record its dispatch wrote, and it stops, cleans up and retires its own
// workers. What is left (a session no dispatch started, one whose record was
// replaced or can't be read) has no niwa command open to it, since stop,
// cleanup and retire share this placement, so naming one of them would send
// it to a second refusal.
const (
	unplacedAgentRoute             = "a manager niwa dispatched before caller keys is placed by its dispatch records and may act on its own workers"
	unplacedAgentRefusedEverywhere = "niwa stop, niwa cleanup and niwa retire each refuse an agent session niwa can't place"
)

// personTerminal is where the person a refusal names runs the command. A
// command a person types after `!` in a Claude Code session runs as that
// session, with its environment and under its process, so niwa can't tell it
// from the agent's own and reads it as the session's.
const personTerminal = "from a terminal outside any agent session, since a ! command typed in an agent session runs as that session"

// aboveOrPersonRuns names who runs a command on a session that has a
// verified dispatcher: any session above it in its dispatch lineage, whose
// subtree holds it even when the session that dispatched it has ended, or a
// person from a terminal outside any agent session. The command follows it.
const aboveOrPersonRuns = "a session above it in its dispatch lineage, or a person from a terminal outside any agent session, runs"

// personRuns is the clause that sends a person to run niwa <run> from a
// terminal outside any agent session.
func personRuns(run string) string {
	return "a person runs niwa " + run + " " + personTerminal
}

// lineageCallerRefusal is the refusal of verb on c for a caller placed as
// place, or nil when the caller may run it. A person may act on any session.
// An identified agent may act on a session in its own dispatch subtree,
// itself included. An agent niwa can't identify and a caller niwa can't place
// act on nothing. acts says what verb does to a session ("stops"), undone
// what a refusal left as it was ("nothing was stopped"). Each refusal names
// who can run niwa <verb> <target> instead, and never a claude command.
func lineageCallerRefusal(verb, acts, undone string, c sessionlist.Candidate, target string, place attribution.Attribution) error {
	return lineageRefusal(verb, verb+" "+target, acts, undone, c, target, place)
}

// lineageRefusal is lineageCallerRefusal for a command a person runs as
// niwa <run>, when that is more than the verb and the target (niwa sessions
// <target> --last-message).
func lineageRefusal(verb, run, acts, undone string, c sessionlist.Candidate, target string, place attribution.Attribution) error {
	refuse := func(state, format string, args ...any) error {
		return workerRefuse(verb, target, state, format, args...)
	}
	switch {
	case place.IsPerson():
		return nil
	case place.Kind == attribution.Unknown:
		return refuse(clidoc.ReasonCallerUnplaced, "niwa can't place this caller as a person at a terminal or as a dispatched session (%s), so it %s nothing; %s; %s", place.Evidence, acts, personRuns(run), undone)
	case !place.Identified():
		return refuse(clidoc.ReasonUnboundSession, "this runs in an agent session niwa can't place (%s): it carries no caller key, and niwa can't match its Claude Code session to a record niwa dispatch wrote (%s); %s, so %s; %s", place.Evidence, unplacedAgentRoute, unplacedAgentRefusedEverywhere, personRuns(run), undone)
	}
	links, err := callerplace.ReadLinks(c.WorkspaceRoot)
	if err != nil {
		return refuse(retaskStateUnknown, "the dispatch subtree of session %s, which runs this, can't be read: the session mappings or lineage entries can't be read (%v); %s", place.Session, err, undone)
	}
	if !links.Subtree(place.Session)[c.SessionID] {
		return refuse(clidoc.ReasonSessionContext, "the session isn't in the dispatch subtree of session %s, which runs this; %s; %s", place.Session, outsideSubtreeRoute(links, c.SessionID, run), undone)
	}
	return nil
}

// outsideSubtreeNoDispatcher is outsideSubtreeRoute's opening for a session
// no followed link places under a dispatcher. A worker dispatched before
// dispatch recorded its parent is one: what its mapping says about its
// parent is the dispatcher's own word, which any process of the same user
// could have written, so nothing made at dispatch time names its dispatcher
// and no session can be verified as it afterwards. A person removes such a
// worker.
const outsideSubtreeNoDispatcher = "niwa holds no verified record of which session dispatched it, and it never matches a dispatcher by process id, since a process id can be reused; so no session can show it may act on it, and "

// outsideSubtreeRoute says who runs niwa <run> on session, outside the
// caller's subtree, in place of the caller. A session a followed link
// places under a dispatcher is in the subtree of every session above it, and
// the caller is none of them, so one of those sessions or a person runs it;
// the text names no single dispatcher, since that one may have ended. A
// session with no such link has no
// dispatcher niwa can name: a manager with no caller key dispatched it before
// niwa recorded such a dispatcher, its only link is one the dispatcher
// claimed, or no dispatch started it. The caller may then be the session
// that dispatched it, so the text must not send it back to itself: only a
// person runs the command.
func outsideSubtreeRoute(links callerplace.Links, session, run string) string {
	if links.HasDispatcher(session) {
		return aboveOrPersonRuns + " niwa " + run + ", since a ! command typed in an agent session runs as that session"
	}
	return outsideSubtreeNoDispatcher + personRuns(run)
}

// stopOutcome is what a stop did. RunningID is the id the stopped session ran
// under (stopRunningID).
type stopOutcome struct {
	PriorState string
	StopIssued bool
	RunningID  string
}

func runStop(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(stopJSONFlag)
	wsValue, _ := cmd.Flags().GetString(stopWorkspaceFlag)
	wsSet := cmd.Flags().Changed(stopWorkspaceFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if len(args) > 0 {
		request["target"] = args[0]
	}
	if wsSet {
		request["workspace"] = wsValue
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := stopCommand(ctx, out, jsonOut, args, wsSet, wsValue)
	return emitRefusalIfJSON(jsonOut, out, verbStop, request, err)
}

// stopCommand checks the command line, finds the workspace root, stops the
// session the target names and prints the result. Every error it returns is
// the refusal runStop reports.
func stopCommand(ctx context.Context, out io.Writer, jsonOut bool, args []string, wsSet bool, wsValue string) error {
	switch {
	case len(args) == 0:
		return &usageRefusal{err: usageError("niwa: error: %s needs a target", verbStop)}
	case len(args) > 1:
		return &usageRefusal{err: usageError("niwa: error: %s takes one target, got %d arguments", verbStop, len(args))}
	}
	target := args[0]
	// The target's shape is checked before the workspace is looked up, so a
	// usage error never reads the registry. resolveSessionTarget refuses such
	// a target before it reads any store, so it words the refusal here too.
	if target == "" || strings.HasPrefix(target, "-") {
		_, err := resolveSessionTarget("", verbStop, target)
		return err
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", stopWorkspaceFlag)}
	}

	root, err := sessionWorkspaceRoot(verbStop, stopWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	c, err := resolveSessionTarget(root, verbStop, target)
	if err != nil {
		return err
	}
	place, err := unplacedAsPerson(verbStop, target, terminalNeed{}, c, stopPlace(c.WorkspaceRoot))
	if err != nil {
		return err
	}
	if err := stopCallerRefusal(c, target, place); err != nil {
		return err
	}
	res, err := stopSession(ctx, c, target)
	if err != nil {
		return err
	}
	// The checkpoint goes beside the ledger entries, which are under the id
	// the session ran under, and is read from that id's transcript.
	ran := c
	ran.SessionID = res.RunningID
	refreshActivityCheckpoint(ctx, ran, os.Stderr)

	session := sessionlist.Identity(c)
	// A stop answers nothing, so a hold is reported and left where it is. It is
	// under the id the session ran under when it was set, so a session that
	// goes on under a new id can have one under either.
	ids := []string{res.RunningID}
	if res.RunningID != c.SessionID {
		ids = append(ids, c.SessionID)
	}
	var holdLines []string
	for _, id := range ids {
		hold := sessionlist.Hold(c.WorkspaceRoot, id)
		if hold == nil {
			continue
		}
		if session.HeldForPerson == nil {
			session.HeldForPerson = hold
		}
		holdLines = append(holdLines, fmt.Sprintf("niwa: the session is held for a person: %s. The stop left the hold in place. %s",
			holdPhrase(c.WorkspaceRoot, id, hold, time.Now()), holdLiftText(id)))
	}
	if jsonOut {
		return clidoc.Encode(out, stopDoc{
			Schema:     clidoc.KindStop,
			Session:    session,
			PriorState: res.PriorState,
			StopIssued: res.StopIssued,
		})
	}
	if res.StopIssued {
		fmt.Fprintf(out, "niwa: stopped session %s (short id %s); it was %s\n", session.SessionID, session.ShortID, res.PriorState)
	} else {
		fmt.Fprintf(out, "niwa: session %s (short id %s) was already stopped; no stop was issued\n", session.SessionID, session.ShortID)
	}
	for _, line := range holdLines {
		fmt.Fprintln(out, line)
	}
	return nil
}

// stopSession stops the session c, which target named. It refuses, before any
// stop runs, a session whose agent declares no in-place stop, one with no short id or
// state it can read, and one whose short id Claude Code lists for another
// session. A session that is already stopped is a success with no stop
// issued; any other is stopped with claude stop under the instance's lock,
// and the stop counts once Claude Code's listing shows it. A session that goes
// on under a new id is stopped as itself (stopRunningID).
//
// Unlike retask it reads no profile, permission policy or saved options, and
// it stops a session in any activity, a busy one or one waiting for an answer
// included. Before the stop it writes the session's stop note (noteStop),
// which reads the transcript's unanswered calls, so a later retask can tell
// the calls this stop cut from a prompt a person was asked. It writes the note
// again once the process has gone. A session already down gets one too, and one
// recorded stopped whose process still runs gets it before the wait and again
// after. The note is what keeps every part of niwa that acts by itself from
// waking the session (stopStanding), so a stop that can't write it isn't a
// success.
func stopSession(ctx context.Context, c sessionlist.Candidate, target string) (stopOutcome, error) {
	spec, err := stoppableSession(c, target)
	if err != nil {
		return stopOutcome{}, err
	}

	// The lock is keyed by the derived instance path, under the home
	// directory, so it can be taken for an instance whose directory is gone.
	release, err := instancelock.TryFunc(c.InstancePath, instancelock.Holder(verbStop))
	if err != nil {
		// An act of niwa's own ends by itself, and may leave the session
		// running: whoever asked for the stop has to know that it isn't
		// stopped and what to do.
		return stopOutcome{}, workerRefuse(verbStop, target, retaskConcurrency, "%s, so the session isn't stopped; run niwa stop again once that is over", instancelock.Reason(err))
	}
	if release != nil {
		defer release()
	}
	// The program ends its own session's process, so a stop under it would only
	// break what it is doing.
	if err := refuseWorkerHold(verbStop, target, c.WorkspaceRoot, c.InstancePath, c.SessionID, "; the session isn't stopped"); err != nil {
		return stopOutcome{}, err
	}

	return stopSessionLocked(ctx, c, spec, target)
}

// stoppableSession checks what stopSession needs of c before it takes the
// lock or reads anything, and returns its agent's launch declaration.
func stoppableSession(c sessionlist.Candidate, target string) (agentplan.LaunchSpec, error) {
	refuse := func(state, format string, args ...any) (agentplan.LaunchSpec, error) {
		return agentplan.LaunchSpec{}, workerRefuse(verbStop, target, state, format, args...)
	}

	// Which agents stop acts on is the declaration table's answer, not a
	// branch on an agent: the agent has to declare a launch, and a listed
	// worker that can be stopped in place and left to settle
	// (RetaskFlaglessWake), which is the stop and settle this verb runs.
	ag, err := agent.ParseAgent(c.Agent)
	if err != nil {
		return refuse(retaskAgentUnsupported, "the session's agent isn't one niwa knows")
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok || spec.RetaskDelivery != agentplan.RetaskFlaglessWake {
		return refuse(retaskAgentUnsupported, "the %s agent declares no way to stop a listed session in place, so stop can't act on it", ag)
	}
	// The session id is checked before any refusal quotes it, as cleanup does.
	if !workspace.ValidSessionID(c.SessionID) {
		return refuse(retaskInvalidRecord, "the session's session id or short id isn't one niwa passes to a command")
	}
	if c.ShortID == "" {
		return refuse(retaskStateUnknown, "no session record holds a short id for session %s, so niwa has nothing to stop it by", c.SessionID)
	}
	if !safeRetaskHandle(c.ShortID) {
		return refuse(retaskInvalidRecord, "the session's session id or short id isn't one niwa passes to a command")
	}
	if c.InstancePath == "" || !filepath.IsAbs(c.InstancePath) {
		return refuse(retaskInvalidRecord, "the session's instance name isn't one niwa derives an instance path from")
	}

	return spec, nil
}

// stopRunningID is the id Claude Code runs c under. It is c's recorded id,
// unless rows don't list that one and Claude Code's records tie a new id to it
// with certainty (removalpass.ResumedRunningID). That a job record naming two
// ids means a session going on under the second is what niwa assumes. A row
// under the recorded id comes first because a job record could go on naming
// the id of an earlier resume.
//
// The listing, the transcript, the activity ledger and its checkpoint are
// under the running id. The job entry, the stop note and niwa's own records
// stay under the recorded one.
func stopRunningID(rows []removalpass.ClaudeSessionRow, c sessionlist.Candidate) string {
	if _, listed := findSessionRow(rows, c.SessionID); listed {
		return c.SessionID
	}
	return removalpass.ResumedRunningID(c.SessionID, c.InstancePath, c.WorkspaceRoot)
}

// stopSessionLocked is stopSession past its checks and its lock, for a caller
// that already holds the instance's lock: niwa stop once it took it, and a
// forced niwa reset, which holds it from its start. c has passed
// stoppableSession, which returned spec.
func stopSessionLocked(ctx context.Context, c sessionlist.Candidate, spec agentplan.LaunchSpec, target string) (stopOutcome, error) {
	refuse := func(state, format string, args ...any) (stopOutcome, error) {
		return stopOutcome{}, workerRefuse(verbStop, target, state, format, args...)
	}

	// The session listing goes through removalpass.ClaudeCalls, so that claude runs from
	// an empty scratch directory. claude stop itself (realStopSession) doesn't:
	// it runs the claude found on PATH from niwa's own working directory.
	cc := newClaudeCalls(c.WorkspaceRoot)
	defer cc.Close()
	ctx = removalpass.WithClaudeCalls(ctx, cc)

	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return refuse(retaskStateUnknown, "could not list Claude Code's sessions (%v)", err)
	}
	jobsDir := removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv)
	if jobsDir == "" {
		return refuse(retaskStateUnknown, "Claude Code's job state can't be read: %s", removal.StoreRootUnresolved(spec.Records, enginebase.HomeDir(), os.Getenv))
	}
	runningID := stopRunningID(rows, c)
	js, jsErr := readJobStateChecked(jobsDir, c.SessionID)
	obs := observeWorker(rows, jobStateRead{State: js, Err: jsErr}, workspace.SessionMapping{
		SessionID:    runningID,
		Handle:       c.ShortID,
		InstancePath: c.InstancePath,
	})

	if obs.SharedShortID {
		return refuse(stopShortIDShared, "Claude Code lists short id %s for another session, so a stop by that short id could stop that one", c.ShortID)
	}
	if obs.JobStateKind == jobStateUnreadable {
		return refuse(retaskStateUnknown, "session %s's job state can't be read (%v)", c.SessionID, obs.JobStateErr)
	}
	if obs.Listed && !obs.ShortIDMatches {
		// The listed short id is another program's output. It is quoted only
		// when it passes the check niwa destroy applies before printing one.
		if !watch.IsSafeHandle(obs.Row.ID) {
			return refuse(retaskStateUnknown, "Claude Code lists session %s under another short id, not %s", c.SessionID, c.ShortID)
		}
		return refuse(retaskStateUnknown, "Claude Code lists session %s under short id %s, not %s", c.SessionID, obs.Row.ID, c.ShortID)
	}

	// settle waits for the stop to show in the listing. A row that comes back
	// under another short id is no settled stop: niwa can't tell whether the
	// session it stopped is the one now listed, so stop refuses with
	// state-unknown rather than report success. A row that is gone counts as
	// stopped.
	//
	// The worker's own process can outlive both while it writes its exit
	// hand-off, and Claude Code counts the session as running until it exits,
	// so a retask that woke it then would start a copy: settle waits for that
	// process too (waitWorkerExited).
	proc := observeWorkerProcess(obs.Row.PID)
	settle := func() error {
		var last []removalpass.ClaudeSessionRow
		list := func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
			rows, err := removalpass.ListClaudeSessionsFunc(ctx)
			if err == nil {
				last = rows
			}
			return rows, err
		}
		switch waitSessionStopped(ctx, list, runningID, c.ShortID, retaskSettleBound, retaskSettlePoll) {
		case waitTimedOut:
			_, err := refuse(retaskSettleTimeout, "Claude Code still lists session %s as running %s after the stop", c.SessionID, retaskSettleBound)
			return err
		case waitGone:
			if row, ok := findSessionRow(last, runningID); ok && row.ID != c.ShortID {
				_, err := refuse(retaskStateUnknown, "after the stop, Claude Code lists session %s under another short id, not %s, so niwa can't tell the stop took effect", c.SessionID, c.ShortID)
				return err
			}
		}
		if !waitWorkerExited(ctx, proc, retaskSettleBound, retaskSettlePoll) {
			_, err := refuse(retaskSettleTimeout, "the process of session %s (pid %d) was still running %s after the stop", c.SessionID, proc.pid, retaskSettleBound)
			return err
		}
		return nil
	}

	// noteDown ends a stop of a session that is already down. Its note says
	// somebody wants it down, which is what keeps niwa from waking it: niwa may
	// have stopped it itself and owe it a wake. It names no cut call, since
	// this stop cut none, and it replaces the note that was there.
	noteDown := func() (stopOutcome, error) {
		if err := noteStopDown(c.WorkspaceRoot, c.SessionID); err != nil {
			return refuse(retaskStateUnknown, "session %s is already down, but its stop note couldn't be written (%v), so niwa may still wake it; run niwa stop again", c.SessionID, err)
		}
		return stopOutcome{PriorState: stopPriorStopped, RunningID: runningID}, nil
	}

	switch {
	case obs.JobStopped:
		// Claude Code recorded the job stopped. A row still running is a stop
		// in progress, waited for like one niwa issued. Its note is written
		// before the wait, so one that runs out leaves the stop standing, and
		// again by noteDown, so a turn the process took while it was ending
		// is older than the note.
		if obs.LiveProcess {
			if err := noteStopDown(c.WorkspaceRoot, c.SessionID); err != nil {
				return refuse(retaskStateUnknown, "session %s is still ending, and its stop note couldn't be written (%v), so niwa may still wake it; run niwa stop again", c.SessionID, err)
			}
			if err := settle(); err != nil {
				return stopOutcome{}, err
			}
		}
		return noteDown()
	case !obs.LiveProcess:
		// Listed with no process, or not listed and no job entry: nothing of
		// the session is running.
		if obs.Listed || obs.JobStateKind == jobStateMissing {
			return noteDown()
		}
		return refuse(retaskStateUnknown, "Claude Code doesn't list session %s, yet its job state doesn't read stopped", c.SessionID)
	}

	var prior string
	switch obs.Activity {
	case activityBusy:
		prior = stopPriorBusy
	case activityIdle:
		prior = stopPriorIdle
	case activityAwaitingInput:
		prior = stopPriorAwaitingInput
	case activityAttached:
		prior = stopPriorAttached
	case activityUnread:
		return refuse(retaskStateUnknown, "Claude Code lists session %s as running but it has no job state to read", c.SessionID)
	default:
		return refuse(retaskStateUnknown, "Claude Code's listing and job state for session %s don't say what it is doing", c.SessionID)
	}

	// The stop note, before the stop: that somebody wants the session down,
	// which calls niwa's own stop cuts, and what the session was doing, so a
	// later retask can tell them from a prompt a person was asked.
	jobID := ""
	if runningID != c.SessionID {
		// The job entry that says where the session works is still under the
		// recorded id.
		jobID = c.SessionID
	}
	transcript := sessionlist.TranscriptPath(enginebase.HomeDir(), c.InstancePath, runningID, jobID)
	note, err := noteStop(c.WorkspaceRoot, transcript, c.SessionID, prior)
	if err != nil {
		return refuse(retaskStateUnknown, "the stop note for session %s couldn't be written (%v), and a later retask needs it to tell niwa's stop from a person's prompt, so niwa didn't stop it", c.SessionID, err)
	}
	if err := stopSessionFunc(ctx, c.ShortID); err != nil {
		return refuse(retaskStopFailed, "Claude Code's stop of session %s failed (%v)", c.ShortID, err)
	}
	if err := settle(); err != nil {
		return stopOutcome{}, err
	}
	// The same note again, now that the process has gone. A prompt queued in
	// the session can be taken up while it ends, and that turn is newer than
	// the first note; it is older than this one, so it releases nothing.
	if err := noteStopAgain(c.WorkspaceRoot, note); err != nil {
		return refuse(retaskStateUnknown, "session %s is down, but its stop note couldn't be written again (%v), so a turn it took while it was ending may let niwa wake it; run niwa stop again", c.SessionID, err)
	}
	return stopOutcome{PriorState: prior, StopIssued: true, RunningID: runningID}, nil
}
