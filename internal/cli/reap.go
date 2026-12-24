package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// dispatchBackstopTTL bounds how long a dispatch-named, unmapped instance may
// sit before the reaper backstop reclaims it. It is chosen far longer than the
// worst-case dispatch wall-clock (a clone plus a bounded capture poll is
// seconds to low tens of seconds), so a healthy in-flight dispatch is always
// younger than the TTL and is never reaped (DESIGN Decision 4, R38).
//
// This TTL governs ONLY the name+TTL backstop for UNMAPPED orphan instances
// (the SIGKILL-before-mapping case, selectBackstopTargets). It is unrelated to
// session liveness: a MAPPED instance is reclaimed by the primary sweep on the
// entry-present rule (sessionLive, job_state.go), never on this TTL. The two
// concerns are deliberately separate -- this constant ages unmapped instances,
// not job-state.
const dispatchBackstopTTL = 30 * time.Minute

// defaultReapIdleGrace bounds how long a session an agent will never delete may
// sit untouched before the instance provisioned for it is reclaimed.
//
// It is not a TTL on an instance and it is unrelated to dispatchBackstopTTL
// above, which bounds an in-flight dispatch -- seconds to tens of seconds of
// clone and capture. This bounds a person: how long after last working in a
// session they might reasonably come back to it. A day is chosen to cover
// stopping for the night, because the cost of guessing short is real. Resuming
// a session in practice means working in the instance it ran in, so reclaiming
// that instance is what ends practical resumability, and there is no undo.
//
// It applies only to an agent declaring LivenessRecordActivity. An agent whose
// records disappear when a session is deleted has an exact signal and needs no
// grace period, and one that offers neither is spared rather than timed.
const defaultReapIdleGrace = 24 * time.Hour

// reapStderr is where a reap's on-reap runs write: the command's own output
// and their warning lines. A variable so a test can read them.
var reapStderr io.Writer = os.Stderr

// reapIdleGraceFloor is the shortest idle grace NIWA_REAP_IDLE_GRACE can set.
// It is the default itself: the variable can lengthen the window but never
// shorten it, because the session being judged can set its own environment and
// a shorter grace would let it hasten another session's removal. Only tests
// lower it, to watch the rule act without waiting a day.
var reapIdleGraceFloor = defaultReapIdleGrace

// idleGraceWarnOut is where the below-floor warning goes. A variable so a
// test can read it.
var idleGraceWarnOut io.Writer = os.Stderr

// idleGraceFloorWarning prints the below-floor warning once per process, since
// a reap reads the grace once for each instance it judges. A pointer so a test
// can replace it with a fresh one; a sync.Once can't be reset.
var idleGraceFloorWarning = &sync.Once{}

// idleGraceGivenMax caps how much of the given NIWA_REAP_IDLE_GRACE value the
// below-floor warning prints. A value that parses as a duration is short.
const idleGraceGivenMax = 64

// reapIdleGrace resolves the grace period, honoring NIWA_REAP_IDLE_GRACE.
//
// The override exists because the default is a judgment about how people work
// rather than a fact about an agent. A value that will not parse, or is not
// positive, is ignored in favor of the default: a typo here would otherwise
// silently shorten the window before instances are destroyed, which is the one
// direction a misreading must never go. For the same reason a positive value
// below reapIdleGraceFloor is raised to the floor, with one warning line per
// process so whoever set it sees it wasn't used.
func reapIdleGrace() time.Duration {
	env := strings.TrimSpace(os.Getenv("NIWA_REAP_IDLE_GRACE"))
	if env == "" {
		return defaultReapIdleGrace
	}
	d, err := time.ParseDuration(env)
	if err != nil || d <= 0 {
		return defaultReapIdleGrace
	}
	if floor := reapIdleGraceFloor; d < floor {
		idleGraceFloorWarning.Do(func() {
			// The given value came from the environment, which the session
			// being judged can set, so it is scrubbed before it is printed.
			fmt.Fprintf(idleGraceWarnOut, "niwa: warning: NIWA_REAP_IDLE_GRACE=%s is below the %s floor; using %s\n",
				removal.ScrubEvidence(env, idleGraceGivenMax), floor, floor)
		})
		return floor
	}
	return d
}

func init() {
	rootCmd.AddCommand(reapCmd)
}

