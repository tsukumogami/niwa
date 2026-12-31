package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbCleanup names niwa cleanup in its refusals and its lock holder line.
	verbCleanup = "cleanup"

	cleanupJSONFlag            = "json"
	cleanupWorkspaceFlag       = "workspace"
	cleanupDiscardUnpushedFlag = "discard-unpushed"
	cleanupConfirmFlag         = "confirm"
)

// The refusal words only cleanup prints. The others it shares with retask
// and stop (state-unknown, concurrency, invalid-record, unknown-target,
// ambiguous-target).
const (
	cleanupSessionRunning = "session-running"
	cleanupInstanceShared = "instance-shared"
	cleanupInstanceInUse  = "instance-in-use"
	cleanupRemovalGate    = "removal-gate"
	cleanupUnpushedWork   = "unpushed-work"
	cleanupIncomplete     = "cleanup-incomplete"
)

// The records a niwa.cleanup/v1 document reports, and their outcomes.
const (
	cleanupRecordAgentEntry = "agent-entry"
	cleanupRecordInstance   = "instance"
	cleanupRecordSession    = "session-record"
	cleanupRecordLaunch     = "launch-record"
	cleanupRecordLineage    = "lineage"
	cleanupRecordAuthority  = "authority"
	cleanupRecordTranscript = "transcript"
	// cleanupRecordJobDir is the session's job directory, listed only when
	// it was still there with the agent's entry gone, so that niwa had to
	// remove it itself, or when that couldn't be read after claude rm.
	cleanupRecordJobDir = "job-directory"

	cleanupRemoved       = "removed"
	cleanupAlreadyGone   = "already-gone"
	cleanupNotApplicable = "not-applicable"
	cleanupKept          = "kept"
	cleanupFailed        = "failed"
	cleanupNotAttempted  = "not-attempted"
)

func init() {
	rootCmd.AddCommand(newCleanupCmd())
}

