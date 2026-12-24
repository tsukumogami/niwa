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
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reapStderr is where a reap's on-reap runs write: the command's own output
// and their warning lines. A variable so a test can read them.
var reapStderr io.Writer = commandStderr{}

// commandStderr writes to standard error as it stands at each write.
type commandStderr struct{}

func (commandStderr) Write(p []byte) (int, error) { return os.Stderr.Write(p) }

// idleGraceWarning is where the command's reads of the grace period send the
// below-floor warning. A pointer so a test can replace it with a fresh one.
var idleGraceWarning = &sessionlist.GraceWarning{Out: os.Stderr}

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
was removed after the pass listed it says so. --json prints the same as a niwa.verdicts/v1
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
	if keeps, err := removalpass.PassReviewKeeps(class.WorkspaceRoot); err == nil {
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

// runPass is removalpass.Run as niwa's commands run it: what the pass prints goes to
// the command's own streams, unless scope names others.
func runPass(ctx context.Context, workspaceRoot string, mode removalpass.PassMode, scope removalpass.PassScope) (removalpass.PassResult, error) {
	if scope.Out == nil {
		scope.Out = reapStderr
	}
	if scope.Grace == nil {
		scope.Grace = idleGraceWarning
	}
	return removalpass.Run(ctx, workspaceRoot, mode, scope)
}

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
	scope := removalpass.PassScope{JobsDir: jobsDir, JobsErr: jobsErr, Now: time.Now(), Instance: instance, NoPassDeadline: true}
	streamed := 0
	if !reapJSON {
		scope.OnVerdict = func(v removalpass.UnitVerdict) {
			printVerdictsText(cmd.OutOrStdout(), []removalpass.UnitVerdict{v})
			streamed++
		}
	}
	res, err := runPassFunc(context.Background(), workspaceRoot, removalpass.PassVerdictOnly, scope)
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
		return removalpass.PrintVerdictsJSON(cmd.OutOrStdout(), res.Verdicts)
	}
	if streamed < len(res.Verdicts) {
		printVerdictsText(cmd.OutOrStdout(), res.Verdicts[streamed:])
	}
	return nil
}

// reapWorkspace selects and reclaims orphaned ephemeral instances under
// workspaceRoot, returning the count actually destroyed. It is a thin call
// into runPass, which first settles stored mappings on their share of the
// pass, then takes each mapped unit whose session is gone through the
// removal rule before the workspace's pre-removal command and the destroy,
// and then sweeps launch records and runs the backstop as before.
func reapWorkspace(workspaceRoot, jobsDir string, now time.Time) (int, error) {
	res, err := runPass(context.Background(), workspaceRoot, removalpass.PassActAll, removalpass.PassScope{JobsDir: jobsDir, Now: now})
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
func reapWorkspacePass(workspaceRoot string, now time.Time) (removalpass.PassResult, error) {
	jobsDir, jobsErr := passJobsRoot()
	return runPass(context.Background(), workspaceRoot, removalpass.PassActAll, removalpass.PassScope{JobsDir: jobsDir, JobsErr: jobsErr, Now: now})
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
	ctx, cancel := context.WithTimeout(context.Background(), removalpass.PassDeadline)
	defer cancel()
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	if removalpass.RemovalSettingsInvalid(reapStderr, cfgErr) {
		return 0, nil
	}
	a := newBackstopActor(ctx, workspaceRoot, jobsDir, now, cfg, cfgErr)
	defer a.Close()
	var res removalpass.PassResult
	err := a.Backstop(now, &res)
	return res.Reaped, err
}

// newBackstopActor is the actor reapBackstop runs with. It carries the
// pass's clock reading, so the rule's Policy.Now is that reading as it is
// for the mapped units.
func newBackstopActor(ctx context.Context, workspaceRoot, jobsDir string, now time.Time, cfg *config.WorkspaceConfig, cfgErr error) *removalpass.PassActor {
	return &removalpass.PassActor{Ctx: ctx, Root: workspaceRoot, JobsDir: jobsDir, Now: now, Cfg: cfg, CfgErr: cfgErr, LockHolder: "reap", Out: reapStderr, Grace: idleGraceWarning}
}

// reapOpportunistically runs the reaper as a best-effort side effect at the
// start of niwa create so session fan-out self-bounds (DESIGN Decision 6, R5,
// R11). It NEVER returns an error: a reap failure must not block create.
// Failures are swallowed (the on-demand `niwa reap` surfaces them); only
// successful reclamations are noted on stderr.
func reapOpportunistically(workspaceRoot string) {
	if workspaceRoot == "" {
		return
	}
	n, err := reapWorkspaceResolved(workspaceRoot, time.Now())
	if err == nil && n > 0 {
		fmt.Fprintf(os.Stderr, "niwa: reaped %d orphaned ephemeral instance(s)\n", n)
	}
	// The worktree sweep prints a line per worktree it removes.
	sweepHookWorktrees(workspaceRoot, defaultJobsDir(), time.Now(), os.Stderr)
}

// reapBeforeDispatch is reapOpportunistically for niwa dispatch: the same
// pass and sweep, never failing the dispatch. It returns the dispatch line,
// which tells the person what the unit records say is waiting on them, for
// the caller to print: every pass that ran has one, with or without an over
// command, and it is empty when no pass ran. The caller prints it, not this,
// because a dispatch admission refuses prints the refusal first and this line
// after it.
func reapBeforeDispatch(workspaceRoot string) string {
	if workspaceRoot == "" {
		return ""
	}
	res, err := reapWorkspacePass(workspaceRoot, time.Now())
	if err == nil && res.Reaped > 0 {
		fmt.Fprintf(os.Stderr, "niwa: reaped %d orphaned ephemeral instance(s)\n", res.Reaped)
	}
	sweepHookWorktrees(workspaceRoot, defaultJobsDir(), time.Now(), os.Stderr)
	if err == nil && !res.SettingsInvalid {
		return countPass(workspaceRoot, res).dispatchLine()
	}
	return ""
}