var reapCmd = &cobra.Command{
	Use:   "reap",
	Short: "Reclaim ephemeral instances whose backing session was deleted",
	Long: `Reclaim ephemeral instances whose session was deleted.

reap enumerates the workspace's instances, joins each against its
session->instance mapping, and force-destroys an instance only when BOTH hold:

  - the instance is marked ephemeral (provisioned for a session), and
  - its session is dead by the liveness rule: the session record its agent
    writes is GONE (the proxy for the developer deleting the session).

Teardown is delete-only. A session that finished its task, went idle, or was
suspended keeps its record -- and so keeps its instance, which stays resumable
-- and is reclaimed only once that record disappears. A non-ephemeral
(developer) instance is NEVER targeted, and an instance is NEVER reaped without
the ephemeral marker.

What proves a session is still there is the launching agent's own business, and
there are three answers. Most agents remove a session's record when you delete
the session, so the record's presence is the proof and the rule above is the
whole story.

An agent that never removes a record cannot be read that way, because the record
outlives the session. For those, reap asks a different question: has anybody
worked in this session lately, and is anything writing to it right now. A
session nobody has touched for longer than the idle grace period, with no writer
holding its lock, is treated as finished with, and the instance is reclaimed.
This is the one path where an instance goes away without you deleting anything,
so the grace period is generous -- a day by default. NIWA_REAP_IDLE_GRACE
can lengthen it but not shorten it: a value under 24h is raised to 24h, and
niwa prints one warning line saying so. A session you keep coming back to keeps its instance:
resuming one moves its record, which starts the clock again.

An agent offering neither signal leaves reap with no evidence, and an instance
whose session cannot be proven gone is never reclaimed. Those are spared, and
reap says so on stderr rather than silently, because they pile up until you
remove them yourself with niwa destroy. Sparing an instance nobody is using
costs a directory; the other mistake costs the work inside it.

A session being gone isn't enough on its own. Before reap removes a mapped
instance, it checks every repository in it and in its session's job
directory (each clone, nested, bare or build-tree repository, submodule
store and worktree) against the clone URL the workspace configuration gives
that clone: a branch or other ref whose commit the URL doesn't show (git
ls-remote), a commit in a repository the configuration gives no URL, any
uncommitted or untracked file, a git error, an unreachable URL, a
repository configuration that names a program, a worktree or work tree
outside the instance, a .git file naming a git directory outside it, or a
directory on another filesystem keeps the instance, and reap prints one
"niwa: kept <instance>: <check> check: ..." line naming what it found.
git runs there with a fixed environment and every repository-named program
turned off, and the instance is left exactly as it was. The exception is a
program added to a repository's configuration between a check and the git
call after it: it can run, and the "kept" line says a program may have run
if the configuration still names it afterward. One reap takes at most 30
seconds over these checks, and judging one instance at most 15 of them. An
instance whose judgment is cut short is kept, and the next reap takes it
after the others; one the reap never started on is left for the next reap,
which takes it before the instances this one reached.

An instance named by more than one session mapping goes only once every one
of those sessions is gone. A mapped Claude session that Claude Code still
lists (claude agents, read once per reap and again right before the first
removal), stopped or running, still exists, so its instance is kept with the
session named; reap never removes a Claude session itself. A listing that
fails keeps the instance too. Every claude call runs from an empty directory
under ~/.niwa.

An instance that passes is checked again right before it goes: reap reads
its session, its processes and every repository again, compares its records
under .niwa with what was there before it was judged (so a keep record
before_remove wrote keeps it), marks the instance
as being removed in its own .niwa/instance.json, and repeats the process,
repository, ref and record checks. Anything that changed in between puts the
marker back and keeps the instance with "changed during the pass" and what
changed. A reap that stops part way leaves a half-removed instance, which
niwa list shows and the next reap finishes. A tombstone an older niwa's
interrupted reap left behind is renamed back by the next reap that finds no
other reap holding it.

The same care applies to a dispatch instance with no mapping at all, which reap
otherwise reclaims on age: it goes through the same checks, so one holding
work, one a damaged session record may name, one marked to be kept
(.niwa/dispatch-retain) or one an agent's records say a worker is still
writing in is left alone.

reap also removes worktrees niwa's WorktreeCreate hook made that are
unchanged since they were created and whose Claude Code session has ended:
the worktree is older than the same grace period, and the session's
transcript is gone or idle for that long. A worktree with any change, or one
made with niwa worktree create, is never removed this way.

When the workspace declares [session.on_reap], its command runs once for each
session reap removes, after the instance is removed, from the
workspace root, with PATH, HOME, NIWA_REAP_KEY,
NIWA_SESSION_ID, NIWA_INSTANCE_PATH (the instance's former path, no longer on
disk) and the names its own env list declares.
Each run is bounded by its timeout (10s by default) and all of one reap's runs
by 30 seconds together. A run that fails, times out or is skipped prints one
"niwa: warning: on-reap for session <id>: ..." line and keeps the session's
record, so a later reap runs the command again. Only a run that started and
failed counts (a non-zero exit, or a kill at its own full timeout): after
ten of them the record is dropped with a final warning. A skip, or a run cut
short because the reap's time ran out before its own timeout did, never
moves it closer. reap also walks the stored session
records, first and on a third of its time, so a record kept by niwa destroy,
by destroy --keep-session, or left behind by an instance deleted by hand gets
its command once its session is gone. An unmapped instance the age backstop reclaims runs no command.

When the workspace declares [session.before_remove], its command runs from
the workspace root immediately before reap removes a mapped instance, with
PATH, HOME, NIWA_REMOVE_PATH, NIWA_REMOVE_STEP, NIWA_SESSION_IDS and the names
its own env list declares. Exit 0 lets the removal go ahead. Any other exit, a
run past its timeout (10s by default), a command that can't start, or 30
seconds of one reap's runs used up keeps the instance and its record, and reap
prints one "niwa: kept <instance>: ..." line saying why. The next reap asks
again. The command's own output is never printed; only its last line is
quoted, as the reason.

An instance reap keeps whose session is gone or stopped loses its idle build
trees: git-ignored directories carrying a CACHEDIR.TAG, or ones a repository
declares in build_trees, with no process in them, no repository inside and
no write within [session.removal] trim_after (24h by default). Each trim asks
the pre-removal command with NIWA_REMOVE_STEP=trim, and none runs while a
root niwa apply holds the workspace's apply lock. trim = false turns it off.
The count line on stderr says how many trees were trimmed.

reap runs on demand and is also invoked opportunistically at the start of
niwa create, niwa dispatch, and niwa watch so session fan-out self-bounds.

With --verdict-only, reap removes nothing. It asks, for every instance of the
workspace or only the <instance> named, the question niwa destroy and niwa
cleanup ask: what would keep it? It asks the workspace's before_remove
command once (it may refuse or fail to answer), lists the running sessions,
scans the linked worktrees and the repositories, with the forge's findings,
and applies the removal rule, with liveness on, which destroy leaves out. It
prints each instance's verdict (keep or reap) and every item that keeps it:
the check that named it (gate, session, scan, forge, lock, or one of the
rule's own checks), its paths and evidence, and its answer, held when it
holds something or could-not-check when the check couldn't run. The
instance's removal answer is the items' answer together, held beating
could-not-check. A unit whose judgment didn't finish is could-not-check,
never partly removable. The document's judgment member names the families the
question is made of: scan, hand, gate, session, liveness. It also shows the
build trees a trim would remove or keep and the class of every path. An
instance no session mapping names, or a mapping names without being
ephemeral, is judged as niwa destroy judges it: the session listing, the
process tree and the other checks decide, not how reap would have selected
it. The one deliberate difference from destroy is the process-tree check: a
process whose working directory is inside the instance keeps it. The
question reads the instance's lock and never takes it: a lock held by another
command is a could-not-check item, "the instance is being changed". The one
exception is a workspace with [session.over] configured, which asks the over
command under the lock a reap takes. That command, for a stopped unit with no
valid mark, is asked as a reap would ask it, and its answer and the mark it
would write are shown; such a unit is judged on that mark. reap writes no
mark and removes one the command writes during the call. A working unit and a
marked unit aren't asked. It runs the workspace's before_remove and
[session.over] commands, so it is read-only only as far as those commands are;
it runs no on-reap command, settles no session record and sweeps no worktree.
Nothing inside the workspace root is written, object modification times
included; a host mirror outside the root that a repository borrows from may
have its object modification times refreshed by git (a mirror whose own
chain leads back inside the root is copied instead). Each instance gets 30
seconds of its own, with no limit on the whole run, and each verdict is
printed as soon as the instance is judged; one whose time ran out is printed
as not reached, naming the check that ran out of time, and one whose instance
was removed after the pass listed it says so. One run asks GitHub about each
branch once and sends it at most 300 requests. At that limit, at a rate limit
or when GitHub refuses the login it stops asking, and names at the end the
instances with a branch it didn't look up. --json prints the same as a niwa.verdicts/v1
document, in which a reader that ignores unknown members still reads every
older field. When the workspace's removal settings are invalid, or the pass
can't run, or the instances can't be listed or the working directory can't be
read, or a named instance has no unit to judge, it says so on stderr, prints
no verdict in either form and exits 3. Whenever it prints a document, in either
form, it exits 0 whatever the verdicts say; a usage error exits 1, and an
instance name that isn't in the workspace is a usage error (exit 1). An <instance> argument and --json are
accepted only with --verdict-only.`,
	Args:          reapArgs,
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return scrubReapError(runReap(cmd, args))
	},
}

// scrubbedError is an error reap returns, whose text passes
// removal.ScrubEvidence: an error from enumerating instances or reading a
// unit's records can quote a path or a record's contents, and the command's
// caller prints the text. Unwrap keeps the wrapped error, an exit status
// included, visible to errors.As.
type scrubbedError struct{ err error }