// newCleanupCmd builds the niwa cleanup command. A function rather than a
// package variable so each test gets its own flags.
func newCleanupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cleanup [--workspace <root-or-name>] [--discard-unpushed] [--confirm] [--json] <target>",
		Short: "Remove one finished session's agent entry, instance and session record",
		Long: `Remove what one finished session leaves behind in a workspace: its entry in
the agent's own session list, its instance directory and its session record.

The target names the session the way niwa stop takes it: by its instance
name, its full instance path, its session id, its session name, its short id
or its dispatch id, matched exactly and never by prefix. A target that names
more than one session is refused. The workspace is the one the working
directory is in, or the one --workspace names by its root path or its
registry name.

A review niwa watch staged is refused, with nothing removed: niwa watch
discard <handle> removes one, with its staged record.

A person may clean up any session. A dispatched session may
clean up only a session in its own dispatch subtree: itself, one it
dispatched, or one dispatched through those, even after the session
between them has ended (its own session is refused
while it runs, like any running session). A session dispatched before
caller keys is matched by its Claude Code session record, as niwa stop
matches it. Any other agent session is refused before anything else is
checked, and the refusal names
the cleanup a person runs, from a terminal outside any agent session: a
niwa cleanup typed after ! in an agent session runs as that session.

A caller with no sign of an agent is the person: a desktop app, a script or a
cron job with no terminal, and a caller with a process above it that niwa
can't read. Each use niwa accepts with no terminal is recorded in
~/.niwa/unattended.log with the program that asked; checks after that may
still refuse it, and one that can't be recorded is refused. With no terminal,
such a caller is refused when it gives --discard-unpushed or --confirm, in
any workspace.

Every check runs before anything is removed, and one run reports everything
that blocks the cleanup, each with what clears it. A check that couldn't be
made because an earlier one failed is named as not checked. Cleanup never
stops a session or ends a process itself. A session that is still running
is refused (stop it first with niwa stop), as is one whose state can't be
read, an instance another session uses or might, an instance a live process
is using (each is named by its pid, program and first argument, with nothing
shown after the argument's first space, colon, =, comma or semicolon, or a
full-width or small form of one), and an
instance the workspace's before-removal gate keeps. So is an instance with a
session niwa stopped and still owes a wake, gave up on waking or can't tell
about; no flag of cleanup goes past that, and niwa destroy --force <name> is
what removes it anyway. The gate
is asked with step destroy, as niwa destroy asks it, and only when nothing
about the instance's sessions blocks the cleanup; otherwise a gate the
workspace declares is named as not checked. An instance holding work
that isn't pushed is refused with the work listed, and the refusal names
niwa cleanup --discard-unpushed <target> as what a session above it in
its dispatch lineage, or a person from a terminal outside any agent
session, runs to let the work go;
--discard-unpushed removes it anyway, for whatever the scan finds at the time
of the call. The session's job directory, which Claude Code deletes with the
agent's entry, is judged the same way, also when the instance is already
gone. After the
scan the linked worktrees are read again (their configuration and a fresh
status) and the processes listed a second time: a worktree that changed or
can't be read, or a process that started in the instance, refuses with
nothing removed. When Claude Code is to remove the agent's entry, the
session's job directory is then checked the way niwa destroy checks it, and
one that fails the check refuses with nothing removed too, listing every
entry that blocks and what clears it. A named pipe, a socket or a symbolic
link under tmp/ in that directory doesn't block when nothing else does:
cleanup removes it itself right before Claude Code's removal, without opening
or following it, and puts the links back when the entry is kept.

A workspace can have cleanup confirm the session too, with [session.removal]
confirm_session = "koto" in its configuration. Cleanup then keeps a session
koto has no record of on this computer, or whose record it can't confirm, and
one Claude Code's job record gives two ids. When that record is gone it can't
tell, and keeps the session as well, unless an earlier removal had begun or
nothing is left to delete. --confirm is the way past these and nothing else:
once every other check has passed, a person types a code at the terminal, and
all the checks run again, the before-removal gate included, before anything is
removed. An agent session is refused there, and so is a caller with a process
above it that niwa can't read. With --discard-unpushed as well, the terminal
first lists all the work that would go: every branch, commit, stash and file,
except what cleanup never keeps a session for. Work it finds that isn't on
that list keeps the session, and when cleanup can't make the list whole, it
asks for no code and removes nothing. In a workspace without the setting
--confirm asks for no code.

Only once every check has passed does the removal run: the agent's entry
through Claude Code's own removal (niwa runs it; the caller never does),
which lists the session again and refuses one that is
running, then the linked worktrees and the instance directory, then the
session record, which the workspace's on-reap command settles. When the
session's job directory is still there with the entry gone, because Claude
Code's removal left it or because the entry went earlier, cleanup removes it
itself before the instance, once it is shown to be the session's, unused and
without work; otherwise it stays, with the instance and the record that lead
to it, and the refusal names it. A removal step
that fails stops there, and the refusal says what happened to each record
and, under --discard-unpushed once the instance's removal has started, lists
the work the scan found, which may already be gone. The launch record, the
lineage entry, the authority copy and the transcript are kept.

Claude Code keeps a session's entry while the worktree path it recorded
for it still exists, and that path is often a linked worktree inside the
instance. So right before that removal, cleanup writes a journal of the moves
(.niwa/cleanup-aside.json in the instance), moves each linked worktree it will
remove aside to <name>.cleanup-aside (or -2 to -99, never replacing anything)
in the same directory, asks Claude Code to remove the entry, and puts every worktree back however
the removal went. A worktree nested in another one's tree, as the one Claude
Code makes for a session under .claude/worktrees in a niwa worktree, moves with
it; nested worktrees are scanned for unpushed work like any other and removed
before the worktree holding them. When Claude Code keeps the entry, cleanup vets
the session's job directory again, makes each of its directories writable by
its owner (a worker can leave a read-only module or plugin cache there),
following no link and changing nothing else, and asks once more if
that changed anything. When the entry is still kept, the worktrees are back in
place, nothing is removed, and the refusal says whether it was retried. A
worktree that can't be put back stops the cleanup with both its paths named.
A later niwa cleanup of the same session first puts back any worktree a
previous run left moved aside, before any check, and refuses with nothing
removed when it can't.

--json prints one niwa.cleanup/v1 document on success and one niwa.refusal/v1
document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runCleanup,
	}
	cmd.Flags().StringP(cleanupWorkspaceFlag, "w", "", "the workspace, by its root path or its registry name")
	cmd.Flags().Bool(cleanupDiscardUnpushedFlag, false, "remove the instance even when it holds work that isn't pushed, and list that work in the result")
	cmd.Flags().Bool(cleanupConfirmFlag, false, "remove a session niwa couldn't confirm, once a person has typed a code at the terminal; asks for none in a workspace without confirm_session")
	cmd.Flags().Bool(cleanupJSONFlag, false, "print a niwa.cleanup/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbCleanup, cleanupJSONFlag))
	return cmd
}

// cleanupDoc is the niwa.cleanup/v1 document.
type cleanupDoc struct {
	Schema   string                 `json:"schema"`
	Session  clidoc.Session         `json:"session"`
	Records  []clidoc.RecordOutcome `json:"records"`
	Losses   []clidoc.Loss          `json:"losses,omitempty"`
	Released []clidoc.Released      `json:"released,omitempty"`
	// RemovalAnswer is removed: the document is the success one.
	RemovalAnswer string `json:"removal_answer"`
}

// cleanupResult is what a cleanup did: every record's outcome, the unpushed
// work --discard-unpushed let go, and the released items the removal let go.
type cleanupResult struct {
	Records  []clidoc.RecordOutcome
	Losses   []clidoc.Loss
	Released []clidoc.Released
}

// cleanupRefusal is a cleanup refusal that carries the losses or the records
// its document lists. Its reason and detail are the wrapped refusal's.
type cleanupRefusal struct {
	*workerRefusal
	losses  []clidoc.Loss
	records []clidoc.RecordOutcome
}

func (e *cleanupRefusal) Unwrap() error                          { return e.workerRefusal }
func (e *cleanupRefusal) RefusalLosses() []clidoc.Loss           { return e.losses }
func (e *cleanupRefusal) RefusalRecords() []clidoc.RecordOutcome { return e.records }

// cleanupRefuseWith is a cleanup refusal of target in state whose document
// also lists losses and records. Its human text is detail followed by one
// line per loss, each saying in verb's words what became of that work
// (cleanupWorkLine); its document's detail is detail alone, one line, since
// the document lists the losses in their own member.
func cleanupRefuseWith(target, state, detail, verb string, losses []clidoc.Loss, records []clidoc.RecordOutcome) error {
	text := detail
	for _, l := range losses {
		text += "\n" + cleanupWorkLine(verb, l)
	}
	wr := &workerRefusal{Verb: verbCleanup, Target: target, State: state, Detail: text, DocDetail: detail}
	return &cleanupRefusal{workerRefusal: wr, losses: losses, records: records}
}

func runCleanup(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(cleanupJSONFlag)
	wsValue, _ := cmd.Flags().GetString(cleanupWorkspaceFlag)
	wsSet := cmd.Flags().Changed(cleanupWorkspaceFlag)
	discard, _ := cmd.Flags().GetBool(cleanupDiscardUnpushedFlag)
	confirm, _ := cmd.Flags().GetBool(cleanupConfirmFlag)
	out := cmd.OutOrStdout()

	request := map[string]string{}
	if len(args) > 0 {
		request["target"] = args[0]
	}
	if wsSet {
		request["workspace"] = wsValue
	}
	if discard {
		request["discard_unpushed"] = "true"
	}
	if confirm {
		request["confirm"] = "true"
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	err := cleanupCommand(ctx, out, cmd.ErrOrStderr(), jsonOut, args, wsSet, wsValue, discard, confirm)
	return emitRefusalIfJSON(jsonOut, out, verbCleanup, request, err)
}

// cleanupCommand checks the command line, finds the workspace root, cleans
// up the session the target names and prints the result. Every error it
// returns is the refusal runCleanup reports. errOut takes the gate's and the
// on-reap command's lines, so standard output holds only the result.
func cleanupCommand(ctx context.Context, out, errOut io.Writer, jsonOut bool, args []string, wsSet bool, wsValue string, discard, confirm bool) error {
	switch {
	case len(args) == 0:
		return &usageRefusal{err: usageError("niwa: error: %s needs a target", verbCleanup)}
	case len(args) > 1:
		return &usageRefusal{err: usageError("niwa: error: %s takes one target, got %d arguments", verbCleanup, len(args))}
	}
	target := args[0]
	// The target's shape is checked before the workspace is looked up, so a
	// usage error never reads the registry.
	if target == "" || strings.HasPrefix(target, "-") {
		_, err := resolveSessionTarget("", verbCleanup, target)
		return err
	}
	if wsSet && wsValue == "" {
		return &usageRefusal{err: usageError("niwa: error: --%s needs a workspace root or name", cleanupWorkspaceFlag)}
	}

	root, err := sessionWorkspaceRoot(verbCleanup, cleanupWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	find := func() (sessionlist.Candidate, error) {
		if err := cleanupReviewRefusal(root, target); err != nil {
			return sessionlist.Candidate{}, err
		}
		return resolveSessionTarget(root, verbCleanup, target)
	}
	c, err := find()
	if err != nil {
		return err
	}
	res, err := cleanupSession(ctx, c, target, discard, wsSet, cleanupConfirm{given: confirm}, errOut)
	var need *cleanupNeedsCode
	if errors.As(err, &need) {
		// The person may take minutes over the code, so the instance's lock
		// isn't held meanwhile and everything is checked again after it, the
		// target included.
		if err := confirmCleanup(c, target, need); err != nil {
			return err
		}
		shown := c
		if c, err = find(); err != nil {
			return err
		}
		if c.SessionID != shown.SessionID || c.InstancePath != shown.InstancePath {
			return confirmRefusal(shown, target, need.stops, clidoc.ReasonNotConfirmed, "the target names another session now than the one that was confirmed", "; "+cleanupRunAgain)
		}
		res, err = cleanupSession(ctx, c, target, discard, wsSet, cleanupConfirm{given: true, confirmed: need.stops, seen: need.seen}, errOut)
	}
	if err != nil {
		return err
	}

	session := sessionlist.Identity(c)
	if jsonOut {
		return clidoc.Encode(out, cleanupDoc{
			Schema:   clidoc.KindCleanup,
			Session:  session,
			Records:  res.Records,
			Losses:   res.Losses,
			Released: res.Released,

			RemovalAnswer: clidoc.AnswerRemoved,
		})
	}
	outcome := map[string]string{}
	for _, r := range res.Records {
		outcome[r.Name] = r.Outcome
	}
	fmt.Fprintf(out, "niwa: cleaned up session %s: agent entry %s, instance %s, session record %s; the launch record, lineage, authority copy and transcript are kept\n",
		session.SessionID, outcome[cleanupRecordAgentEntry], outcome[cleanupRecordInstance], outcome[cleanupRecordSession])
	if outcome[cleanupRecordJobDir] == cleanupRemoved {
		fmt.Fprintln(out, "niwa: removed the session's job directory too, which was still there with the agent entry gone")
	}
	for _, l := range res.Losses {
		fmt.Fprintln(out, cleanupLossLine(l))
	}
	for _, r := range res.Released {
		fmt.Fprintln(out, cleanupReleasedLine("let go", r))
	}
	return nil
}

// cleanupReleasedLine is the human line for one released item, with verb
// saying what the cleanup did with it.
func cleanupReleasedLine(verb string, r clidoc.Released) string {
	line := fmt.Sprintf("niwa: released: %s %s %s in %s at %s on %s, %s", verb, r.Kind, r.Name, r.Repo, r.Commit, r.Proof, r.Check)
	if r.Cause != "" {
		line += " (" + r.Cause + ")"
	}
	return line
}

// cleanupReleased is the scan's released items as the released entries a
// cleanup document lists, the values passing clidoc.Clean or the entry left
// out. rels returns the releases themselves, for the removal record.
func cleanupReleased(scan workspace.InstanceScan) (docs []clidoc.Released, rels []release.Release) {
	for _, r := range scan.Repos {
		rels = append(rels, r.Released...)
	}
	return removalpass.ReleasedDocs(rels), rels
}

// The verbs a loss's human line uses for what became of the work.
const (
	cleanupVerbDiscarded = "discarded"
	cleanupVerbFound     = "found"
	cleanupVerbMaybeGone = "may have discarded"
)

// cleanupLossLine is the human line for one discarded loss.
func cleanupLossLine(l clidoc.Loss) string {
	return cleanupWorkLine(cleanupVerbDiscarded, l)
}

// cleanupWorkLine is the human line for one loss, with verb saying what
// became of the work: found by the scan, discarded, or possibly discarded. A
// loss whose repository name was left out names no repository.
func cleanupWorkLine(verb string, l clidoc.Loss) string {
	line := "niwa: " + verb + " " + l.Kind + " work"
	if l.Repo != "" {
		line += " in " + l.Repo
	}
	if l.Detail != "" {
		line += ": " + l.Detail
	}
	if l.Evidence != "" {
		line += ": " + l.Evidence
	}
	return line
}

// cleanupPlan is what cleanup's checks before the gate found: whether the
// instance directory is still there, whether --discard-unpushed was passed,
// what to do with the agent's entry, and the session ids the gate is told map
// to the instance. removeEntry is set when the agent's entry is to go through
// claude rm; otherwise entryOutcome is already-gone or not-applicable.
type cleanupPlan struct {
	onDisk       bool
	discard      bool
	removeEntry  bool
	entryOutcome string
	sessionIDs   []string
	// unplaced is empty, or says why a running session Claude Code lists
	// might be in the instance: its working directory can't be resolved, so
	// niwa can't place it inside or outside.
	unplaced string
	// clearJobDir is set when all the job-directory vet refused is pipes,
	// sockets and symbolic links cleanup unlinks itself, right before
	// Claude Code's removal, or before niwa's own of a job directory whose
	// entry is gone.
	clearJobDir bool
	// entryGone is set when the agent's entry is gone already and the job
	// directory it stood for may not be.
	entryGone bool

	// What the two stops of confirm_session are judged from (findStops).
	// secondID is the other id the session's job record holds, and
	// jobRecordGone is set when an agent that keeps one has none. removalBegan
	// is set when the instance's marker already read removing.
	confirm       cleanupConfirm
	secondID      string
	jobRecordGone bool
	removalBegan  bool
}

// cleanupVetFunc is the job-directory vet cleanup runs, among its checks, on
// the row claude rm will act on: removalpass.VetBeforeRemoval, the vet destroy and the
// pass run before their first removal. A variable so a test can stub it.
var cleanupVetFunc = removalpass.VetBeforeRemoval

// processCommandFunc names the program a process runs and its first argument,
// for the refusal that lists the processes in an instance. A variable so a
// test can name processes that aren't there.
var processCommandFunc = removal.ProcessCommand

// cleanupWayOut is the way out of the unpushed-work refusal of target. A
// session above the worker in its dispatch lineage decides what happens to
// its work, as a person may, so it names --discard-unpushed as what either
// runs, in a form a dispatched session can run or hand on as it is. It names
// no single dispatcher, which may have ended. Cleanup's caller check already
// limits a session to its own dispatch subtree.
func cleanupWayOut(target string) string {
	return fmt.Sprintf("to let this work go, %s niwa cleanup --%s %s from the workspace root, which removes the instance anyway and deletes the work", aboveOrPersonRuns, cleanupDiscardUnpushedFlag, removal.ScrubEvidence(target, 80))
}

// cleanupLateWayOut is the way out of a cleanup under --discard-unpushed that
// work arrived during.
const cleanupLateWayOut = "it arrived while the cleanup ran, after --" + cleanupDiscardUnpushedFlag + " was given; the same command run again deletes this too"

// cleanupPlace places the caller of niwa cleanup against the workspace at
// root, as stopPlace does for niwa stop, and unplacedAsPerson judges one it
// leaves unknown. A variable so a test can place its caller.
var cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// cleanupSession cleans up the session c, which target named. The checks of
// the session's records (its ids, its derived and stored instance paths and
// its agent), the caller's placement against the session's dispatch lineage
// and the look at the instance directory on disk run first, before the
// instance's lock is taken. Under the lock it then reads the
// session's state and the other sessions that name the instance, before
// cleanupInstance makes the remaining checks and removes anything. wsSet says
// cleanup was given --workspace, so the stop command a running session's
// refusal suggests names the workspace root too.
//
// The checks under the lock report everything they find in one refusal
// (cleanupBlockers). A refusal that comes before them names them all as not
// made.
func cleanupSession(ctx context.Context, c sessionlist.Candidate, target string, discard, wsSet bool, confirm cleanupConfirm, errOut io.Writer) (cleanupResult, error) {
	b := newCleanupBlockers(target, c.InstanceName)
	if wsSet {
		b.stopPrefix += " --" + stopWorkspaceFlag + " " + shellword.Token(c.WorkspaceRoot)
	}
	onDisk, jobDir := true, true
	early := func(why string, err error) (cleanupResult, error) {
		b.add(err)
		gate := removalpass.NewRemovalGate(c.WorkspaceRoot, removalpass.RemoveStepDestroy, errOut)
		b.skip(why, cleanupChecks(gate.Active(), onDisk, jobDir)...)
		if gate.ConfirmsSession() {
			b.skip(why, cleanupCheckConfirm)
		}
		return cleanupResult{}, b.refusal()
	}
	badRecord := func(state, format string, args ...any) (cleanupResult, error) {
		return early("the session record failed a check", workerRefuse(verbCleanup, target, state, format+"; %s", append(args, cleanupRecordWayOut)...))
	}

	if !workspace.ValidSessionID(c.SessionID) || (c.ShortID != "" && !safeRetaskHandle(c.ShortID)) {
		return badRecord(retaskInvalidRecord, "the session's session id or short id isn't one niwa passes to a command")
	}
	// The instance is the canonical workspace root joined with the instance
	// name, never a path a record stores. The words for a record fault are
	// stop's: invalid-record for an instance name niwa derives no path from
	// or a stored instance path that disagrees with the derived one,
	// agent-unsupported for an agent it doesn't know or launches no worker
	// for.
	if c.InstancePath == "" || !filepath.IsAbs(c.InstancePath) {
		return badRecord(retaskInvalidRecord, "the session's instance name isn't a single path element, so niwa derives no instance path from it")
	}
	if c.Mapping != nil && c.Mapping.InstancePath != "" && cleanupStoredPath(c.Mapping.InstancePath) != c.InstancePath {
		// The human text quotes the stored path; the document names the
		// field instead, since the value is whatever the record holds.
		return early("the session record failed a check", &workerRefusal{
			Verb:      verbCleanup,
			Target:    target,
			State:     retaskInvalidRecord,
			Detail:    fmt.Sprintf("the session record stores instance path %s, not %s, the path niwa derives from the workspace root and the instance name; %s", c.Mapping.InstancePath, c.InstancePath, cleanupRecordWayOut),
			DocDetail: fmt.Sprintf("the session record's instance path doesn't match %s, the path niwa derives from the workspace root and the instance name; %s", c.InstancePath, cleanupRecordWayOut),
		})
	}
	ag, err := agent.ParseAgent(c.Agent)
	if err != nil {
		return badRecord(retaskAgentUnsupported, "the session's agent isn't one niwa knows, so its state can't be read")
	}
	spec, ok := enginebase.DispatchLaunchSpec(ag)
	if !ok {
		return badRecord(retaskAgentUnsupported, "niwa launches no background worker for the %s agent, so it has no state of that agent's to read", ag)
	}
	jobDir = spec.Records.Liveness != agentplan.LivenessRecordActivity
	// The caller acts only within its own dispatch subtree. The check runs
	// before the lock and before worktrees a previous run left aside are put
	// back, so a caller it refuses changes nothing.
	var needs terminalNeed
	switch {
	case confirm.given:
		needs = terminalNeed{
			why: "--" + cleanupConfirmFlag + " asks a person for a code at a terminal",
			run: cleanupConfirmCommand(target, discard),
		}
	case discard:
		needs = terminalNeed{
			why: "--" + cleanupDiscardUnpushedFlag + " deletes work for good, so a person gives it at a terminal",
			run: verbCleanup + " --" + cleanupDiscardUnpushedFlag + " " + target,
		}
	}
	place, err := unplacedAsPerson(verbCleanup, target, needs, c, cleanupPlace(c.WorkspaceRoot))
	if err != nil {
		return early("this command needs a person at a terminal", err)
	}
	if err := lineageCallerRefusal(verbCleanup, "cleans up", "nothing was removed", c, target, place); err != nil {
		return early("this caller may not clean up the session", err)
	}
	found, why, onDiskAnswer := cleanupInstanceOnDisk(c.InstancePath)
	if why != "" {
		return early("the instance path failed a check", removalpass.WithAnswer(workerRefuse(verbCleanup, target, retaskStateUnknown, "%s; a person looks at what is there, then %s", why, cleanupRunAgain), onDiskAnswer))
	}
	onDisk = found

	// The lock is keyed by the derived instance path, under the home
	// directory, so it can be taken for an instance whose directory is gone.
	release, err := instancelock.TryFunc(c.InstancePath, instancelock.Holder(verbCleanup))
	if err != nil {
		return early("the instance's lock is needed first", workerRefuse(verbCleanup, target, retaskConcurrency, "%s", instancelock.Reason(err)))
	}
	if release != nil {
		defer release()
	}
	// Asked for an instance whose directory is gone too: what is recorded about
	// a protected instance stays with it.
	if err := protectWorkerRefusal(verbCleanup, target, c.WorkspaceRoot, c.InstancePath, ""); err != nil {
		return early("the instance is protected, or that can't be told", err)
	}
	// A held session keeps its instance, its records and its agent's entry, and
	// nothing an earlier run left is finished either.
	if err := refuseWorkerHold(verbCleanup, target, c.WorkspaceRoot, c.InstancePath, c.SessionID, ""); err != nil {
		return early("a program holds the session", err)
	}

	// Under the lock and before any check, worktrees a previous run left
	// moved aside go back, so the checks see the instance as they always
	// do: the unpushed-work scan can't see a moved worktree.
	if onDisk {
		unfinished := func(err error) (cleanupResult, error) {
			refusal := cleanupRefuseWith(target, cleanupIncomplete, err.Error(), cleanupVerbFound, nil, cleanupUntouchedRecords(cleanupNotAttempted))
			if answer := removalpass.RefusalAnswerOf(err); answer != "" {
				refusal = removalpass.WithAnswer(refusal, answer)
			}
			return early("what an earlier run left in the instance has to be settled first", refusal)
		}
		if err := recoverAside(c.InstancePath); err != nil {
			return unfinished(err)
		}
		// The marker and .niwa/ are usable or the refusal says how to go on, and an
		// earlier removal's staged remains and begun worktree removals are
		// finished, all before any judgment.
		if err := markerUnreadableError(c.InstancePath); err != nil {
			return unfinished(err)
		}
		if err := removalpass.RemovalPrelude(c.InstancePath); err != nil {
			return unfinished(err)
		}
	}

	// claude runs from an empty scratch directory, as it does for stop.
	cc := newClaudeCalls(c.WorkspaceRoot)
	defer cc.Close()
	ctx = removalpass.WithClaudeCalls(ctx, cc)

	plan := cleanupPlan{onDisk: onDisk, discard: discard, confirm: confirm}
	if onDisk {
		state, err := workspace.LoadState(c.InstancePath)
		plan.removalBegan = err == nil && state.EffectiveLifecycle() == workspace.LifecycleRemoving
	}
	// Asked before the readings below, which aren't all taken again before the
	// removal: its listing can take a while, and they would be that much older.
	unrecorded := removalpass.UnrecordedSessionWhy(ctx, c.WorkspaceRoot, c.InstancePath, c.SessionID)
	others := readCleanupSharing(c)
	others.unrecorded = unrecorded
	listing, runningID := cleanupReadEntry(ctx, c, spec, others, &plan, b)
	// Every removal below is of this one session, listed under runningID.
	ctx = removalpass.WithContinuedRemovalSession(ctx, c.SessionID, runningID)
	plan.sessionIDs = cleanupSharedCheck(ctx, c, others, listing, b)
	if runningID != c.SessionID && len(plan.sessionIDs) > 0 {
		// The gate hears both ids, the recorded one first.
		plan.sessionIDs = slices.Insert(plan.sessionIDs, 1, runningID)
	}
	return cleanupInstance(ctx, cc, c, target, plan, b, errOut)
}

// cleanupSharing is the workspace's session records, read once: the other
// ones that name the instance, by its name or its stored path, or err when
// they can't all be read or placed. unrecorded is the reason a listed session
// without a record keeps the instance, read before them.
type cleanupSharing struct {
	mappings   []workspace.SessionMapping
	err        error
	unrecorded string
}

func readCleanupSharing(c sessionlist.Candidate) cleanupSharing {
	mappings, unread, err := workspace.ReadSessionStore(c.WorkspaceRoot)
	if err != nil {
		return cleanupSharing{err: fmt.Errorf("the workspace's session records can't be read, so niwa can't tell whether another session uses instance %s", c.InstanceName)}
	}
	why := removalpass.UnplacedMapping(mappings, c.InstancePath)
	if why == "" {
		// Mappings are read back under the root's own path, which the
		// candidate's may spell through a link. A path that can't be resolved
		// comes back unchanged and matches none of them.
		instance, _ := workspace.PathUnderRoot(c.WorkspaceRoot, c.InstancePath)
		why = removalpass.UnreadMayName(mappings, unread, instance)
	}
	if why != "" {
		return cleanupSharing{err: fmt.Errorf("niwa can't tell whether another session uses instance %s: %s", c.InstanceName, removal.ScrubEvidence(why, removalpass.UnitEvidenceMax))}
	}
	var s cleanupSharing
	for _, m := range mappings {
		if m.SessionID == c.SessionID {
			continue
		}
		sameName := m.InstanceName != "" && m.InstanceName == c.InstanceName
		samePath := m.InstancePath != "" && cleanupStoredPath(m.InstancePath) == c.InstancePath
		if sameName || samePath {
			s.mappings = append(s.mappings, m)
		}
	}
	return s
}

// mapping is the session record for session that names the instance, or nil.
func (s cleanupSharing) mapping(session string) *workspace.SessionMapping {
	for i := range s.mappings {
		if s.mappings[i].SessionID == session {
			return &s.mappings[i]
		}
	}
	return nil
}

// cleanupReadEntry reads the session's state the way its agent's declaration
// says to and records in plan what happens to the agent's entry. An agent
// whose entry is removed with the session (record presence) is read from the
// listing and its job record; an agent that keeps its records (record
// activity) through sessionlist.State, as reap reads it. Everything that blocks
// the cleanup goes to b: a running session is session-running, suggesting the
// stop command; another session listed in the instance is instance-shared; a
// state that can't be read is state-unknown, and a short id Claude Code lists
// for another session too is short-id-shared, as for stop. The job directory
// is checked only for an entry claude rm could be given, running or not, and
// named as not checked otherwise. It returns the session listing it read, so
// the check of the other sessions recorded for the instance looks them up in
// the same one; nil when it read none.
//
// It also returns the id the session runs under, as far as niwa can tie it.
// That is c's recorded id unless Claude Code continued the session under a new
// one (stopRunningID), and the row, when there is one, is matched by it. The job record and the job directory stay
// under the recorded id. An id that can't be tied to the recorded one is
// another session's, and refused as one. So is any row under the short id once
// the job record is gone, as after a removal that stopped part way: nothing
// else names the running id.
func cleanupReadEntry(ctx context.Context, c sessionlist.Candidate, spec agentplan.LaunchSpec, others cleanupSharing, plan *cleanupPlan, b *cleanupBlockers) (listing *cleanupListing, runningID string) {
	runningID = c.SessionID
	jobsDir := removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv)
	running := func(row removalpass.ClaudeSessionRow) {
		b.running = true
		b.namesSession(row)
		b.refuse(cleanupSessionRunning, "session %s is still running; stop it first with %s %s", c.SessionID, b.stopPrefix, c.SessionID)
	}

	switch spec.Records.Liveness {
	case agentplan.LivenessRecordPresence:
		rows, err := removalpass.ListClaudeSessionsFunc(ctx)
		listing = &cleanupListing{rows: rows, err: err}
		if err != nil {
			b.refuse(retaskStateUnknown, "Claude Code's session listing couldn't be read, so niwa can't tell whether session %s is still running; %s", c.SessionID, cleanupRunAgain)
			b.skip("Claude Code's session listing couldn't be read", cleanupCheckListed, cleanupCheckJobDir)
			return listing, runningID
		}
		runningID = stopRunningID(rows, c)
		plan.unplaced = removalpass.UnplacedRunningSession(rows, c.InstancePath)
		js := jobStateRead{Err: errors.New("the home directory can't be resolved")}
		if jobsDir != "" {
			var data []byte
			js.State, data, js.Err = sessionlist.ReadJobStateFileChecked(jobsDir, c.SessionID)
			if js.Err == nil {
				plan.secondID = resumedUnderID(data, spec.Records.ResumeIDPath, c.SessionID)
			}
		}
		obs := observeWorker(rows, js, workspace.SessionMapping{
			SessionID:    runningID,
			Handle:       c.ShortID,
			InstancePath: c.InstancePath,
		})
		plan.jobRecordGone = obs.JobStateKind == jobStateMissing
		if obs.LiveProcess {
			running(obs.Row)
		}
		for _, s := range obs.Strays {
			b.namesSession(s)
			b.refuse(cleanupInstanceShared, "Claude Code lists %s working in instance %s; %s", otherSession(s.SessionID), c.InstanceName, b.strayWayOut(s.SessionID, s.ID, others.mapping(s.SessionID)))
		}
		unremovable := true
		switch {
		case jobsDir == "":
			why := "the home directory can't be resolved"
			if removal.HomeOverrideRefused(spec.Records, os.Getenv) {
				why = spec.Records.HomeEnv + " is set to a path that isn't absolute"
			}
			b.refuse(retaskStateUnknown, "%s, so session %s's job record can't be read; %s", why, c.SessionID, cleanupStoreWayOut(spec.Records))
		case obs.JobStateKind == jobStateUnreadable:
			b.refuse(retaskStateUnknown, "session %s's job record can't be read; %s", c.SessionID, cleanupRunAgainPerson)
		case c.ShortID != "" && obs.SharedShortID:
			b.refuse(stopShortIDShared, "Claude Code lists short id %s for another session too, so Claude Code's removal by that short id could remove that one; a person removes the session's entry in Claude Code, then %s", c.ShortID, cleanupRunAgain)
		case obs.Listed && c.ShortID == "":
			b.refuse(retaskStateUnknown, "no session record holds a short id for session %s, so niwa has nothing to remove its entry by; a person removes it in Claude Code, then %s", runningID, cleanupRunAgain)
		case obs.Listed && !obs.ShortIDMatches:
			b.refuse(retaskStateUnknown, "Claude Code lists session %s under another short id than %s; a person removes its entry in Claude Code, then %s", runningID, c.ShortID, cleanupRunAgain)
		case obs.Listed:
			plan.removeEntry = true
			unremovable = false
		default:
			// The job directory, with its state.json or without, is niwa's to
			// remove. A state.json here names this session (one that doesn't
			// is unreadable, above), and finisher lists the sessions again
			// right before it removes anything.
			plan.entryOutcome = cleanupAlreadyGone
			plan.entryGone = true
			unremovable = false
		}
		if unremovable {
			b.skip("niwa can't tell which entry Claude Code's removal would act on", cleanupCheckJobDir)
		}

	case agentplan.LivenessRecordActivity:
		verdict, why := sessionlist.State(c.Agent, c.SessionID, jobsDir, c.InstancePath, time.Now(), idleGraceWarning)
		// The agent keeps its records whatever happens to the session, so
		// there is no entry of its own to remove.
		plan.entryOutcome = cleanupNotApplicable
		switch verdict {
		case sessionlist.IsLive:
			running(removalpass.ClaudeSessionRow{})
		case sessionlist.IsGone:
		default:
			if why == "" {
				why = "its state can't be read"
			}
			wayOut := cleanupRunAgain
			if jobsDir == "" {
				wayOut = cleanupStoreWayOut(spec.Records)
			}
			b.refuse(retaskStateUnknown, "niwa can't tell whether session %s is still running: %s; %s", c.SessionID, why, wayOut)
		}

	default:
		b.refuse(retaskStateUnknown, "the session's agent declares no way to tell whether a session is still running; once nobody needs the session, a person runs niwa destroy %s", shellword.Token(c.InstanceName))
	}
	return listing, runningID
}

// cleanupListing is one read of Claude Code's session listing: its rows, or
// the error that kept it from being read.
type cleanupListing struct {
	rows []removalpass.ClaudeSessionRow
	err  error
}

// lists reports whether the listing holds a row for the session with the
// full id sessionID.
func (l *cleanupListing) lists(sessionID string) bool {
	for _, r := range l.rows {
		if r.SessionID == sessionID {
			return true
		}
	}
	return false
}

// cleanupSharedCheck adds to b each other session whose record names the
// instance and that isn't gone: instance-shared for one that is live and
// state-unknown for one whose state can't be read. A session b already names
// isn't named again, and a record whose session is gone is left alone. It
// returns the session ids the gate is told map to the instance, the session's
// own and every other one that is gone. With one that isn't, the gate isn't
// asked.
//
// A session of an agent whose records go with the session is looked up by
// its full id in Claude Code's session listing first, as reap looks each
// recorded session up: listed, it exists, so it is instance-shared whatever
// directory the listing shows for it. The listing is the one cleanupReadEntry
// read, or is read here once when it read none.
func cleanupSharedCheck(ctx context.Context, c sessionlist.Candidate, others cleanupSharing, listing *cleanupListing, b *cleanupBlockers) []string {
	if others.err != nil {
		b.refuse(retaskStateUnknown, "%s; %s", others.err, cleanupRunAgain)
		return nil
	}
	if why := others.unrecorded; why != "" {
		b.refuse(retaskStateUnknown, "%s; %s", removal.ScrubEvidence(why, removalpass.UnitEvidenceMax), cleanupRunAgain)
		return nil
	}
	ids := []string{c.SessionID}
	now := time.Now()
	for _, m := range others.mappings {
		if b.named[m.SessionID] && workspace.ValidSessionID(m.SessionID) {
			continue
		}
		jobsDir := ""
		if ag, err := agent.ParseAgent(m.Agent); err == nil {
			if spec, ok := enginebase.DispatchLaunchSpec(ag); ok {
				if spec.Records.Liveness == agentplan.LivenessRecordPresence {
					if listing == nil {
						rows, err := removalpass.ListClaudeSessionsFunc(ctx)
						listing = &cleanupListing{rows: rows, err: err}
						if err != nil {
							b.refuse(retaskStateUnknown, "Claude Code's session listing couldn't be read, so niwa can't tell whether another session uses instance %s; %s", c.InstanceName, cleanupRunAgain)
						}
					}
					if listing.err != nil {
						// Refused already, for this session or the first other
						// one the listing was read for.
						continue
					}
					if listing.lists(m.SessionID) {
						b.refuse(cleanupInstanceShared, "Claude Code lists %s, which is recorded as using instance %s; %s", otherSession(m.SessionID), c.InstanceName, b.strayWayOut(m.SessionID, "", &m))
						continue
					}
				}
				jobsDir = removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv)
				if jobsDir == "" {
					// An empty root is a store niwa can't find, not an empty
					// one: read as empty, a session listed by presence would
					// read gone and its instance would be removed under it.
					why := removal.StoreRootUnresolved(spec.Records, enginebase.HomeDir(), os.Getenv)
					if why == "" {
						why = "niwa can't find the agent's session records"
					}
					b.refuse(retaskStateUnknown, "niwa can't tell whether another session uses instance %s: %s; %s", c.InstanceName, why, cleanupStoreWayOut(spec.Records))
					continue
				}
			}
		}
		switch verdict, reason := sessionlist.State(m.Agent, m.SessionID, jobsDir, m.InstancePath, now, idleGraceWarning); verdict {
		case sessionlist.IsGone:
			ids = append(ids, m.SessionID)
		case sessionlist.IsUnreadable:
			// Nothing was found: the other session's state couldn't be read.
			// The reading's reason says why, a bad jobs root included, and
			// goes last: it ends with the directory it names.
			why := cleanupRunAgainPerson
			if reason != "" {
				why = cleanupRunAgainPerson + "; " + reason
			}
			b.refuse(retaskStateUnknown, "niwa can't read the state of %s, so it can't tell whether it also uses instance %s; %s", otherSession(m.SessionID), c.InstanceName, why)
		default:
			b.refuse(cleanupInstanceShared, "%s also uses instance %s, and niwa can't say it is gone; %s", otherSession(m.SessionID), c.InstanceName, b.strayWayOut(m.SessionID, "", &m))
		}
	}
	return ids
}

// cleanupEnded is whether the gate hears that the sessions mapped to the
// instance at dir have ended: removalpass.ReadSessionsEnded over the session store as it
// is now and listing, the process listing just taken. A running session whose
// directory can't be told from the instance's withholds it.
func cleanupEnded(root, dir string, p cleanupPlan, listing *removal.Listing) removalpass.EndedReading {
	if p.unplaced != "" {
		return removalpass.EndedReading{Why: p.unplaced}
	}
	mappings, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return removalpass.EndedReading{Why: "the session store can't be read again: " + err.Error()}
	}
	var processes func() *removal.Listing
	if p.onDisk {
		processes = func() *removal.Listing { return listing }
	}
	return removalpass.ReadSessionsEnded(root, dir, mappings, unread, oneUnitJobsRoot, processes, time.Now(), idleGraceWarning)
}

// cleanupInstance runs the last checks and then removes. The checks, in
// order: a process listing, the before-removal gate (told the sessions have
// ended only once the listing and removalpass.ReadSessionsEnded say so), the
// unpushed-work scan, the linked worktrees' recheck (each one's configuration
// read again and a fresh status taken), a second process listing and, when
// claude rm is to remove the agent's entry, the job-directory vet on the row
// it will act on, through cc. A check that refuses removes nothing, and the checks after it
// still run: b takes what each one finds and names the ones that couldn't be
// made. The recheck and the second listing guard a removal that is about to
// start, so they are made only when nothing blocks it. They run again once the
// marker reads removing, and then the instance is judged again for what
// arrived since the scan. Only once every check has passed does the removal
// run: the agent's entry through the guarded claude
// rm, which refuses a session that is running again, then the linked
// worktrees and the instance directory, then the session record. A removal
// step that fails stops there and refuses cleanup-incomplete, with every
// record's outcome and, when --discard-unpushed was given and the removal of
// the worktrees and the instance directory had started, the unpushed work the
// scan found.
func cleanupInstance(ctx context.Context, cc *removalpass.ClaudeCalls, c sessionlist.Candidate, target string, p cleanupPlan, b *cleanupBlockers, errOut io.Writer) (cleanupResult, error) {
	root, dir := c.WorkspaceRoot, c.InstancePath

	// reportProcesses reports a listing already taken: state-unknown when it
	// can't be read, instance-in-use when a live process is in the instance.
	// checkProcesses takes a listing and reports it at once. The first
	// listing is taken before the gate and reported after its answer; the
	// second goes through checkProcesses. Both are worded the same way.
	reportProcesses := func(listing *removal.Listing) {
		if listing == nil || listing.Err != nil {
			b.refuse(retaskStateUnknown, "the process listing couldn't be read, so niwa can't tell whether anything still uses instance %s; nothing was removed; %s", c.InstanceName, cleanupRunAgain)
			return
		}
		b.processes(listing.Within(dir))
	}
	checkProcesses := func(env *removal.Env) {
		reportProcesses(removalpass.ListProcessesFunc(ctx, env))
	}

	// cleanupRecheck reads again what the scan read of the instance's
	// worktrees and lists the processes a second time. A change found since
	// the scan is held; a read that failed is could-not-check, and says only
	// that it couldn't be read again.
	cleanupRecheck := func(worktrees *removalpass.DestroyWorktrees, env *removal.Env) {
		if err := worktrees.Recheck(ctx); err != nil {
			if removalpass.RefusalAnswerOf(err) == clidoc.AnswerHeld {
				b.refuseAnswered(clidoc.AnswerHeld, retaskStateUnknown, "a worktree in instance %s changed after the scan; nothing was removed; %s", c.InstanceName, cleanupRunAgain)
				return
			}
			b.refuseAnswered(clidoc.AnswerCouldNotCheck, retaskStateUnknown, "a worktree in instance %s couldn't be read again after the scan; nothing was removed; %s", c.InstanceName, cleanupRunAgain)
			return
		}
		checkProcesses(env)
	}

	var (
		env          *removal.Env
		worktrees    *removalpass.DestroyWorktrees
		losses       []clidoc.Loss
		released     []clidoc.Released
		releasedRels []release.Release
		waived       []release.Waived
		waivedItems  []waivedItem
		files        removal.FilePrint
		letGo        []release.LetGo
		created      time.Time
		jobs         []removalpass.DoomedJobDir
		vetErr       error
		judgment     handJudgment
	)
	home := enginebase.HomeDir()

	// finisher removes the job directory when Claude Code's removal leaves
	// it, and one whose entry was gone before (leftDir): nothing else would
	// lead to it once the session record is gone.
	row := removalpass.ClaudeSessionRow{ID: c.ShortID, SessionID: c.SessionID}
	if row.ID == "" {
		row = removalpass.MappedSessionRow(c.SessionID)
	}
	finisher := &removalpass.JobDirFinisher{
		Calls: cc, WorkspaceRoot: root, Waive: p.discard,
		Unit: removal.Unit{Name: filepath.Base(dir), InstancePath: dir},
	}
	leftDir := ""
	if p.entryGone {
		leftDir, vetErr = finisher.Find(c.SessionID)
	}
	if p.onDisk || p.removeEntry || leftDir != "" {
		env = removalpass.NewRemovalEnv(root, home, os.Getenv("PATH"))
		defer env.Close()
	}
	if p.removeEntry || leftDir != "" {
		finisher.Policy = handPolicy(root, env)
	}

	// No process may be left in the instance. The first listing is taken
	// before the gate, which hears whether the sessions ended, and what it
	// finds is reported after the gate's answer.
	var listing *removal.Listing
	if p.onDisk {
		listing = removalpass.ListProcessesFunc(ctx, env)
	}

	// A wake niwa owes a session of the instance, or gave up on, is asked about
	// before the gate, which isn't run once the sessions keep the instance.
	// Neither --discard-unpushed nor --confirm waives it. What can't be told adds
	// no reason to a cleanup that is refused already: what stopped the check may be
	// what refused it, and running cleanup again asks afresh. But the ways on from a
	// wake that counts offer a removal that could lose that wake too, so they name it
	// first, and the repair where there is one.
	checkOwedWakes := func() {
		refused := b.blocked()
		var items, untold []removalpass.PreflightItem
		hidden := ""
		for _, it := range removalpass.OwedWakeItems(root, dir) {
			if !refused || it.Answer != clidoc.AnswerCouldNotCheck {
				items = append(items, it)
			} else {
				untold = append(untold, it)
				hidden += "; " + it.Reason
			}
		}
		for i, it := range items {
			// The ways on are for all of them, so they come once, after the last.
			way := ""
			if i == len(items)-1 {
				way = hidden + "; " + owedWakeWay(root, []string{dir}, append(slices.Clone(items), untold...))
			}
			b.refuseAnswered(it.Answer, retaskStateUnknown, "instance %s was kept: %s; nothing was removed%s", c.InstanceName, it.Reason, way)
		}
	}
	if p.onDisk {
		checkOwedWakes()
	}

	// The gate is asked with destroy's step: to the workspace's command a
	// cleanup is a destroy of one instance. Nothing says the command only
	// answers, so it isn't run when the checks of the instance's sessions
	// found anything; a process or unpushed work in the instance doesn't keep
	// it from being asked. A workspace that declares no command has no check
	// to name. The session was read stopped or gone before this, and every
	// other one mapped here gone; the gate hears the sessions ended only when
	// the reading retire decides by agrees.
	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepDestroy, errOut)
	if gate.Active() {
		if b.blocked() {
			b.skip("it is asked only once nothing about the instance's sessions blocks the cleanup", cleanupCheckGate)
		} else {
			ended := cleanupEnded(root, dir, p, listing)
			if allowed, reason := gate.CheckEnded(dir, p.sessionIDs, ended.Ended); !allowed {
				detail := removalpass.ScrubGateText(reason, removalpass.GateReasonMax)
				if ended.Why != "" && removalpass.GateAnswerOf(gate) == clidoc.AnswerHeld {
					detail += "; " + removalpass.WithheldReason(ended.Why)
				}
				b.refuseAnswered(removalpass.GateAnswerOf(gate), cleanupRemovalGate, "the workspace's before-removal gate kept instance %s: %s; once that is settled, %s", c.InstanceName, detail, cleanupRunAgain)
			}
		}
	}
	if p.onDisk {
		reportProcesses(listing)
	}

	// The job-directory vet claude rm makes, run here as destroy and the pass
	// run it before their first removal: the judgment below reads the
	// directory it passed. One that fails is reported after every other check,
	// so each check's own refusal word comes first. claude rm still lists the
	// session and vets the directory again right before its call.
	//
	// Entries cleanup clears itself don't fail the check. They stay until
	// every check has passed, so the judgment below reads the directory with
	// them in it: a link a scratch clone holds untracked is still its work.
	if p.removeEntry {
		rows := []removalpass.ClaudeSessionRow{{ID: c.ShortID, SessionID: c.SessionID}}
		vetErr = cleanupVetFunc(ctx, cc, rows)
		p.clearJobDir = removal.VetClearable(vetErr)
		if vetErr == nil || p.clearJobDir {
			jobs, vetErr = vettedJobDirs(cc, rows)
		}
	} else if leftDir != "" {
		_, vetErr = finisher.Check(ctx, row)
		p.clearJobDir = removal.VetClearable(vetErr)
		if vetErr == nil || p.clearJobDir {
			jobs, vetErr = vettedJobDirs(cc, []removalpass.ClaudeSessionRow{row})
		}
	}

	// With --discard-unpushed, a person confirms a list of what goes, so the
	// list has to be whole: a check that couldn't run refuses instead of being
	// waived. The files are read before the judgment, so one that changes
	// while it runs is noticed later.
	// Once a list was confirmed it counts, whatever the configuration says now.
	listsWork := p.discard && p.confirm.given && (gate.ConfirmsSession() || p.confirm.seen != nil)
	if listsWork && env != nil {
		env.ListWork()
	}
	var jobDirs []string
	for _, j := range jobs {
		jobDirs = append(jobDirs, j.Dir)
	}
	if listsWork && p.confirm.seen == nil {
		var err error
		if files, err = removal.ReadFilePrint(ctx, onDiskDir(dir, p.onDisk), jobDirs); err != nil {
			b.refuse(retaskStateUnknown, "the files of instance %s couldn't all be read: %s; nothing was removed; %s", c.InstanceName, removal.ScrubEvidence(err.Error(), 400), cleanupUnlistedWayOut)
		}
	}
	waive := func(refusal *handRefusal) {
		if failed := refusal.failedChecks(); listsWork && len(failed) > 0 {
			b.add(&handRefusalError{refusal: refusal.withWayOut("nothing was removed", unlistedWayOut(failed)), tty: IsStdinTTY()})
			return
		}
		waivedItems, waived = refusal.waivedItems(), refusal.waived()
		if seen := p.confirm.seen; listsWork && seen != nil {
			if refusal := seen.unlisted(dir, waivedItems); refusal != nil {
				b.add(&handRefusalError{refusal: refusal, tty: IsStdinTTY()})
			}
		}
	}

	// judge is the unpushed-work scan and the removal rule's judgment of the
	// instance. It stops at a scan that can't finish, since what comes after
	// reads what the scan found.
	judge := func() {

		// The instance's releases, read once at its own path under the
		// lock, bound to the creation time its state records. One that
		// can't be read is no release, so the scan keeps what it finds.
		var releases release.Set
		if t, err := removal.InstanceCreated(dir); err == nil {
			created = t
			releases = release.Load(home, root, filepath.Base(dir), created)
		}

		unfinished := func(format string, rest ...string) {
			b.refuse(retaskStateUnknown, format+"; nothing was removed; %s", c.InstanceName, cleanupRunAgain)
			if len(jobs) > 0 {
				rest = append(rest, cleanupCheckJobWork)
			}
			b.skip("the unpushed-work scan couldn't finish", rest...)
		}
		options := []workspace.ScanOption{
			workspace.WithReleases(releases),
			workspace.WithForge(removalpass.NewDestroyForge(func() string { return env.GitHubToken(ctx) })),
			workspace.WithRepositoryWalk(removalpass.CleanupScanWalk(removalpass.DestroyScanWalk(env), worktrees.Found)),
			workspace.WithGitCommand(env.ScanCommand),
			workspace.WithRecheck(env.ScanRecheck),
			workspace.WithCaseTwins(removal.DropCaseTwins),
			workspace.WithRemoteFetch(env.ScanFetch),
		}
		if listsWork {
			options = append(options, workspace.WithCommits())
		}
		scan, err := workspace.ScanInstance(dir, options...)
		if err != nil {
			unfinished("the scan of instance %s couldn't finish", cleanupCheckWorktrees, cleanupCheckRule)
			return
		}
		findings, err := worktrees.Scan(ctx)
		if err != nil {
			unfinished("the scan of the worktrees in instance %s couldn't finish", cleanupCheckRule)
			return
		}
		losses = append(cleanupLosses(scan), cleanupWorktreeLosses(scan, findings, worktrees.Listed)...)

		// The removal rule's checks that reap makes of the same instance
		// and the scan doesn't, judged with the worktrees cleanup judges
		// itself left out of the outside check's count. The scan's findings
		// and the rule's keeps are one refusal, as destroy's are.
		judgment = judgeByHand(ctx, env, root, dir, created, releases, removalpass.JudgedWorktreePaths(worktrees.Found), jobs)
		verdict := judgment.verdict
		released, releasedRels = handReleased(scan, verdict)
		letGo = verdict.LetGo
		refusal := newHandRefusal(scan.InstanceName, scan, verdict).
			withWorktrees(findings, worktrees.Listed).
			withReleased(released).
			withWayOut("nothing was removed", cleanupWayOut(target))
		if !refusal.empty() {
			if !p.discard {
				b.add(&handRefusalError{refusal: refusal, tty: IsStdinTTY()})
				return
			}
			waive(refusal)
		}
	}

	if p.onDisk {
		worktrees = removalpass.NewDestroyWorktrees(ctx, root, dir, false)
		defer worktrees.Close()
		judge()

		// The worktrees' recheck, split from their removal so it runs before
		// the first removal of any kind, then a second listing, so a process
		// that started in the instance during the scan keeps everything. The
		// same re-read runs again once the marker is flipped. A cleanup that
		// is already blocked removes nothing, so it needs neither.
		if !b.blocked() {
			cleanupRecheck(worktrees, env)
		}
	} else if len(jobs) > 0 {
		// The instance is gone and the session isn't: its job directory is
		// all that claude rm would delete.
		verdict := judgeJobDirsAlone(ctx, env, root, dir, jobs)
		letGo = verdict.LetGo
		refusal := newHandRefusal(filepath.Base(dir), workspace.InstanceScan{}, verdict).
			withWayOut("nothing was removed", cleanupWayOut(target))
		if !refusal.empty() {
			if p.discard {
				waive(refusal)
			} else {
				b.add(&handRefusalError{refusal: refusal, tty: IsStdinTTY()})
			}
		}
	}
	jobLosses := waivedLosses(jobWaived(waived))
	losses = append(losses, jobLosses...)

	if vetErr != nil {
		// A vet that couldn't finish is state-unknown; one that found
		// something is held, whatever word the reason carries.
		doing := "ask Claude Code to remove session " + c.ShortID
		if p.entryGone {
			doing = "remove it itself, with the session's agent entry gone"
		}
		answer, wayOut := removalpass.VetAnswer(vetErr), removalpass.VetRemedy(vetErr)
		if wayOut == "" {
			wayOut = "; a person settles that in the session's job directory, then " + cleanupRunAgain
			if answer == clidoc.AnswerCouldNotCheck {
				wayOut = "; " + cleanupRunAgainPerson
			}
		}
		b.refuseAnswered(answer, retaskStateUnknown, "%s, so niwa won't %s; nothing was removed%s", removal.ScrubEvidence(vetErr.Error(), 400), doing, wayOut)
		b.skip("the job directory failed its check", cleanupCheckJobWork)
	}
	if gate.ConfirmsSession() {
		nothingLeft := !p.onDisk && !p.removeEntry && leftDir == ""
		if err := judgeStops(ctx, c, p, nothingLeft, listsWork && len(waivedItems) > 0, b); err != nil {
			var need *cleanupNeedsCode
			if errors.As(err, &need) {
				need.seen = &cleanupSeen{judgment: judgment, onDisk: p.onDisk, files: files, waived: waivedItems, dir: dir, jobDirs: jobDirs}
			}
			return cleanupResult{}, err
		}
	}
	if err := b.refusal(); err != nil {
		return cleanupResult{}, err
	}

	// refuseUnseen is, after a code, the comparison with what the terminal
	// showed.
	refuseUnseen := func() {
		if seen := p.confirm.seen; listsWork && seen != nil {
			if refusal := seen.unseen(ctx, dir, p.onDisk, jobDirs); refusal != nil {
				b.add(&handRefusalError{refusal: refusal, tty: IsStdinTTY()})
			}
		}
	}

	// lookAgain is the second look at the instance. What arrived since the
	// judgment refuses, also under --discard-unpushed: whoever gave the flag
	// hadn't seen it. The refusal names only that, and the same command run
	// again judges it with the rest and discards it.
	lookAgain := func() {
		late := judgment.lookAgain(ctx)
		wayOut := cleanupWayOut(target)
		if p.discard {
			wayOut = cleanupLateWayOut
		}
		if listsWork {
			wayOut = cleanupLateUnlistedWayOut
			if p.confirm.seen != nil {
				wayOut = cleanupUnseenWayOut
			}
		}
		refusal := lateRefusal(dir, late).withWayOut("nothing was removed", wayOut)
		if !refusal.empty() {
			b.add(&handRefusalError{refusal: refusal, tty: IsStdinTTY()})
			return
		}
		released = append(released, removalpass.ReleasedDocs(late.Released)...)
		releasedRels = append(releasedRels, late.Released...)
		letGo = append(letGo, late.LetGo...)
		// Last, so that nothing niwa does itself comes between the read of
		// the files and the first deletion.
		refuseUnseen()
	}

	restoreMarker := func() {}
	if p.onDisk {
		var err error
		// The flip to removing, after the last judgment and the vet that can
		// refuse. Then the worktrees' recheck, split from their removal so it
		// runs before the first removal of any kind, and a second listing,
		// so a process that started in the instance during the scan keeps
		// everything. Last, the instance is judged again for what arrived
		// since. A re-read that finds something restores the marker.
		restoreMarker, err = removalpass.BeginRemoval(dir, func() error {
			cleanupRecheck(worktrees, env)
			checkOwedWakes()
			if !b.blocked() {
				lookAgain()
			}
			return b.refusal()
		})
		if err != nil {
			var left *removalpass.MarkerLeftError
			if errors.As(err, &left) {
				b.refuseAnswered(clidoc.AnswerCouldNotCheck, retaskStateUnknown, "instance %s was kept, but %s", c.InstanceName, left.Left)
				return cleanupResult{}, b.refusal()
			}
			if !b.blocked() {
				// A mount in the instance, or a flip that failed: nothing was
				// removed.
				return cleanupResult{}, removalpass.WithAnswer(cleanupRefuseWith(target, cleanupIncomplete, err.Error(), cleanupVerbFound, nil, cleanupUntouchedRecords(cleanupNotAttempted)), removalpass.RefusalAnswerOf(err))
			}
			return cleanupResult{}, err
		}
	} else if refuseUnseen(); b.blocked() {
		return cleanupResult{}, b.refusal()
	}

	// The three records the removal acts on, each starting from what the
	// checks already know: an agent entry claude rm won't remove has its
	// outcome (already-gone or not-applicable) from the start, so a failure
	// at a later step reports it as it is rather than as not attempted.
	entry := clidoc.RecordOutcome{Name: cleanupRecordAgentEntry, Outcome: cleanupNotAttempted}
	if !p.removeEntry {
		entry.Outcome = p.entryOutcome
	}
	instance := clidoc.RecordOutcome{Name: cleanupRecordInstance, Outcome: cleanupNotAttempted}
	session := clidoc.RecordOutcome{Name: cleanupRecordSession, Outcome: cleanupNotAttempted}
	var jobDir clidoc.RecordOutcome
	if leftDir != "" {
		jobDir = clidoc.RecordOutcome{Name: cleanupRecordJobDir, Outcome: cleanupNotAttempted}
	}
	records := func() []clidoc.RecordOutcome {
		out := append([]clidoc.RecordOutcome{entry, instance, session}, cleanupKeptRecords()...)
		if jobDir.Name != "" {
			out = append(out, jobDir)
		}
		return out
	}
	finisher.LetGo = letGo

	// incomplete refuses cleanup-incomplete with failed marked failed. It
	// lists losses only once the removal of the worktrees and the instance
	// directory has started: before that the work is still there, and the
	// refusal names nothing as discarded. The unpushed-work refusal above
	// means losses is empty here unless --discard-unpushed was given, and
	// with the instance already gone it holds only the job directory's work.
	// So when it lists any work, that work may already be gone, and no other
	// document names it. The human lines say it was discarded once the
	// instance is removed, and that it may have been when its removal failed.
	incomplete := func(failed *clidoc.RecordOutcome, reason string) (cleanupResult, error) {
		failed.Outcome = cleanupFailed
		failed.Reason = reason
		detail := fmt.Sprintf("cleanup stopped at the %s: %s", failed.Name, reason)
		listed, verb := losses, cleanupVerbMaybeGone
		switch instance.Outcome {
		case cleanupNotAttempted:
			listed = nil
		case cleanupRemoved, cleanupAlreadyGone:
			verb = cleanupVerbDiscarded
		}
		return cleanupResult{}, cleanupRefuseWith(target, cleanupIncomplete, detail, verb, listed, records())
	}

	// The agent's entry comes first: the guarded claude rm lists the session
	// again right before it runs and refuses a row that is running, so a
	// session that came back after the checks keeps its instance and
	// everything else. claude rm takes the short id the session record holds,
	// never the target as given; its output is never shown.
	//
	// Claude Code keeps an entry while the worktree path it recorded exists,
	// so each linked worktree cleanup will remove itself is moved aside for
	// the length of the call and put back however it returns.
	//
	// The removal record of the released items is written before that first
	// removal, so no released work goes unrecorded: a write that fails
	// keeps everything, the agent's entry included, and refuses with its
	// own word. The record is taken back when nothing in the instance was
	// removed after all: cleanup stopped before claude rm, or no worktree was due
	// to go and the directory's removal failed before it began. Otherwise
	// it stays, since released work may already be gone. It stays too once
	// claude rm was run, even one that kept the entry
	// (internal/removalpass/record_stays.go).
	var record string
	jobDirBegan := false
	takeBack := func() {
		if !jobDirBegan && (!p.removeEntry || entry.Outcome == cleanupNotAttempted) {
			takeBackRemovalRecord(errOut, root, record)
		}
	}
	if len(releasedRels) > 0 || len(waived) > 0 || len(letGo) > 0 {
		name, err := writeInstanceRemovalRecord(root, dir, created, releasedRels, waived, letGo)
		if err != nil && !p.onDisk {
			entry.Outcome = cleanupFailed
			entry.Reason = "the removal record of what it lets go couldn't be written, so the session was kept"
			detail := fmt.Sprintf(removalpass.RemovalRecordUnwritten+": session %s was kept: the removal record of what it lets go couldn't be written: %v", c.ShortID, err)
			return cleanupResult{}, cleanupRefuseWith(target, removalpass.RemovalRecordUnwritten, detail, cleanupVerbFound, nil, records())
		}
		if err != nil {
			instance.Outcome = cleanupFailed
			restoreMarker()
			instance.Reason = "the removal record of what it lets go couldn't be written, so the instance was kept"
			detail := fmt.Sprintf(removalpass.RemovalRecordUnwritten+": instance %s was kept: the removal record of what it lets go couldn't be written: %v", c.InstanceName, err)
			return cleanupResult{}, cleanupRefuseWith(target, removalpass.RemovalRecordUnwritten, detail, cleanupVerbFound, nil, records())
		}
		record = name
		printWaived(errOut, waived)
	}
	if p.removeEntry {
		if err := cleanupClaudeRm(ctx, c, target, p, worktrees, finisher, &entry, &instance, &jobDir, jobLosses, records); err != nil {
			takeBack()
			// A claude rm that kept the entry removed nothing: the instance
			// is as it was, so the marker goes back too.
			if entry.Outcome != cleanupRemoved {
				restoreMarker()
			}
			return cleanupResult{}, err
		}
	} else if leftDir != "" {
		began, err := cleanupLeftJobDir(ctx, finisher, row, p.clearJobDir)
		jobDirBegan = began
		if err != nil {
			takeBack()
			// The instance is as it was.
			restoreMarker()
			jobDir.Outcome, jobDir.Reason = cleanupFailed, err.Error()+removalpass.VetRemedy(err)
			verb, lost := cleanupVerbFound, []clidoc.Loss(nil)
			if began {
				verb, lost = cleanupVerbMaybeGone, jobLosses
			}
			return cleanupResult{}, cleanupRefuseWith(target, cleanupIncomplete, cleanupJobDirStop(jobDir, row.ID), verb, lost, records())
		}
		jobDir.Outcome = cleanupRemoved
	}

	// The worktrees, already rechecked, and the instance directory. A removal
	// here that fails marks the instance failed and leaves the session record
	// for a later reap.
	if p.onDisk {
		worktreesDue := len(worktrees.ToRemove()) > 0
		if err := worktrees.RemoveChecked(errOut); err != nil {
			// A claude rm that removed the entry already began the removal.
			if !worktrees.RemovedAny && entry.Outcome != cleanupRemoved {
				restoreMarker()
			}
			return incomplete(&instance, "a worktree in the instance couldn't be removed, so the instance was kept")
		}
		testhook.RemovalBeforeDelete(dir)
		if err := workspace.DestroyInstance(root, dir, workspace.WithDestroyReporter(workspace.NewReporter(errOut))); err != nil {
			var started *workspace.RemovalStartedError
			errors.As(err, &started)
			if !worktreesDue && started == nil {
				takeBack()
			}
			reason := "the instance directory couldn't be removed"
			if started != nil && started.Step != "" {
				reason += ", at " + removal.ScrubEvidence(started.Step, 120)
			}
			return incomplete(&instance, reason)
		}
		instance.Outcome = cleanupRemoved
	} else {
		instance.Outcome = cleanupAlreadyGone
	}

	// The session record, settled by the workspace's on-reap command.
	switch {
	case c.Mapping == nil:
		session.Outcome = cleanupAlreadyGone
	case settleSessionRecord(root, errOut, *c.Mapping):
		session.Outcome = cleanupRemoved
	default:
		return incomplete(&session, "the workspace's on-reap command didn't succeed, so the session record was kept for a later reap")
	}

	return cleanupResult{Records: records(), Losses: losses, Released: released}, nil
}

// cleanupClaudeRm removes the agent's entry through the guarded claude rm,
// with every linked worktree cleanup will remove itself moved aside for the
// length of the call: Claude Code keeps an entry while the worktree path it
// recorded for the session exists. A journal in the instance's .niwa
// directory lists every move before the first one. However claude rm returns,
// a cancelled or timed-out call included, every worktree is put back before
// anything else happens. It sets entry to removed when claude rm removed it,
// and returns the refusal when the removal must stop: a move that failed
// (claude rm didn't run), a claude rm that kept the entry, a worktree that
// couldn't be put back, or a journal that couldn't be removed. Nothing is
// removed after any of them. records is the records the refusal lists, read
// after entry and instance are set.
//
// When the plan says so, the pipes, sockets and symbolic links in the
// session's job directory that its vet refuses are unlinked first. The links
// are put back whenever the entry is kept. jobLosses is the waived work in the
// session's job directory: a refusal after claude rm ran lists it, as gone
// when the entry and the directory went, and as possibly gone when either is
// still there, since claude rm may have deleted part of the directory.
//
// A claude rm that says it removed the session and leaves its job directory
// has removed the entry, so there is nothing to ask it again for: once the
// worktrees are back, finisher removes the directory. jobDir says how that
// went, and one that is kept is a refusal naming it.
func cleanupClaudeRm(ctx context.Context, c sessionlist.Candidate, target string, p cleanupPlan, worktrees *removalpass.DestroyWorktrees, finisher *removalpass.JobDirFinisher, entry, instance, jobDir *clidoc.RecordOutcome, jobLosses []clidoc.Loss, records func() []clidoc.RecordOutcome) error {
	dirLeft := false
	refuse := func(detail string) error {
		switch {
		case entry.Outcome == cleanupNotAttempted:
			return cleanupRefuseWith(target, cleanupIncomplete, detail, cleanupVerbFound, nil, records())
		case entry.Outcome == cleanupFailed || dirLeft:
			return cleanupRefuseWith(target, cleanupIncomplete, detail, cleanupVerbMaybeGone, jobLosses, records())
		}
		return cleanupRefuseWith(target, cleanupIncomplete, detail, cleanupVerbDiscarded, jobLosses, records())
	}
	var aside *asideSet
	if p.onDisk && worktrees != nil {
		var err error
		aside, err = planAside(c.InstancePath, worktrees.ToRemove())
		if err != nil {
			return refuse(fmt.Sprintf("cleanup stopped before Claude Code's removal of session %s: %s, so it didn't run and nothing was removed", c.ShortID, err))
		}
		if err := aside.moveAside(); err != nil {
			var me *asideMoveError
			errors.As(err, &me)
			if me == nil || len(me.notBack) == 0 {
				return refuse(fmt.Sprintf("cleanup stopped before Claude Code's removal of session %s: %s, so it didn't run; every worktree is back in place and nothing was removed", c.ShortID, err))
			}
			return refuse(fmt.Sprintf("cleanup stopped before Claude Code's removal of session %s: %s, so it didn't run and nothing was removed, but some worktrees couldn't be put back: %s. The journal %s lists them; rename each back by hand, or run niwa cleanup again to put them back", c.ShortID, err, asidePairsText(me.notBack), asideShow(aside.journal)))
		}
	}

	// The pipes, sockets and links the check found clearable go right before
	// claude rm, whose own vet refuses any of them. Unless claude rm removes
	// the entry, the links go back: one that a scratch clone tracks would
	// otherwise read as deleted there, which is unpushed work next time.
	var cleared *removal.ClearedJobDir
	if p.clearJobDir {
		var clearErr error
		cleared, clearErr = cleanupClearJobDir(ctx, c.SessionID, c.ShortID)
		defer cleared.Close()
		if clearErr != nil {
			cause := clearErr.Error()
			if ve := (*removal.VetError)(nil); errors.As(clearErr, &ve) {
				cause = cleanupRmCause(clearErr, 0, nil, false)
			}
			detail := fmt.Sprintf("cleanup stopped before Claude Code's removal of session %s: %s, so it didn't run", c.ShortID, cause)
			if put := cleared.PutBack(); put != "" {
				detail += "; " + put
			}
			notBack, journalErr := aside.restore()
			switch {
			case len(notBack) > 0:
				detail += fmt.Sprintf(". Some worktrees couldn't be put back: %s. The journal %s lists them; rename each back by hand, or run niwa cleanup again to put them back", asidePairsText(notBack), asideShow(aside.journal))
			case journalErr != nil:
				detail += fmt.Sprintf(". Every worktree is back in place, but the journal %s couldn't be removed. Delete it, then run niwa cleanup again", asideShow(aside.journal))
			default:
				detail += fmt.Sprintf(". Nothing else was removed. Run niwa cleanup %s again to retry", c.ShortID)
			}
			return refuse(detail)
		}
	}

	// ctx names the session, by its recorded and its running id.
	_, rmErr := removalpass.RemoveClaudeSessionFunc(ctx, c.ShortID)
	// A worker can leave read-only directories in its job directory (a Go
	// module cache, a copied plugin cache), and claude rm then can't delete
	// it. The job directory is vetted again as this session's own, its
	// directories are made writable by their owner, and claude rm runs once
	// more, with the worktrees still aside. Nothing changed means nothing to
	// retry. A job directory a process uses isn't touched: claude rm never
	// ran, and it keeps the session.
	var made int
	var writableErr error
	var left *removalpass.JobDirLeftError
	if rmErr != nil && !errors.As(rmErr, &left) && !removal.VetInUse(rmErr) && ctx.Err() == nil {
		made, writableErr = cleanupOwnerWritable(ctx, c.SessionID, c.ShortID)
		if writableErr == nil && made > 0 {
			_, rmErr = removalpass.RemoveClaudeSessionFunc(ctx, c.ShortID)
		}
	}
	if errors.As(rmErr, &left) {
		rmErr = nil
		dirLeft = true
		*jobDir = clidoc.RecordOutcome{Name: cleanupRecordJobDir, Outcome: cleanupNotAttempted}
	}
	putBack := ""
	if rmErr != nil {
		if putBack = cleared.PutBack(); putBack != "" {
			putBack = ". In its job directory, " + putBack
		}
	}
	notBack, journalErr := aside.restore()
	if rmErr == nil {
		entry.Outcome = cleanupRemoved
	}

	switch {
	case len(notBack) > 0:
		reason := fmt.Sprintf("some worktrees couldn't be put back after Claude Code's removal of session %s, so nothing else was removed: %s. The journal %s lists them; rename each back by hand, or run niwa cleanup again to put them back", c.ShortID, asidePairsText(notBack), asideShow(aside.journal))
		failed := instance
		if rmErr != nil {
			failed = entry
			reason = fmt.Sprintf("Claude Code's removal of session %s kept its entry, and %s", c.ShortID, reason) + putBack
		}
		failed.Outcome, failed.Reason = cleanupFailed, reason
		return refuse(fmt.Sprintf("cleanup stopped at the %s: %s", failed.Name, reason))
	case journalErr != nil:
		reason := fmt.Sprintf("every worktree is back in place after Claude Code's removal of session %s, but the journal %s couldn't be removed, so nothing else was removed. Delete it, then run niwa cleanup again", c.ShortID, asideShow(aside.journal))
		if rmErr != nil {
			reason += putBack
			entry.Outcome, entry.Reason = cleanupFailed, reason
		}
		return refuse(reason)
	case rmErr != nil:
		reason := fmt.Sprintf("Claude Code's removal of session %s kept its entry, so nothing else was removed", c.ShortID)
		if aside != nil && len(aside.pairs) > 0 {
			reason += "; the worktrees it was run around are back in place"
		}
		if ctx.Err() != nil {
			reason += ". It didn't finish in the time cleanup allows, so it wasn't retried"
		} else {
			reason += ". " + cleanupRmCause(rmErr, made, writableErr, cleanupJobDirThere(ctx, c.SessionID))
		}
		reason += putBack + fmt.Sprintf(". Run niwa cleanup %s again to retry", c.ShortID)
		entry.Outcome, entry.Reason = cleanupFailed, reason
		return refuse(fmt.Sprintf("cleanup stopped at the %s: %s", entry.Name, reason))
	case left != nil:
		err := finisher.Finish(ctx, removalpass.ClaudeSessionRow{ID: c.ShortID, SessionID: c.SessionID}, left)
		if err == nil {
			jobDir.Outcome = cleanupRemoved
			return nil
		}
		reason := err.Error() + removalpass.VetRemedy(err)
		var kept *removalpass.JobDirKeptError
		if errors.As(err, &kept) {
			if !kept.Began {
				if put := cleared.PutBack(); put != "" {
					reason += ". In it, " + put
				}
			}
			if kept.Listed {
				entry.Outcome, entry.Reason = cleanupFailed, "Claude Code said it removed the session and still lists it"
			}
		}
		jobDir.Outcome, jobDir.Reason = cleanupFailed, reason
		return refuse(cleanupJobDirStop(*jobDir, c.ShortID))
	}
	return nil
}

// cleanupJobDirStop is the refusal's detail for a cleanup that stopped at a
// job directory niwa was removing itself.
func cleanupJobDirStop(jobDir clidoc.RecordOutcome, shortID string) string {
	return fmt.Sprintf("cleanup stopped at the %s: %s. The instance and the session record were kept; niwa cleanup %s looks for the directory again", jobDir.Name, strings.TrimSuffix(jobDir.Reason, "."), shortID)
}

// cleanupLeftJobDir removes the job directory of the session row names, whose
// agent entry was gone before the cleanup. With clearEntries, the pipes,
// sockets and links that alone failed its vet are unlinked first, as before a
// claude rm, and the links go back when nothing else was removed. began is
// whether part of the directory is gone, with an error too.
func cleanupLeftJobDir(ctx context.Context, finisher *removalpass.JobDirFinisher, row removalpass.ClaudeSessionRow, clearEntries bool) (began bool, err error) {
	var cleared *removal.ClearedJobDir
	if clearEntries {
		dir, err := finisher.Find(row.SessionID)
		if err != nil {
			return false, err
		}
		var clearErr error
		cleared, clearErr = cleanupClearJobDir(ctx, row.SessionID, filepath.Base(dir))
		defer cleared.Close()
		if clearErr != nil {
			if put := cleared.PutBack(); put != "" {
				return false, fmt.Errorf("%s: %w; %s", dir, clearErr, put)
			}
			return false, fmt.Errorf("%s: %w", dir, clearErr)
		}
	}
	err = finisher.Remove(ctx, row)
	if err == nil {
		return true, nil
	}
	var kept *removalpass.JobDirKeptError
	if errors.As(err, &kept) && kept.Began {
		return true, err
	}
	if put := cleared.PutBack(); put != "" {
		return false, fmt.Errorf("%w. In it, %s", err, put)
	}
	return false, err
}

// cleanupOwnerWritable makes session id's job directory writable by its
// owner after claude rm, given rmID, kept its entry, and returns how many
// directories it changed. An error after some directories changed still
// means no retry: the walk stopped on something it couldn't vouch for.
func cleanupOwnerWritable(ctx context.Context, id, rmID string) (int, error) {
	cc := removalpass.ClaudeCallsFrom(ctx)
	if cc == nil {
		return 0, errors.New("the jobs root isn't known")
	}
	if cc.JobsErr != nil {
		return 0, cc.JobsErr
	}
	ctx, cancel := context.WithTimeout(ctx, removalpass.ClaudeVetTimeout)
	defer cancel()
	return removal.OwnerWritableJobDir(ctx, cc.JobsRoot, cc.Home, id, rmID)
}

// cleanupClearJobDir unlinks the pipes, sockets and links under tmp/ in
// session id's job directory (removal.ClearJobDir). The result holds what was
// unlinked, with an error too; it is nil when nothing could have been.
func cleanupClearJobDir(ctx context.Context, id, rmID string) (*removal.ClearedJobDir, error) {
	cc := removalpass.ClaudeCallsFrom(ctx)
	if cc == nil {
		return nil, errors.New("the jobs root isn't known")
	}
	if cc.JobsErr != nil {
		return nil, cc.JobsErr
	}
	return removal.ClearJobDir(ctx, cc.JobsRoot, cc.Home, id, rmID, removalpass.ClaudeVetTimeout)
}

// maxCleanupRmCauseBytes bounds the owner-writable pass's error a cleanup
// refusal quotes.
const maxCleanupRmCauseBytes = 400

// cleanupRmCause is what a refusal says about a session's removal
// that left the entry, all in niwa's own words. When niwa's own check
// stopped the removal before it ran (the job directory's vet, or the
// listing right before the call), the cause is that check. When the
// removal ran, it is the owner-writable pass's outcome (failed, changed
// directories and so retried once, or found nothing to change) and whether
// the job directory is still on disk afterwards (jobDirThere). Neither
// Claude Code's output nor its error is quoted, since either can carry what
// the session held; only niwa's own texts are, scrubbed and bounded.
func cleanupRmCause(rmErr error, made int, writableErr error, jobDirThere bool) string {
	var ve *removal.VetError
	if errors.As(rmErr, &ve) {
		cause := "niwa's check of its job directory refused it, so the removal didn't run: " + removal.ScrubEvidence(ve.Reason, maxCleanupRmCauseBytes)
		// The way out isn't bounded: it lists every entry the vet refused.
		return cause + strings.TrimSuffix(removalpass.VetRemedy(ve), ".")
	}
	var rr *removalpass.ClaudeRemovalRefusal
	if errors.As(rmErr, &rr) {
		return rr.Cause
	}
	cause := "Claude Code's removal ran and kept the session's entry"
	switch {
	case writableErr != nil:
		cause += "; its job directory couldn't be made writable by its owner: " + removal.ScrubEvidence(writableErr.Error(), maxCleanupRmCauseBytes)
	case made > 0:
		cause += fmt.Sprintf(", also after a retry once %s in the job directory were made writable by their owner", cleanupDirectories(made))
	default:
		cause += "; no directory in its job directory needed its owner's write bit, so it wasn't retried"
	}
	if jobDirThere {
		return cause + "; its job directory is still there"
	}
	return cause + "; its job directory is gone, so only the entry is left"
}

// cleanupJobDirThere reports whether session id still has a job directory
// under the jobs root ctx's calls name. Unknown reads as there.
func cleanupJobDirThere(ctx context.Context, id string) bool {
	cc := removalpass.ClaudeCallsFrom(ctx)
	if cc == nil || cc.JobsErr != nil || cc.JobsRoot == "" {
		return true
	}
	return removal.JobDirFor(cc.JobsRoot, id) != ""
}

// cleanupDirectories counts n directories.
func cleanupDirectories(n int) string {
	if n == 1 {
		return "1 directory"
	}
	return fmt.Sprintf("%d directories", n)
}

// cleanupUntouchedRecords is the records of a cleanup-incomplete refusal that
// came before the removal: the agent entry, the instance and the session
// record all with outcome, then the records cleanup keeps.
func cleanupUntouchedRecords(outcome string) []clidoc.RecordOutcome {
	return append([]clidoc.RecordOutcome{
		{Name: cleanupRecordAgentEntry, Outcome: outcome},
		{Name: cleanupRecordInstance, Outcome: outcome},
		{Name: cleanupRecordSession, Outcome: outcome},
	}, cleanupKeptRecords()...)
}

// cleanupKeptRecords is the records cleanup never removes, each with why.
func cleanupKeptRecords() []clidoc.RecordOutcome {
	return []clidoc.RecordOutcome{
		{Name: cleanupRecordLaunch, Outcome: cleanupKept, Reason: "cleanup doesn't remove it; niwa resume reads it to bring the session back"},
		{Name: cleanupRecordLineage, Outcome: cleanupKept, Reason: "cleanup doesn't remove it; it records where the session came from"},
		{Name: cleanupRecordAuthority, Outcome: cleanupKept, Reason: "cleanup doesn't remove it; it records the authority the session was launched with"},
		{Name: cleanupRecordTranscript, Outcome: cleanupKept, Reason: "the agent keeps it; the session can still be resumed from it"},
	}
}

// cleanupInstanceOnDisk reports whether the instance directory at dir is
// there. A missing directory is not an error: there is nothing left of it to
// remove. A path that is a link, isn't a directory, can't be read or isn't a
// niwa instance returns why, and cleanup refuses it. The answer says what the
// refusal is: could-not-check for a path that can't be read, held for a link, a
// file or a workspace root found where the instance should be, and empty when
// nothing was found at all (the path holds no instance state), which keeps
// nothing.
func cleanupInstanceOnDisk(dir string) (bool, string, string) {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, "", ""
	case err != nil:
		return false, fmt.Sprintf("instance path %s can't be read", dir), clidoc.AnswerCouldNotCheck
	case info.Mode()&fs.ModeSymlink != 0:
		return false, fmt.Sprintf("instance path %s is a symbolic link, not an instance directory", dir), clidoc.AnswerHeld
	case !info.IsDir():
		return false, fmt.Sprintf("instance path %s isn't a directory", dir), clidoc.AnswerHeld
	}
	if err := workspace.ValidateInstanceDir(dir); err != nil {
		answer := clidoc.AnswerCouldNotCheck
		if _, statErr := os.Stat(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); errors.Is(statErr, fs.ErrNotExist) {
			answer = ""
		} else if statErr == nil {
			// instance.json is there, so the refusal is the workspace root's
			// own configuration beside it: something found.
			answer = clidoc.AnswerHeld
		}
		return false, fmt.Sprintf("%s isn't a niwa instance directory", dir), answer
	}
	return true, "", ""
}

// cleanupStoredPath is a path a record stores, with its parent made
// canonical and its last element kept as written, so it compares with a
// derived instance path without following a link at the instance itself.
func cleanupStoredPath(p string) string {
	p = filepath.Clean(p)
	return filepath.Join(workspace.CanonicalPath(filepath.Dir(p)), filepath.Base(p))
}

// cleanupLosses is the unpushed-work scan as the losses a cleanup document
// lists: one entry per piece of work, in the scan's own kind words, and one
// scan-error entry for each repository the scan couldn't read. A detail is
// the scan's text, which quotes names from the repository and from the
// programs the scan asks (remote and branch names, a fork's parent, a GitHub
// client or git error); the reference page says so. A value that fails
// clidoc.Clean is left out, the repository's name included, rather than
// filled with a guess. A loss the scan found in a linked worktree inside the
// instance names that worktree's path there as its repository, a branch loss
// for a branch checked out in one included, and an
// external-wt loss names the worktree's path outside it in its detail.
func cleanupLosses(scan workspace.InstanceScan) []clidoc.Loss {
	var out []clidoc.Loss
	for _, r := range scan.Repos {
		repo, ok := clidoc.Clean(r.Name)
		if !ok {
			repo = ""
		}
		for _, l := range r.Losses {
			loss := clidoc.Loss{Repo: repo, Kind: string(l.Kind)}
			detail := l.Detail
			switch {
			case l.Path == "":
			case l.Kind == workspace.LossExternalWorktree:
				detail += ": " + l.Path
			default:
				// A path that fails clidoc.Clean leaves repo out rather than
				// naming the repository, whose own tree may hold nothing.
				loss.Repo = cleanupLossPath(l.Path)
			}
			if l.Branch != "" {
				detail = strings.TrimSuffix("branch "+l.Branch+": "+detail, ": ")
			}
			if v, ok := clidoc.Clean(detail); ok {
				loss.Detail = v
			}
			out = append(out, loss)
		}
		if r.Skipped != "" {
			out = append(out, clidoc.Loss{Repo: repo, Kind: string(workspace.LossScanError), Detail: removalpass.CleanupScanErrorDetail})
		}
	}
	// A worktree cleanup's walk kept as a repository of its own is read both
	// ways, giving the same loss twice; an entry identical to an earlier one,
	// repo and detail included, is that same work. One with no repo or no
	// detail (a value that failed clidoc.Clean) can't be told apart from other
	// work of its kind, so it is never merged.
	type lossKey struct{ repo, kind, detail string }
	seen := map[lossKey]bool{}
	unique := out[:0]
	for _, l := range out {
		key := lossKey{l.Repo, l.Kind, l.Detail}
		if l.Repo != "" && l.Detail != "" && seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, l)
	}
	return unique
}

// cleanupLossPath is a worktree path as a loss's repo, empty when it fails
// clidoc.Clean.
func cleanupLossPath(p string) string {
	v, ok := clidoc.Clean(p)
	if !ok {
		return ""
	}
	return v
}

// cleanupWorktreeLosses is removalpass.DestroyWorktrees' part of the scan as losses.
// listed is its status listing, keyed by the worktree's path in the instance,
// which its scan fills only for a worktree whose status it read. The instance
// scan already reports each linked worktree's modified and untracked files
// under the worktree's path, so a finding adds a dirty or untracked loss only
// when the instance scan reported none of that kind for that worktree:
// untracked for its untracked entries, dirty for every other change, each
// naming its entries. A finding with none listed (a worktree it couldn't read
// or that niwa won't remove on its own) is a scan-error, unless the instance
// scan already reported one for that worktree. Names and entries
// that fail clidoc.Clean are left out, as in cleanupLosses.
func cleanupWorktreeLosses(scan workspace.InstanceScan, findings []workspace.RepoScan, listed map[string][]string) []clidoc.Loss {
	// A loss with no path is the repository's own; when cleanup's walk kept a
	// worktree as a repository of its own, that is the worktree's, under its
	// name.
	reported := map[string]bool{}
	for _, r := range scan.Repos {
		for _, l := range r.Losses {
			at := l.Path
			if at == "" {
				at = r.Name
			}
			reported[at+"\x00"+string(l.Kind)] = true
		}
	}
	var out []clidoc.Loss
	for _, f := range findings {
		repo := cleanupLossPath(f.Name)
		entries := listed[f.Name]
		if len(entries) == 0 {
			if !reported[f.Name+"\x00"+string(workspace.LossScanError)] {
				out = append(out, clidoc.Loss{Repo: repo, Kind: string(workspace.LossScanError), Detail: removalpass.CleanupScanErrorDetail})
			}
			continue
		}
		// Each entry is "<kind> <path>", the kind removal's status parse gives.
		var untracked, changed []string
		for _, e := range entries {
			if p, ok := strings.CutPrefix(e, "untracked "); ok {
				untracked = append(untracked, p)
			} else {
				changed = append(changed, e)
			}
		}
		if len(changed) > 0 && !reported[f.Name+"\x00"+string(workspace.LossWorkingTreeDirty)] {
			out = append(out, cleanupWorktreeLoss(repo, workspace.LossWorkingTreeDirty, "the worktree has changes: ", changed))
		}
		if len(untracked) > 0 && !reported[f.Name+"\x00"+string(workspace.LossUntracked)] {
			out = append(out, cleanupWorktreeLoss(repo, workspace.LossUntracked, "the worktree has untracked files: ", untracked))
		}
	}
	return out
}

// cleanupWorktreeLoss is one linked-worktree loss of kind, its detail lead
// followed by the entries, left out when it fails clidoc.Clean.
func cleanupWorktreeLoss(repo string, kind workspace.LossKind, lead string, entries []string) clidoc.Loss {
	loss := clidoc.Loss{Repo: repo, Kind: string(kind)}
	if v, ok := clidoc.Clean(lead + strings.Join(entries, ", ")); ok {
		loss.Detail = v
	}
	return loss
}