func (e *scrubbedError) Error() string { return removal.ScrubEvidence(e.err.Error(), 400) }

func (e *scrubbedError) Unwrap() error { return e.err }

// scrubReapError wraps a non-nil err in scrubbedError.
func scrubReapError(err error) error {
	if err == nil {
		return nil
	}
	return &scrubbedError{err: err}
}

// reapVerdictOnly and reapJSON are reap's --verdict-only and --json.
var (
	reapVerdictOnly bool
	reapJSON        bool
)

func init() {
	reapCmd.Flags().BoolVar(&reapVerdictOnly, "verdict-only", false,
		"judge each instance and print its verdict, removing nothing")
	reapCmd.Flags().BoolVar(&reapJSON, "json", false,
		"with --verdict-only, print the verdicts as a niwa.verdicts/v1 document")
}

// reapArgs checks reap's arguments before anything runs: at most one
// instance, which, like --json, is accepted only with --verdict-only and
// must be a bare instance name.
func reapArgs(_ *cobra.Command, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("reap takes at most one instance argument, got %d", len(args))
	}
	if !reapVerdictOnly {
		if len(args) == 1 {
			return fmt.Errorf("an instance argument (%q) is accepted only with --verdict-only", args[0])
		}
		if reapJSON {
			return fmt.Errorf("--json is accepted only with --verdict-only")
		}
	}
	if len(args) == 1 && strings.ContainsAny(args[0], `/\`) {
		return fmt.Errorf("instance %q holds a path separator; name an instance of this workspace", args[0])
	}
	return nil
}

func runReap(cmd *cobra.Command, args []string) error {
	cwd, err := resolvedCwd()
	if err != nil {
		return reapNoDocument(err)
	}

	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return reapNoDocument(fmt.Errorf("classifying working directory: %w", err))
	}
	if class.WorkspaceRoot == "" {
		return fmt.Errorf("not inside a niwa workspace")
	}
	if reapVerdictOnly {
		var instance string
		if len(args) == 1 {
			instance = args[0]
		}
		return runReapVerdicts(cmd, class.WorkspaceRoot, instance)
	}

	res, err := reapWorkspacePass(class.WorkspaceRoot, time.Now())
	if err != nil {
		return err
	}
	if res.SettingsInvalid {
		// The pass printed why and judged no unit. Nothing was found, so
		// nothing is held; a check that couldn't run is not a count of zero
		// kept. The exit status stays as it was: the hooks and timers that
		// run the reap read it.
		fmt.Fprintln(cmd.ErrOrStderr(), "niwa: could not check: no unit was judged, so none was reaped or kept")
		return nil
	}
	if n := res.Reaped; n > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "Reaped %d orphaned ephemeral instance(s)\n", n)
	}
	// The staged reviews the pass kept, named here rather than in the pass,
	// so the reap that runs under a dispatch, a create or a watch pass
	// doesn't repeat them every time.
	if keeps, err := passReviewKeeps(class.WorkspaceRoot); err == nil {
		reportReviewKeeps(cmd.ErrOrStderr(), class.WorkspaceRoot, keeps)
	}
	// The pass's counts, with what the unit records say is stopped and not
	// retired: one line on standard error, every run.
	fmt.Fprintln(cmd.ErrOrStderr(), countPass(class.WorkspaceRoot, res).reapLine())
	if m := sweepHookWorktrees(class.WorkspaceRoot, defaultJobsDir(), time.Now(), cmd.ErrOrStderr()); m > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "Removed %d unchanged worktree(s) whose session has ended\n", m)
	}
	return nil
}

// The exit codes of niwa reap --verdict-only. A printed document, whatever
// its verdicts say, is exit 0: a keep is an answer, not a failure. When no
// document could be produced (the removal settings are invalid, or the pass
// couldn't run, the instances or the working directory couldn't be read, or a
// named instance has no unit to judge) nothing is printed to standard output,
// the reason goes to standard error and the exit code is
// reapVerdictsNoDocumentExit. A usage error (an unknown flag, a bad or
// unknown instance argument, a directory outside a workspace) keeps the exit
// code every niwa usage error has, reapVerdictsUsageExit.
const (
	reapVerdictsUsageExit      = 1
	reapVerdictsNoDocumentExit = 3
)

// runPassFunc is the pass runReapVerdicts runs; a test swaps it to hand back
// a pass that judged no unit. It reads session facts, so the reader guard in
// removal_facts_test.go lists it and every caller of it by name.
var runPassFunc = runPass

// reapNoDocument is the error of a failure that produced no verdict document.
// Under --verdict-only it carries reapVerdictsNoDocumentExit, so a program
// reading the exit code can tell it from a usage error; otherwise it is err
// itself, with the exit code every niwa error has.
func reapNoDocument(err error) error {
	if !reapVerdictOnly {
		return err
	}
	return &sessionattach.ExitCodeError{Code: reapVerdictsNoDocumentExit, Msg: err.Error()}
}

// runReapVerdicts is `niwa reap --verdict-only`: one verdict-only pass over
// the workspace's instances, or the one named, printed to the command's
// output as text or, with --json, as a niwa.verdicts/v1 document. It runs
// no worktree sweep: that sweep removes worktrees, and this mode removes
// nothing.
func runReapVerdicts(cmd *cobra.Command, workspaceRoot, instance string) error {
	if instance != "" {
		instances, err := workspace.EnumerateInstances(workspaceRoot)
		if err != nil {
			return reapNoDocument(fmt.Errorf("enumerating instances: %w", err))
		}
		found := false
		for _, dir := range instances {
			if filepath.Base(dir) == instance {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("no instance named %q in this workspace", instance)
		}
	}
	jobsDir, jobsErr := passJobsRoot()
	// The pass has no shared deadline here: each instance gets a budget of
	// its own, so every instance is judged or named as cut short however
	// many there are. The text form prints each verdict as soon as it is
	// judged, so a person watching sees the pass move.
	scope := passScope{JobsDir: jobsDir, JobsErr: jobsErr, Now: time.Now(), Instance: instance, NoPassDeadline: true, GateWarnings: reapStderr}
	streamed := 0
	if !reapJSON {
		scope.OnVerdict = func(v unitVerdict) {
			printVerdictsText(cmd.OutOrStdout(), []unitVerdict{v})
			streamed++
		}
	}
	res, err := runPassFunc(context.Background(), workspaceRoot, passVerdictOnly, scope)
	if err != nil {
		// No document could be produced: nothing went to stdout.
		return &sessionattach.ExitCodeError{Code: reapVerdictsNoDocumentExit, Msg: err.Error()}
	}
	if res.SettingsInvalid {
		// The pass printed why on stderr and judged nothing. Nothing goes
		// to stdout in either form: an empty document would read as a
		// workspace with no instances. The exit status says it failed.
		return &sessionattach.ExitCodeError{Code: reapVerdictsNoDocumentExit}
	}
	if instance != "" && len(res.Verdicts) == 0 {
		// The instance was named and listed, yet the pass found no unit
		// for it (it went away, or has no readable record). An empty
		// document would read as a workspace with nothing to judge.
		return &sessionattach.ExitCodeError{Code: reapVerdictsNoDocumentExit,
			Msg: fmt.Sprintf("no unit to judge for instance %q: it has no readable instance record or it was removed since", instance)}
	}
	if reapJSON {
		return printVerdictsJSON(cmd.OutOrStdout(), res.Verdicts, res.LookupStop)
	}
	if streamed < len(res.Verdicts) {
		printVerdictsText(cmd.OutOrStdout(), res.Verdicts[streamed:])
	}
	printLookupStop(cmd.OutOrStdout(), res.LookupStop)
	return nil
}

// reapNotice is what a reclaimed instance says about itself, empty when the
// reclamation needs no explanation.
//
// Most reclamations follow something the developer did: they deleted the
// session, and the instance going with it is the thing they asked for. A count
// is enough for that. Reclaiming on idleness follows nothing they did -- they
// walked away, and a directory disappeared -- so that one names the instance
// and the rule. Learning it from a resume into a missing directory instead is
// the failure this line exists to prevent.
type reapNotice struct {
	Name   string
	Reason string
}

// reapTarget pairs an instance the reaper has selected for reclamation with the
// session mapping that justifies it. The session id is carried so the mapping
// entry can be deleted after the instance is destroyed.
type reapTarget struct {
	SessionID    string
	InstancePath string

	// Agent is the mapping's recorded agent, carried so the verdict can be
	// re-asked immediately before the destroy without re-reading the mapping.
	Agent string

	// Notice explains the reclamation when it followed nothing the developer
	// did, and is zero otherwise. See reapNotice.
	Notice reapNotice

	// Mapping is the whole session mapping, which the on-reap command reads
	// the reap key from and which is kept when that command fails.
	Mapping workspace.SessionMapping
}

// maxSparedNamesListed bounds how many instance names one line carries before
// it stops naming them individually.
const maxSparedNamesListed = 3

// reportSparedInstances says what the sweep left alone and why.
//
// It goes to stderr rather than to the command's own output because the sweep
// runs at the top of a dispatch, a create, and a watch -- underneath something
// the developer actually asked for -- so this is a note about the sweep rather
// than a result of that command.
//
// It is deliberately two lines rather than one per instance. The condition is
// permanent: an instance whose liveness cannot be read is spared on every sweep
// forever, and every sweep runs under a command somebody ran for another
// reason. A report that grew with the number of spared instances would be
// training to ignore it within a day, and a warning nobody reads crowds out
// the ones they would have read.
//
// The headline speaks for this sweep and leaves what happened to the reason.
// Three different things land here -- an instance whose agent offers no
// liveness signal at all, one whose turn finished and left work niwa could not
// attach to a session, and one whose liveness could not be read this time --
// so a headline that asserted any of them would print something false about
// the others every time they came up.
//
// The last of those is why the headline stopped claiming no sweep will ever
// reclaim these. That was true while every reason here was permanent. An
// unreadable probe is not: a stat that failed once may answer next time, and a
// sweep that says the instance is yours forever would be sending the developer
// to niwa destroy for a condition that may already have cleared.
func reportSparedInstances(w io.Writer, spared []sparedInstance) {
	if len(spared) == 0 {
		return
	}
	// Names and reasons come from the instances and the records in them, so
	// each passes removal.ScrubEvidence: a reason before it is grouped, so
	// two that differ only in what scrubbing removes share a line, and
	// again, unchanged, where it is printed; a name where it is printed.
	type sparedKey struct{ answer, reason string }
	byReason := map[sparedKey][]string{}
	var order []sparedKey
	held, failed := false, false
	for _, s := range spared {
		key := sparedKey{answer: s.Answer, reason: removal.ScrubEvidence(s.Reason, 200)}
		if key.answer != clidoc.AnswerCouldNotCheck {
			key.answer = clidoc.AnswerHeld
			held = true
		} else {
			failed = true
		}
		if _, seen := byReason[key]; !seen {
			order = append(order, key)
		}
		byReason[key] = append(byReason[key], s.Name)
	}
	for _, key := range order {
		reason := key.reason
		names := byReason[key]
		listed := names
		suffix := ""
		if len(listed) > maxSparedNamesListed {
			listed = listed[:maxSparedNamesListed]
			suffix = fmt.Sprintf(" and %d more", len(names)-maxSparedNamesListed)
		}
		fmt.Fprintf(w, "niwa: kept %d instance(s) this sweep would not reclaim (%s%s): %s: %s\n",
			len(names), scrubJoined(listed, 80), suffix, keptWord(key.answer), removal.ScrubEvidence(reason, 200))
	}
	// The name rather than the path, because that is what the command takes.
	// A kept instance holds something its session left; one niwa couldn't
	// check isn't known to be anyone's, so its hint is to look again.
	if held {
		fmt.Fprintf(w, "niwa: reclaim one with `niwa destroy <name>` when you are done with its session\n")
	}
	if failed {
		fmt.Fprintf(w, "niwa: a check couldn't run for some of them; the next reap asks again\n")
	}
}

// scrubJoined joins names with ", ", each through removal.ScrubEvidence cut
// to max characters.
func scrubJoined(names []string, max int) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = removal.ScrubEvidence(n, max)
	}
	return strings.Join(out, ", ")
}

// sparedInstance is an instance the sweep left alone -- because it could not
// read whether the session was still there, or because the instance is marked
// to be kept -- with the reason in the words a user needs to understand why
// their disk is not getting emptier.
//
// Name rather than path, because `niwa destroy` takes a name and a report that
// prints one thing while telling you to type another is a report you have to
// translate before you can act on it.
type sparedInstance struct {
	Name   string
	Reason string
	// Answer is held for an instance kept for something found in it, and
	// could-not-check for one kept because a read couldn't finish. Empty reads
	// as held.
	Answer string
}

// recordedSessionAnswer is the answer of an instance spared for a recorded
// session: a record of an agent that never removes one is something found,
// and a store niwa can't find or a record it can't read is a check that
// couldn't run.
func recordedSessionAnswer(reason string) string {
	if strings.Contains(reason, "never removes a session's record") {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// sessionVerdict is what the sweep concluded about the session behind a
// mapping. Three answers, and the third is not a shade of the second: an
// instance whose session is gone is reclaimed, and one whose session cannot be
// read is left alone.
// It is removal.SessionVerdict, the verdict the removal rule's liveness
// reading gives.
type sessionVerdict = removal.SessionVerdict

const (
	// sessionIsLive means the session is still there -- running, between
	// turns, or waiting to be come back to.
	sessionIsLive = removal.SessionLive

	// sessionIsGone means the session has been proven finished with.
	sessionIsGone = removal.SessionGone

	// sessionIsUnreadable means no conclusion was reached.
	sessionIsUnreadable = removal.SessionUnreadable
)

// sessionState decides which of the three a mapping is in, by asking the
// launching agent's own declaration what proves a session is still there.
//
// The rule is the declaration's, not this function's, and that is the whole
// shape: a second agent arrives answered by whichever kind it declares, and an
// agent declaring a kind this build does not know is unreadable rather than
// silently reclaimed. Three shapes never get as far as a kind at all -- a
// mapping written by something this build does not recognize, an agent niwa
// launches no worker for and so keeps no records of, and an agent that declares
// no readable signal -- and all three mean the same thing here.
//
// The decision is removal.SessionState, which the removal rule's liveness
// reading makes; this resolves its environment the way the sweep always has.
func sessionState(recorded, sessionID, jobsDir, instancePath string, now time.Time) (sessionVerdict, string) {
	return removal.SessionState(livenessEnv(jobsDir, now), recorded, sessionID, instancePath)
}

// selectReapTargets joins the workspace's instances against their session
// mappings and returns the targets eligible for reclamation. An instance is
// eligible only when it is marked ephemeral AND its session is dead by
// sessionLive (DESIGN Decision 6, R11).
//
// The join is keyed on instance_path: EnumerateInstanceRecords supplies the set
// of instances actually on disk (and whether each is ephemeral), while the
// mapping supplies the session_id liveness key. An instance with no mapping is
// never a target (no session to declare dead, and no ephemeral provenance). A
// mapping whose instance is gone from disk is skipped here;
// selectStoredMappingTargets walks those.
//
// This function performs NO destruction and touches no instance directory, so
// the selection logic is unit-testable against fixture mappings and a fixture
// jobs tree, independent of the real destroy path.
func selectReapTargets(workspaceRoot, jobsDir string, now time.Time) ([]reapTarget, []sparedInstance, error) {
	var unreadable []sparedInstance

	records, err := workspace.EnumerateInstanceRecords(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("enumerating instances: %w", err)
	}

	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("listing session mappings: %w", err)
	}
	byPath := mappingsByInstance(mappings)

	var targets []reapTarget
	for _, rec := range records {
		// Never target a developer instance. The ephemeral marker is the
		// load-bearing guard: without it, no TTL or dead session can justify
		// reclamation.
		if !rec.Ephemeral {
			continue
		}

		// Double-check a mapping itself carries the ephemeral marker. The
		// record's Ephemeral flag is derived from the store, but reading it
		// straight off the mapping keeps the never-reap-non-ephemeral guarantee
		// local to this decision. Marked ephemeral by the store but with no
		// such mapping to read a session id from: skip rather than guess.
		// Without a session id the liveness rule cannot run, and reaping on
		// the marker alone would risk an instance whose session is still live.
		named := byPath[filepath.Clean(rec.Path)]
		mapping, ok := firstEphemeral(named)
		if !ok {
			continue
		}
		if why := unplacedMapping(mappings, rec.Path); why != "" {
			unreadable = append(unreadable, sparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		// Which liveness rule applies is the launching agent's own
		// declaration, and the mapping records which agent that was. An agent
		// niwa launches no worker for, one whose sessions leave no signal that
		// distinguishes a live session from a deleted one, or a mapping whose
		// recorded agent will not parse at all, each give this reaper no
		// evidence -- and with no evidence it must not act. Sparing an instance
		// nobody is using costs a directory; reclaiming one a resumable session
		// still lives in costs the work in it, which is the failure this whole
		// rule exists to prevent.
		//
		// It is reported rather than skipped in silence, for the reason
		// reportSparedInstances gives: this is the runtime half of a gap the
		// capability table declares, and a declared gap nobody can observe
		// while it is happening is only half declared.
		verdict, reason := sessionState(mapping.Agent, mapping.SessionID, jobsDir, rec.Path, now)
		name := mapping.InstanceName
		if name == "" {
			name = filepath.Base(rec.Path)
		}
		switch verdict {
		case sessionIsUnreadable:
			unreadable = append(unreadable, sparedInstance{Name: name, Reason: reason, Answer: clidoc.AnswerCouldNotCheck})
			continue
		case sessionIsLive:
			// Still there -- running, between turns, or waiting to be come
			// back to. Only a session proven finished with is reclaimed.
			continue
		}
		// One instance can be named by more than one mapping: a stopped
		// worker continued in the same instance, say, beside the session it
		// continued. The instance goes only once every session mapped to it
		// is gone; judging one of them alone would take a stopped session's
		// instance while that session still exists (#534).
		if v, r := otherMappingsState(named, mapping, jobsDir, rec.Path, now); v != sessionIsGone {
			if v == sessionIsUnreadable {
				unreadable = append(unreadable, sparedInstance{Name: name, Reason: r, Answer: clidoc.AnswerCouldNotCheck})
			}
			continue
		}
		var notice reapNotice
		if reason != "" {
			notice = reapNotice{Name: name, Reason: reason}
		}

		// Defense in depth against the data-loss class this reaper fixes: even
		// if the mapping-keyed liveness rule above reads the session as dead
		// (a stale or mis-keyed mapping), never destroy an instance a live
		// Claude Code session is currently rooted in. A dispatched worker
		// launches with cmd.Dir == its instance, so its job-state cwd points at
		// the instance directory; if any present job's cwd resolves inside this
		// instance, a session is still working there and it must be spared.
		//
		// The record check is the same guard read agent-neutrally, for a worker
		// whose harness keeps no job state niwa can see. An instance that
		// reaches this line had its mapped session read as gone above, so
		// nothing about it has been reported yet. A reason the guard gives --
		// another agent's store niwa can't find, or one it can't read -- is
		// reported, since otherwise the instance would be kept on every sweep
		// with nothing saying why (niwa#983). A plain rooted worker gives no
		// reason and needs none: the instance goes when the worker does.
		if instanceHasLiveJob(jobsDir, rec.Path) {
			continue
		}
		if why, recorded := instanceHasRecordedSession(rec.Path, now); recorded {
			if why != "" {
				unreadable = append(unreadable, sparedInstance{Name: name, Reason: why, Answer: recordedSessionAnswer(why)})
			}
			continue
		}

		targets = append(targets, reapTarget{
			SessionID:    mapping.SessionID,
			InstancePath: rec.Path,
			Agent:        mapping.Agent,
			Notice:       notice,
			Mapping:      mapping,
		})
	}

	return targets, unreadable, nil
}

// unplacedMapping is why instancePath can't be called unmapped, or judged by
// the sessions mapped to it alone: a mapping whose recorded path can't be
// resolved might name it. It is "" when there is none.
func unplacedMapping(mappings []workspace.SessionMapping, instancePath string) string {
	for _, m := range mappings {
		if m.MayName(filepath.Base(instancePath)) {
			return fmt.Sprintf("session mapping %s may name it, but the instance path it records can't be resolved (%s)", m.SessionID, m.PathUnread)
		}
	}
	return ""
}

// unreadMayName is why instancePath can't be called unmapped while a session
// record in the workspace can't be read or parsed: which instance such a
// record names can't be told, so it may be this one. It is "" when every
// record was read, and when a readable one names the instance, which is then
// judged by the sessions it is known to have. mappings and unread are one
// ReadSessionStore reading, and instancePath is spelled under the root.
func unreadMayName(mappings []workspace.SessionMapping, unread []error, instancePath string) string {
	if len(unread) == 0 {
		return ""
	}
	path := filepath.Clean(instancePath)
	for _, m := range mappings {
		if m.InstancePath != "" && filepath.Clean(m.InstancePath) == path {
			return ""
		}
	}
	return "a damaged record may name it; " + repairRecordStep(unread)
}

// repairRecordStep is what a person does about the session records in unread,
// then the first of them, why it can't be read and how many more there are.
// Removing the file is safe only once no session uses the instance it named:
// without the record that instance reads as one no session owns, and the next
// command may remove it. Some callers cut the reason at 200 characters, so the
// step comes first and is short enough to leave the file's name whole
// (TestDamagedRecord_TheReapLineNamesTheFile).
func repairRecordStep(unread []error) string {
	more := ""
	if n := len(unread) - 1; n > 0 {
		more = fmt.Sprintf("; %d more like it", n)
	}
	return "repair the file, or remove it from <workspace root>/.niwa/sessions once no session uses the instance: " +
		unread[0].Error() + more
}

// unownedWhy is why instancePath can't be called unmapped: a mapping that
// can't be placed (unplacedMapping), or a record that can't be read
// (unreadMayName). It is "" when neither may name it.
func unownedWhy(mappings []workspace.SessionMapping, unread []error, instancePath string) string {
	if why := unplacedMapping(mappings, instancePath); why != "" {
		return why
	}
	return unreadMayName(mappings, unread, instancePath)
}

// mappingsByInstance groups mappings by the cleaned instance path each names,
// keeping every mapping in the store's order. A mapping that names no
// instance is left out.
func mappingsByInstance(mappings []workspace.SessionMapping) map[string][]workspace.SessionMapping {
	byPath := make(map[string][]workspace.SessionMapping, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			p := filepath.Clean(m.InstancePath)
			byPath[p] = append(byPath[p], m)
		}
	}
	return byPath
}

// firstEphemeral is the first of mappings that carries the ephemeral marker.
func firstEphemeral(mappings []workspace.SessionMapping) (workspace.SessionMapping, bool) {
	for _, m := range mappings {
		if m.Ephemeral {
			return m, true
		}
	}
	return workspace.SessionMapping{}, false
}

// otherMappingsState judges every mapping in named except judged, the one
// already read, and returns live when any of their sessions is live,
// unreadable with its reason when none is live and one can't be read, and
// gone when every one is gone (or there is none). A live session decides it
// before an unreadable one, since a live one is left alone without a word.
func otherMappingsState(named []workspace.SessionMapping, judged workspace.SessionMapping, jobsDir, instancePath string, now time.Time) (sessionVerdict, string) {
	verdict, reason := sessionIsGone, ""
	for _, m := range named {
		if m.SessionID == judged.SessionID {
			continue
		}
		switch v, r := sessionState(m.Agent, m.SessionID, jobsDir, instancePath, now); v {
		case sessionIsLive:
			return sessionIsLive, ""
		case sessionIsUnreadable:
			if verdict != sessionIsUnreadable {
				verdict, reason = sessionIsUnreadable, r
			}
		}
	}
	return verdict, reason
}

// selectStoredMappingTargets walks the stored session mappings for the ones
// whose instance is no longer on disk and whose session is gone, so the
// on-reap command runs for them. Three kinds of mapping land here: one kept
// because `niwa destroy` found its session still running, one kept by
// `niwa destroy --keep-session`, and one whose instance was deleted by hand.
// A mapping kept because an earlier on-reap run failed lands here too, which
// is how the command is run again.
//
// Nothing is destroyed for these, since there is no instance left. A mapping
// whose session is live or can't be read is left alone without a word: it
// names no instance a developer could act on, and the next reap asks again.
func selectStoredMappingTargets(workspaceRoot, jobsDir string, now time.Time) ([]workspace.SessionMapping, error) {
	records, err := workspace.EnumerateInstanceRecords(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("enumerating instances: %w", err)
	}
	onDisk := make(map[string]bool, len(records))
	for _, rec := range records {
		onDisk[filepath.Clean(rec.Path)] = true
	}
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("listing session mappings: %w", err)
	}

	var out []workspace.SessionMapping
	for _, m := range mappings {
		// A niwa watch review's mapping is settled by niwa watch discard,
		// which runs the on-reap command and deletes it with the staged
		// record; the watch pass drops one whose record and instance are
		// both gone.
		if m.Origin == workspace.MappingOriginWatch {
			continue
		}
		if m.InstancePath != "" {
			path := filepath.Clean(m.InstancePath)
			if onDisk[path] {
				continue
			}
			// Gone from the instance list but still on disk: the directory
			// is there under a spelling the enumeration doesn't produce (a
			// symlinked path, say), or it isn't an instance any more. Either
			// way this walk can't say the instance is gone, and running the
			// command would close a session's state while its directory
			// may still be in use. Leaving the mapping costs one record.
			if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
				continue
			}
		}
		if verdict, _ := sessionState(m.Agent, m.SessionID, jobsDir, m.InstancePath, now); verdict != sessionIsGone {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// settleStoredMapping runs the on-reap command for one mapping
// selectStoredMappingTargets chose and settles the mapping, under the lock of
// the instance the mapping names.
//
// The selection is stale by the time it is acted on: other mappings are
// settled first, and in that window a `niwa resume` can
// restore the instance, write a new mapping for the session and launch into
// it. Running the command then would close a live session's state, and a
// successful run would delete the mapping resume just wrote. So the lock is
// taken first, and only then is everything that justified the settlement read
// again: the instance is still absent, the session is still gone and the
// mapping on disk is still the one selection read. The lock is held through
// the run and the mapping's deletion or update.
//
// A held lock spares the mapping for this sweep with one "niwa: kept" line
// naming the holder; a mapping that changed is spared with a "niwa: kept"
// line saying so. An instance that came back or a session that is live again
// is left alone without a word, as selection leaves it. The next reap asks
// again in every case.
func settleStoredMapping(workspaceRoot, jobsDir string, m workspace.SessionMapping, onReap *onReapStep) {
	if m.InstancePath != "" {
		release, err := takeInstanceLock(m.InstancePath, "reap")
		if err != nil {
			reportInstanceLockKept(reapStderr, m.InstancePath, err)
			return
		}
		defer release()

		if _, err := os.Lstat(filepath.Clean(m.InstancePath)); !os.IsNotExist(err) {
			return
		}
	}
	if verdict, _ := sessionState(m.Agent, m.SessionID, jobsDir, m.InstancePath, time.Now()); verdict != sessionIsGone {
		return
	}
	current, err := workspace.ReadSessionMapping(workspaceRoot, m.SessionID)
	if err != nil {
		// Gone already (another command settled it) or unreadable: either
		// way there is nothing this sweep can settle safely.
		return
	}
	if !sameSessionMapping(current, m) {
		name := m.SessionID
		if m.InstancePath != "" {
			name = filepath.Base(m.InstancePath)
		}
		// Something found: the record differs from the one the reap read.
		fmt.Fprintf(reapStderr, "niwa: kept %s: %s: its session record changed while the reap ran; the next reap asks again\n",
			removal.ScrubEvidence(name, 80), keptWord(clidoc.AnswerHeld))
		return
	}
	onReap.settle(current)
}

// sameSessionMapping reports whether a and b record the same mapping, field
// for field as they would be written. Encoding both compares times by their
// written form, which a decoded time.Time's location pointer would not.
func sameSessionMapping(a, b workspace.SessionMapping) bool {
	ea, errA := json.Marshal(a)
	eb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ea, eb)
}

// reapWorkspace selects and reclaims orphaned ephemeral instances under
// workspaceRoot, returning the count actually destroyed. It is a thin call
// into runPass, which first settles stored mappings on their share of the
// pass, then takes each mapped unit whose session is gone through the
// removal rule before the workspace's pre-removal command and the destroy,
// and then sweeps launch records and runs the backstop as before.
func reapWorkspace(workspaceRoot, jobsDir string, now time.Time) (int, error) {
	res, err := runPass(context.Background(), workspaceRoot, passActAll, passScope{JobsDir: jobsDir, Now: now})
	return res.Reaped, err
}

// passHomeDir is the home directory a pass resolves the jobs root from. A
// variable so a test can make it fail.
var passHomeDir = os.UserHomeDir

// passJobsRoot resolves a pass's jobs root once, as Claude Code resolves
// it: under CLAUDE_CONFIG_DIR when the variable is set, ~/.claude/jobs
// otherwise. The pass reads liveness and finds each unit's job directory
// under this one root. A home directory that can't be resolved is an
// error whatever the variable says, so the pass keeps every unit with the
// reason named rather than guess where Claude Code keeps its sessions.
func passJobsRoot() (string, error) {
	home, err := passHomeDir()
	if err != nil {
		return "", fmt.Errorf("the home directory can't be resolved: %v", err)
	}
	return removal.ResolveJobsRoot(os.LookupEnv, home)
}

// reapWorkspaceResolved is reapWorkspace with the jobs root resolved for
// the pass. A root that can't be resolved keeps every unit and removes
// nothing.
func reapWorkspaceResolved(workspaceRoot string, now time.Time) (int, error) {
	res, err := reapWorkspacePass(workspaceRoot, now)
	return res.Reaped, err
}

// reapWorkspacePass is reapWorkspaceResolved returning the whole pass
// result, for the callers that print its counts.
func reapWorkspacePass(workspaceRoot string, now time.Time) (passResult, error) {
	jobsDir, jobsErr := passJobsRoot()
	return runPass(context.Background(), workspaceRoot, passActAll, passScope{JobsDir: jobsDir, JobsErr: jobsErr, Now: now})
}

// backstopTarget is an instance the marker+TTL backstop has selected. Unlike a
// reapTarget it carries no session id: a backstop target is by definition
// unmapped, so there is no mapping entry to delete after the destroy.
type backstopTarget struct {
	InstancePath string
}

// selectBackstopTargets enumerates the on-disk instances under workspaceRoot and
// returns those eligible for the name+TTL backstop. An instance is eligible only
// when ALL of the following hold:
//
//   - its base directory name is a dispatch instance name (isDispatchInstanceName
//     -- the purely structural "<config>+-<8hex>" or "<config>+<slug>-<8hex>", regex
//     "\+[a-z0-9_]*-[0-9a-f]{8}$", no "disp" literal). This NAME, not a marker file, is the
//     eligibility signal: provisionInstanceFunc creates the directory atomically,
//     so a dispatch instance is recognizable the instant it exists. That closes
//     the SIGKILL-before-marker window a marker-file-only gate left open (an
//     instance unmapped AND unmarked -> formerly an unreclaimable orphan).
//   - it has NO session mapping (joined by instance path against the mappings
//     ReadSessionStore could read; absent means unmapped, the SIGKILL-orphan
//     shape the backstop exists for). A MAPPED dispatch instance is a successful
//     dispatch owned by the primary sweep and is never touched here.
//   - no session record may name it whose path can't be placed
//     (unplacedMapping) or that can't be read (unreadMayName). The second is
//     asked last, of an instance every other condition lets go. Either way the
//     instance is reported, not taken.
//   - its age exceeds dispatchBackstopTTL. Age is read from the pending-marker's
//     embedded RFC3339 timestamp when the marker exists and parses (precise);
//     otherwise it FALLS BACK to the instance directory's mtime (the
//     SIGKILL-before-marker case, and the malformed-marker case). Either source
//     must show age > TTL; a present-but-malformed marker does NOT spare the
//     instance forever -- it falls back to mtime.
//   - NO worker is rooted in it, by either of the two readings niwa has. An
//     unmapped dispatch instance is NOT necessarily an orphan: a worker that
//     outlives the TTL, or one whose mapping is missing, is still alive. A
//     dispatched worker launches with cmd.Dir == its instance, so its job-state
//     cwd points at the instance directory; instanceHasLiveJob spares any
//     instance a present job's cwd resolves inside. That reads one agent's
//     harness state, so instanceHasRecordedSession asks every launchable agent's
//     session store the same question and spares on a hit there too -- an
//     instance may hold a detached worker whose harness niwa cannot see at all.
//     Together these are the load-bearing guard that stops the backstop from
//     reaping a live instance -- including the caller's own -- on name+age alone
//     (the data-loss class this fix closes). The TTL alone was unsafe: a
//     dispatched session can live for hours, far past the 30-minute TTL.
//
// The second reading costs something, and the cost is returned rather than
// swallowed. For an agent that never removes a session's record, "a worker is
// rooted here" stays true forever, so such an instance is spared on every sweep
// until somebody destroys it by hand. Those instances come back in the spared
// list with the reason to print. See instanceHasRecordedSession for why the
// answer is not to weaken the guard.
//
// A developer instance ("<config>", "<config>-2"), a hook-created instance
// ("<config>-<sessionhex>", no "+" marker), and a create instance
// ("<config>+<slug>", no trailing "-<8hex>") never match the name predicate,
// so they are never touched regardless of age or mapping. This function performs
// no destruction, so it is unit-testable against fixture instances, a fixture
// jobs tree, and an injectable now.
func selectBackstopTargets(workspaceRoot, jobsDir string, now time.Time) ([]backstopTarget, []sparedInstance, error) {
	var spared []sparedInstance

	records, err := workspace.EnumerateInstanceRecords(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("enumerating instances: %w", err)
	}

	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("listing session mappings: %w", err)
	}
	mappedPaths := make(map[string]bool, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			mappedPaths[m.InstancePath] = true
		}
	}

	var targets []backstopTarget
	for _, rec := range records {
		// The dispatch instance NAME is the eligibility signal. A non-dispatch
		// name (developer or hook-created instance) is never a backstop target.
		if !isDispatchInstanceName(filepath.Base(rec.Path)) {
			continue
		}

		// A mapped instance is owned by the primary sweep; the backstop never
		// touches it, regardless of age.
		if mappedPaths[rec.Path] {
			continue
		}
		// Nor one a mapping might name whose path can't be resolved: such an
		// instance isn't known to be unmapped.
		if why := unplacedMapping(mappings, rec.Path); why != "" {
			spared = append(spared, sparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		// An instance marked to be kept (.niwa/dispatch-retain) is a
		// candidate like any other: the removal rule's hold check keeps it,
		// and the pass prints it as a kept line with the recorded reason.

		created, ok := dispatchInstanceAge(rec.Path)
		if !ok {
			// Neither the marker timestamp nor the directory mtime is readable:
			// fail safe and skip rather than reap on an age we cannot establish.
			continue
		}

		if now.Sub(created) < dispatchBackstopTTL {
			// A healthy in-flight dispatch: younger than the TTL. Spare it (R38).
			continue
		}

		// A worker may still be rooted in this instance even though it is
		// unmapped and past the TTL (a long-lived one, or one whose mapping is
		// absent). The backstop must never delete an instance out from under a
		// running worker -- doing so was the data-loss bug (it reaped the
		// caller's own live instance mid-dispatch).
		//
		// instanceHasLiveJob reads one agent's harness state;
		// instanceHasRecordedSession asks every launchable agent's own declared
		// session store the same question, which is what keeps a worker in an
		// agent whose sessions live somewhere else entirely from having its
		// working directory destroyed underneath it.
		//
		// The two overlap for the agent whose declared store IS the jobs
		// directory. Both compare canonical paths, so a cwd recorded under
		// another spelling of the instance counts for either.
		if instanceHasLiveJob(jobsDir, rec.Path) {
			continue
		}
		if reason, recorded := instanceHasRecordedSession(rec.Path, now); recorded {
			// A permanent spare is reported; a temporary one is not, and an
			// agent answered by activity is temporary -- the sparing ends when
			// the session goes untouched for the grace period. See
			// instanceHasRecordedSession for what each kind means here.
			if reason != "" {
				spared = append(spared, sparedInstance{Name: filepath.Base(rec.Path), Reason: reason, Answer: recordedSessionAnswer(reason)})
			}
			continue
		}

		// Nor one a record that can't be read may name. It is asked last, so
		// only an instance the backstop would take is reported: a damaged
		// record may name any instance.
		if why := unreadMayName(mappings, unread, rec.Path); why != "" {
			spared = append(spared, sparedInstance{Name: filepath.Base(rec.Path), Reason: why, Answer: clidoc.AnswerCouldNotCheck})
			continue
		}

		targets = append(targets, backstopTarget{InstancePath: rec.Path})
	}

	return targets, spared, nil
}

// dispatchInstanceAge returns the creation time the backstop ages a dispatch
// instance against. It prefers the pending-marker's embedded RFC3339 timestamp
// (precise; written by dispatch at create time), read through the removal
// rule's shared reader: opened without following a link, owned by the user,
// a regular file under its cap. It FALLS BACK to the instance directory's
// own mtime, read with Lstat, when the marker is absent, refused by that
// reader or malformed -- the SIGKILL-before-marker case the name-keyed
// backstop exists to cover. An instance whose directory is itself a link,
// or can't be read, has no age (zero, false), and the caller fails safe and
// leaves it alone.
func dispatchInstanceAge(instancePath string) (time.Time, bool) {
	info, err := os.Lstat(instancePath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return time.Time{}, false
	}
	if ts, ok := removal.ReadDispatchPending(instancePath); ok {
		return ts, true
	}
	return info.ModTime(), true
}

// reapBackstop selects dispatch-named, unmapped, past-TTL orphan instances
// under workspaceRoot and takes each through the removal rule, the gate
// (step reap-backstop), the flip, the re-read and the removal, as the
// pass does after its mapped units, returning the count removed. It is that
// stage of a pass run on its own, under the pass's deadline. There is no
// mapping to delete (a backstop target is unmapped by definition). jobsDir
// feeds the two rooted-worker guards, read under each instance's lock, so a
// live-but-unmapped instance is never reclaimed.
func reapBackstop(workspaceRoot, jobsDir string, now time.Time) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), passDeadline)
	defer cancel()
	cfg, cfgErr := loadWorkspaceConfig(workspaceRoot)
	if removalSettingsInvalid(cfgErr) {
		return 0, nil
	}
	a := newBackstopActor(ctx, workspaceRoot, jobsDir, now, cfg, cfgErr)
	defer a.close()
	var res passResult
	err := a.backstop(now, &res)
	return res.Reaped, err
}

// newBackstopActor is the actor reapBackstop runs with. It carries the
// pass's clock reading, so the rule's Policy.Now is that reading as it is
// for the mapped units.
func newBackstopActor(ctx context.Context, workspaceRoot, jobsDir string, now time.Time, cfg *config.WorkspaceConfig, cfgErr error) *passActor {
	return &passActor{ctx: ctx, root: workspaceRoot, jobsDir: jobsDir, now: now, cfg: cfg, cfgErr: cfgErr, lockHolder: "reap"}
}

// reapOpportunistically runs the reaper as a best-effort side effect at the
// start of niwa create so session fan-out self-bounds (DESIGN Decision 6, R5,
// R11). It NEVER returns an error: a reap failure must not block create.
// Failures are swallowed (the on-demand `niwa reap` surfaces them); only
// successful reclamations are noted on stderr. skipAdmission is the launch's
// --skip-admission, for sweepBeforeLaunch; a launch without the flag leaves it
// out.
func reapOpportunistically(workspaceRoot string, skipAdmission ...bool) {
	if workspaceRoot == "" {
		return
	}
	n, err := reapWorkspaceResolved(workspaceRoot, time.Now())
	if err == nil && n > 0 {
		fmt.Fprintf(os.Stderr, "niwa: reaped %d orphaned ephemeral instance(s)\n", n)
	}
	// The worktree sweep prints a line per worktree it removes.
	sweepBeforeLaunch(workspaceRoot, skipAdmission...)
}

// reapBeforeDispatch is reapOpportunistically for niwa dispatch: the same
// pass and sweep, never failing the dispatch. It returns the dispatch line,
// which tells the person what the unit records say is waiting on them, for
// the caller to print: every pass that ran has one, with or without an over
// command, and it is empty when no pass ran. The caller prints it, not this,
// because a dispatch admission refuses prints the refusal first and this line
// after it. skipAdmission is as in reapOpportunistically.
func reapBeforeDispatch(workspaceRoot string, skipAdmission ...bool) string {
	if workspaceRoot == "" {
		return ""
	}
	res, err := reapWorkspacePass(workspaceRoot, time.Now())
	if err == nil && res.Reaped > 0 {
		fmt.Fprintf(os.Stderr, "niwa: reaped %d orphaned ephemeral instance(s)\n", res.Reaped)
	}
	sweepBeforeLaunch(workspaceRoot, skipAdmission...)
	if err == nil && !res.SettingsInvalid {
		return countPass(workspaceRoot, res).dispatchLine()
	}
	return ""
}
