package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/tui"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(destroyCmd)
	destroyCmd.Flags().BoolVar(&destroyForce, "force", false,
		"skip the unpushed-work check when destroying one instance; never wipes the workspace")
	destroyCmd.Flags().BoolVar(&destroyWorkspace, "workspace", false,
		"at the workspace root, destroy every instance and the workspace itself; always asks for the workspace name")
	destroyCmd.Flags().StringVar(&destroyConfirm, "confirm", "",
		"with --workspace, the workspace name, given up front instead of typed at the prompt (for non-interactive use)")
	destroyCmd.Flags().BoolVar(&destroyKeepSession, "keep-session", false,
		"keep the Claude Code background session that owns the instance instead of removing it")
	destroyCmd.Flags().BoolVar(&destroyJSON, "json", false,
		"when destroying one instance, print a niwa.destroy/v1 document, or a niwa.refusal/v1 document on a refusal")
	destroyCmd.ValidArgsFunction = completeInstanceNames
}

var (
	destroyForce       bool
	destroyWorkspace   bool
	destroyConfirm     string
	destroyKeepSession bool
	destroyJSON        bool
)

// destroyDoc is the niwa.destroy/v1 document: the instance destroyed, every
// item a release let go with it and every one --force did, the ones in a
// removed session's job directory included.
type destroyDoc struct {
	Schema       string            `json:"schema"`
	InstanceName string            `json:"instance_name,omitempty"`
	InstancePath string            `json:"instance_path,omitempty"`
	Losses       []clidoc.Loss     `json:"losses,omitempty"`
	Released     []clidoc.Released `json:"released,omitempty"`
	// RemovalAnswer is removed: the document is the success one.
	RemovalAnswer string `json:"removal_answer"`
}

var destroyCmd = &cobra.Command{
	Use:   "destroy [instance]",
	Short: "Destroy a workspace instance or the entire workspace",
	Long: `Destroy a workspace instance or, with --workspace at the workspace root, the
entire workspace.

Behavior depends on where you run it from and which arguments are provided:

  Inside an instance:
    niwa destroy            destroys the enclosing instance and lands the
                            shell at the workspace root.
    niwa destroy <name>     rejected — name is only valid from the workspace
                            root.

  At the workspace root:
    niwa destroy <name>     destroys the named instance.
    niwa destroy            (no instances) deletes the workspace itself.
                            (one instance)  destroys that instance.
                            (≥2 instances)  shows an interactive picker.
    niwa destroy --workspace
                            destroys every instance and the workspace itself.
                            It first judges every instance and every
                            directory niwa doesn't list (a dot-named one
                            too; only .niwa, .claude and .niwa-* are niwa's
                            own), refuses if any holds work, and only then
                            asks you to type the workspace name.
    niwa destroy --workspace --confirm <workspace-name>
                            the same, without the prompt: the name is checked
                            against the workspace's own name instead.

  Anywhere else under the workspace root (a directory that is not an
  instance, a worktree, or the root itself), destroy refuses.

Before anything else, destroy places its caller. A person at a terminal
outside any agent session may destroy any instance and the workspace. A
dispatched agent session may destroy an instance only when at least one
session records it and every such session is in the caller's own dispatch
subtree; a worker that has ended and been reaped still counts through its
lineage entry. Every other caller is refused, with nothing
removed and no lock taken: an agent session aimed at another session's
instance, at an instance no session records (one made by hand, or before
lineage) or at the whole workspace, an agent session niwa can't identify,
and a caller with no terminal that isn't a dispatched session. --force
doesn't reach this check. A ! command typed in an agent session runs as that
session.

A scheduled job (cron, a launchd job, a systemd unit) has no terminal, so it
is refused too unless the account's ~/.config/niwa/config.toml lists the
command (reset, for a job that resets):

  [global]
  unattended_person_commands = ["destroy", "reset"]

The key lets through, as a person, only a caller whose one mark is that it
has no terminal: no caller key, no agent variable, every ancestor read and
none an agent. It never lets through an agent or a caller with an ancestor
niwa couldn't read. The home is the account's, from the user database, and
the key is read from no other file: not from a workspace's or overlay's
config, and not at all when HOME or XDG_CONFIG_HOME names a directory other
than that home or its .config, since the caller sets both for its own
command. Each use is recorded in the account home's .niwa/unattended.log
with the command and the target (the instance, or the workspace root); a use
that can't be recorded isn't let through.

By default, destroy refuses an instance that holds work it can't prove is
safe to lose, and removes nothing. It refuses on everything its scan of the
repositories finds (uncommitted, unpushed and stashed work, among others) and
on every check niwa reap makes of the same instance: a local tag, an ignored
file the workspace marks unique, a file outside every repository, an edit an
index flag hides, a reviewer's commit in a pull request's clone, an unreadable
record, a hold marker. The refusal prints one "<check> check: <evidence>" line
for each such check, the same words niwa reap prints when it keeps the
instance, then the scan's findings and the next step for each kind of item,
which is to push the work or run niwa release add for it. Typing the instance
name doesn't confirm past any of it. At a terminal the refusal ends with a line
naming --force <name>, which skips these checks for one instance and deletes
the work.

Linked worktrees inside the instance are removed before its session, one
directory at a time without following a link and without git. Without
--force, each one's git status is listed with the scan, a locked worktree or
one holding a repository is listed as left to go with the instance
directory, and a repository configuration that names a program, or a change
the listing didn't show, found when every worktree is read again before the
first one goes, stops destroy with the path named.

--force never wipes the workspace: without an instance name at the workspace
root it refuses and points at --workspace.

--workspace judges the whole root before it removes anything. Every instance is
judged as a destroy of that instance would judge it, with its releases read: an
instance holding only released work goes with the root, and one holding a
released and an unreleased item refuses naming the unreleased one. Every other
directory directly under the root, one niwa doesn't list as an instance, is
judged the same way and counted as work when it holds a repository's unpushed
or uncommitted work or a file niwa didn't write. A symlink under the root is
never followed. While it is judged, such a directory is renamed to
.niwa-holding-<name>-<suffix> in the same place, and is renamed back when the
destroy refuses. When any instance or directory holds work or can't be read,
--workspace removes nothing, puts every directory back under its own name and
names each one it kept, with no --force and no --discard-unpushed to skip the
check: read or copy out what a directory holds, remove it by hand, and run
niwa destroy again. A directory that appears under the root after the judgment
and before the removal refuses too. Files a provisioning writes at the top of a
directory with no record of what niwa managed there (CLAUDE.md, AGENTS.md,
workspace-context.md and the like) aren't counted as work, but only as regular
files: a link or a directory with one of those names is.

Once the workspace root is gone, a whole-workspace destroy (--workspace, or
destroy at the root of a workspace with no instances) removes every
[registry.<name>] entry in the niwa config whose root is that workspace, and
no other: the rest of the file keeps its bytes. If the config can't be
updated, destroy warns and leaves the entry; niwa config unset registry
<name> removes it. A destroy that keeps the root keeps its entries.

Destroying an instance also removes the Claude Code background session that
owns it (the one niwa recorded when it provisioned or dispatched into the
instance), through Claude Code's own removal. Claude Code keeps the session's
transcript, so ` + "`niwa resume <session-id>`" + ` still brings the session
back in a restored instance. Use --keep-session to keep the session.
When several sessions use the instance, destroy refuses while another one
runs. Stopped ones go with the instance, and destroy names every session
Claude Code still lists before it removes anything.

Before it removes anything, destroy checks the job directory of every session
whose removal it will ask Claude Code for, under the jobs root Claude Code uses
($CLAUDE_CONFIG_DIR/jobs, or ~/.claude/jobs): the jobs root and the job
directory must be real directories you own, with no group or other write
permission, on one device and reached through no link below your home
directory, and nothing in the job directory may be a link, pipe, socket or
device. Any failure, an invalid CLAUDE_CONFIG_DIR included, stops destroy
with the path named and removes nothing; --force doesn't skip it. Every
claude call destroy makes runs from an empty directory under ~/.niwa.

Claude Code deletes each of those job directories with its session, so destroy
judges what they hold by the rule it judges the instance by, and refuses,
removing nothing, when one holds work (an unpushed commit in a scratch clone,
say) or can't be read. The refusal names the session and its job directory.
--force removes them anyway and lists that work. When a job directory is still
there with its session's entry gone, destroy removes it itself before the
instance; one it can't remove stops destroy with the path named and keeps the
instance and the session's record. With --keep-session the job
directories stay and aren't judged. The sessions and their mappings are read
once more right before the first removal; if they changed, destroy keeps
everything, --force included.

Before any prompt, destroy refuses an instance something still needs: a
session niwa mapped to it that Claude Code lists as running, any other running
session working inside an instance that has a mapped one (a resume can give a
session a new id), a session niwa stopped and still owes a wake, gave up on
waking or can't tell about, or the workspace's [session.before_remove] command
exiting non-zero for it. It lists every reason, removes nothing and exits
non-zero.
--force <name> prints the reasons as overridden and destroys the instance
anyway, leaving a running session in place. --workspace refuses as a whole
when any instance is still needed, with --force too.

While another command or program (a resume, a reap or another destroy, say) is
acting on an instance, destroy keeps it, names the holder when it can and exits
non-zero without waiting. --force does not override another command or program
holding the instance's lock. --workspace refuses as a whole when any instance's
lock is held, and when an instance it didn't check appears in the workspace
while it runs (a resume restoring one, say): it removes only the instances it
checked and keeps the workspace root while any other is in it.

When the workspace declares [session.on_reap], its command runs from the
workspace root once for each session destroy removes or finds already gone,
and the session's record is deleted only once the command succeeds. A failed
or timed-out run prints one "niwa: warning: on-reap for session <id>: ..." line
and keeps the record; destroy never retries it, and the next niwa reap does.
A session that is still running, one whose removal failed, and --keep-session
run no command.

Non-TTY behavior: the picker and typed-confirmation prompt require a
terminal on stdin. In CI or scripted environments, pass an explicit
instance name, or --workspace --confirm <workspace-name>.

--json, when destroying one instance, prints a niwa.destroy/v1 document in
place of the "Destroyed instance" line, listing every item a release let go,
or a niwa.refusal/v1 document when destroy refuses. It isn't taken with
--workspace, or at the root of a workspace with no instance.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runDestroy,
}

func runDestroy(cmd *cobra.Command, args []string) error {
	request := map[string]string{}
	if len(args) > 0 {
		request["instance"] = args[0]
	}
	if destroyForce {
		request["force"] = "true"
	}
	return emitRefusalIfJSON(destroyJSON, cmd.OutOrStdout(), "destroy", request, destroyCommand(cmd, args))
}

// forceDestroyWaiver is the refusal's line naming --force for the instance
// directory name: the command, or, when the name can't be pasted as it is,
// the subcommand and a note that no command is printed.
func forceDestroyWaiver(name string) string {
	const lead = "--force destroys the instance anyway and deletes this work; from the workspace root: "
	if cmd, ok := removalpass.DestroyPasteCommand(name, "--force"); ok {
		return lead + cmd
	}
	return lead + "niwa destroy --force, naming the instance; " + removalpass.NoCommandNote
}

// destroyCommand is niwa destroy's body; runDestroy prints the refusal
// document for the error it returns under --json.
func destroyCommand(cmd *cobra.Command, args []string) error {
	cwd, err := resolvedCwd()
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), clidoc.AnswerCouldNotCheck)
	}

	var nameArg string
	if len(args) > 0 {
		nameArg = args[0]
		// An argument that is present but empty is a name that went missing
		// (`niwa destroy "$NAME"` with NAME unset), not a request for the
		// no-name modes, which can delete an empty workspace or the only
		// instance. Refuse it the way a bare --force is refused.
		if strings.TrimSpace(nameArg) == "" {
			return fmt.Errorf("the instance name is empty; nothing was destroyed. " +
				"Pass the instance name, or run `niwa destroy --workspace` to destroy every instance and the workspace itself")
		}
	}

	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("classifying working directory: %w", err)
	}
	// The scope rule apply shares: from a directory under the root that is
	// not an instance, a worktree or the root itself, refuse outright rather
	// than take the root's scope.
	if err := class.RefuseBelowRoot(cwd, "niwa destroy"); err != nil {
		return err
	}

	if destroyConfirm != "" && !destroyWorkspace {
		return fmt.Errorf("--confirm only applies to --workspace")
	}
	if destroyWorkspace {
		if destroyJSON {
			return &usageRefusal{err: usageError("--json applies to destroying one instance, not to --workspace")}
		}
		if class.Class != workspace.CwdAtWorkspaceRoot {
			return fmt.Errorf("--workspace is only valid at the workspace root")
		}
		if nameArg != "" {
			return fmt.Errorf("--workspace destroys every instance and takes no instance name; " +
				"to destroy one instance, run `niwa destroy <name>` without --workspace")
		}
		return runDestroyWorkspace(cmd, class.WorkspaceRoot, destroyConfirm)
	}

	switch class.Class {
	case workspace.CwdOutside:
		return fmt.Errorf("not inside a niwa workspace or instance")

	case workspace.CwdInsideInstance:
		if nameArg != "" {
			return fmt.Errorf("instance name is only valid from the workspace root; " +
				"run `niwa destroy` (no arguments) to destroy the enclosing instance")
		}
		return runDestroyInstance(cmd, class.InstanceDir, class.WorkspaceRoot, class.WorkspaceRoot, destroyForce)

	case workspace.CwdAtWorkspaceRoot:
		return runDestroyAtRoot(cmd, class.WorkspaceRoot, nameArg, destroyForce)

	case workspace.CwdBelowWorkspaceRoot:
		// Refused above already; kept here so the refusal survives the
		// guard being moved.
		return class.RefuseBelowRoot(cwd, "niwa destroy")
	}

	return fmt.Errorf("internal error: unhandled cwd class %s", class.Class)
}

// forcedScanCheck is the check name a forced destroy waives a scan that
// couldn't finish under: the scan isn't one of the removal rule's checks, so
// it has a name of its own beside theirs.
const forcedScanCheck = "scan"

// runDestroyInstance destroys a single instance directory. Used for:
//   - destroy from inside an instance (writes landing path = workspace root)
//   - destroy by name from workspace root (no landing path written)
//   - destroy with no name from workspace root when only one instance exists
//     (no landing path written)
//
// workspaceRoot locates the session store, so the Claude session that owns
// the instance can be removed with it. landingPath, when non-empty, is
// written via writeLandingPath after a successful RemoveAll so the shell
// wrapper drops the user out of any directory destroy just removed.
func runDestroyInstance(cmd *cobra.Command, instanceDir, workspaceRoot, landingPath string, force bool) error {
	if err := workspace.ValidateInstanceDir(instanceDir); err != nil {
		return err
	}

	// Who runs this is settled first, before the lock, the pre-removal checks
	// and the scan, and --force doesn't reach it: an agent session destroys
	// only an instance whose every session is in its own dispatch subtree.
	place := unattendedPerson(cmd.ErrOrStderr(), "destroy", instanceDir, destroyPlace(workspaceRoot))
	if err := destroyCallerRefusal(workspaceRoot, instanceDir, place); err != nil {
		return err
	}

	// The instance's lock is taken before anything is checked and held until
	// the directory is gone, so no other niwa command (a resume relaunching
	// the session, say) can act on the instance between the running-session
	// check below and the `claude rm` and removal that follow it. --force
	// overrides what the checks find, never another command's hold.
	unlock, err := instancelock.Take(instanceDir, "destroy")
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: instance %s was kept: %s; run niwa destroy again once it is done",
			filepath.Base(instanceDir), instancelock.Reason(err)), clidoc.AnswerCouldNotCheck)
	}
	defer unlock()

	// The workspace's list of protected instances comes before everything, and
	// --force doesn't reach it.
	if err := protectRefusal(workspaceRoot, instanceDir, destroyUndone); err != nil {
		return err
	}
	// A hold comes before everything that removes something, and --force
	// doesn't reach it.
	if err := refuseProgramHold(workspaceRoot, instanceDir, destroyUndone); err != nil {
		return err
	}

	// An earlier removal's leftovers are finished under the lock before any
	// judgment, and a directory whose marker or .niwa/ can't be used is kept.
	if err := markerUnreadableError(instanceDir); err != nil {
		return err
	}
	if err := removalpass.RemovalPrelude(instanceDir); err != nil {
		return err
	}

	// Every claude call destroy makes runs from an empty directory under
	// ~/.niwa/w-<key>/scratch/, and every claude rm waits on the vet of the
	// session's job directory under the jobs root ResolveJobsRoot gives.
	cc := newClaudeCalls(workspaceRoot)
	defer cc.Close()
	ctx := removalpass.WithClaudeCalls(context.Background(), cc)

	// Before any prompt: a running session or the pre-removal command keeps
	// the instance unless --force overrides them, and then each is named.
	listSessions := listClaudeSessionsOnce(cc)
	// Read before the refusal prints its own reading, so what comes between
	// the two is named twice rather than never.
	var owedBefore []removalpass.PreflightItem
	if force {
		owedBefore = removalpass.OwedWakeItems(workspaceRoot, instanceDir)
	}
	if err := refuseStillNeeded(cmd.ErrOrStderr(), removalpass.VerbDestroy, workspaceRoot, instanceDir, listSessions, force); err != nil {
		return err
	}

	// A directory holding nothing but an empty .niwa/ is what a removal
	// leaves when it stopped at its last steps: no marker, nothing to judge
	// and nothing a person made, so the last steps are finished once the
	// pre-removal command has been asked.
	if workspace.IsLeftoverShape(instanceDir) {
		if err := workspace.DestroyInstance(workspaceRoot, instanceDir); err != nil {
			return removalpass.WithAnswer(err, removalpass.DirectoryAnswer(err))
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Destroyed instance: %s\n", instanceDir)
		if landingPath != "" {
			if err := writeLandingPath(landingPath); err != nil {
				return fmt.Errorf("writing landing path: %w", err)
			}
		}
		return nil
	}

	// The sessions destroy will pass to claude rm, which deletes each one's
	// job directory: each directory is vetted, then judged with the instance
	// below. A vet that fails refuses after the judgment. --keep-session
	// passes no session, so nothing of theirs is at stake.
	var (
		sessions []removalpass.ClaudeSessionRow
		jobs     []removalpass.DoomedJobDir
		vetErr   error
		finisher *removalpass.JobDirFinisher
	)
	if !destroyKeepSession {
		var closeFinisher func()
		finisher, closeFinisher = newHandFinisher(cc, workspaceRoot, force)
		defer closeFinisher()
		sessions = destroySessions(ctx, workspaceRoot, []string{instanceDir}, listSessions)
		nameSessions(cmd.ErrOrStderr(), instanceDir, sessions)
		// With them, the directories Claude Code left of sessions it no
		// longer lists, which destroy removes itself.
		var left map[string][]removalpass.ClaudeSessionRow
		if vetErr = removalpass.VetBeforeRemoval(ctx, cc, sessions); vetErr == nil {
			left, vetErr = destroyLeftSessions(ctx, finisher, []string{instanceDir}, listSessions)
		}
		if force && errors.Is(vetErr, errSessionStoreUnread) {
			// --force goes on, as it does past the same failure in the
			// preflight. Such a directory stays while the records can't be
			// read, so a process that uses it loses nothing in it. One found
			// later, once they can be read again, is looked at for processes
			// then, but it was never judged, so its work isn't waived.
			fmt.Fprintf(cmd.ErrOrStderr(), "niwa: whether a session of %s left a job directory behind is unknown: %v; --force goes on without that check and without looking for processes that use such a directory\n", filepath.Base(instanceDir), vetErr)
			vetErr, finisher.Waive = nil, false
		}
		if vetErr == nil {
			jobs, vetErr = vettedJobDirs(cc, slices.Concat(sessions, left[filepath.Clean(instanceDir)]))
		}
	}

	// The linked worktrees inside the instance, found by niwa's walk. They
	// are removed through the no-follow walk before the sessions, never by
	// git; unforced, each one's configuration and status are read with the
	// scan.
	worktrees := removalpass.NewDestroyWorktrees(ctx, workspaceRoot, instanceDir, force)
	defer worktrees.Close()

	// What the instance's releases let go and what a forced destroy waives,
	// for the removal record written right before the directory is removed.
	// A forced destroy runs the same scan and verdict, so what --force lets
	// go is listed and recorded, but it refuses on none of it.
	judged, err := judgeInstanceWork(ctx, cmd.ErrOrStderr(), removalpass.VerbDestroy, workspaceRoot, instanceDir, worktrees, jobs, force)
	if err != nil {
		return err
	}

	// A job directory that failed its vet stops destroy before the first
	// removal step, with the instance and every session in place. --force
	// doesn't skip it: what it guards lies outside the instance.
	if vetErr != nil {
		return destroyVetRefusal(vetErr)
	}

	// The flip to removing, after the last judgment and the hooks that can
	// refuse, then the worktrees read again: unforced, every one's
	// configuration and a fresh status are read before the first removal,
	// then each goes through the no-follow walk with no git call in between.
	// A worktree the walk won't remove goes with the instance directory. The
	// sessions are read again too: only the ones judged may go. Last, the
	// instance is judged again for what arrived since. A re-read that finds
	// something restores the marker.
	restoreMarker, err := removalpass.BeginRemoval(instanceDir, func() error {
		if err := worktrees.Recheck(ctx); err != nil {
			return answerOr(err, clidoc.AnswerCouldNotCheck)
		}
		if !destroyKeepSession {
			if err := destroySessionsUnchanged(ctx, workspaceRoot, []string{instanceDir}, listSessions, sessions, force); err != nil {
				return err
			}
		}
		if force {
			warnNewOwedWakes(cmd.ErrOrStderr(), workspaceRoot, instanceDir, owedBefore)
		} else if err := owedWakeRefusal(removalpass.VerbDestroy, workspaceRoot, instanceDir); err != nil {
			return err
		}
		return judged.lookAgain(ctx, removalpass.VerbDestroy, instanceDir, force)
	})
	if err != nil {
		return err
	}
	judged.printReleased(cmd.ErrOrStderr())
	created, released, releasedRels, waived := judged.created, judged.released, judged.releasedRels, judged.waived

	// The removal record of the released items is written after the last
	// read and before the first removal, so no released work goes
	// unrecorded; a write that fails keeps the instance, its worktrees and
	// its sessions. The record is taken back only when nothing was removed
	// after all: no worktree was due to go and the directory's removal
	// failed before it began, and no claude rm, which comes first, was due
	// (internal/removalpass/record_stays.go). Otherwise it stays, since the
	// work may already be gone.
	var record string
	if len(releasedRels) > 0 || len(waived) > 0 || len(judged.letGo) > 0 {
		name, err := writeInstanceRemovalRecord(workspaceRoot, instanceDir, created, releasedRels, waived, judged.letGo)
		if err != nil {
			restoreMarker()
			return &releaseRefusal{
				Verb: "destroy", Target: filepath.Base(instanceDir), Word: removalpass.RemovalRecordUnwritten,
				Detail: fmt.Sprintf("the removal record of what it lets go couldn't be written, so the instance was kept with nothing removed: %v", err),
			}
		}
		record = name
		printWaived(cmd.ErrOrStderr(), waived)
	}
	worktreesDue := len(worktrees.ToRemove()) > 0

	if err := worktrees.RemoveChecked(cmd.ErrOrStderr()); err != nil {
		if !worktrees.RemovedAny {
			if len(waived) == 0 && !removalpass.RemovalRecordStays(true, false, releasedRels, judged.letGo) {
				takeBackRemovalRecord(cmd.ErrOrStderr(), workspaceRoot, record)
			}
			restoreMarker()
		}
		return answerOr(err, clidoc.AnswerCouldNotCheck)
	}

	reporter := workspace.NewReporter(cmd.ErrOrStderr())
	var settle []workspace.SessionMapping
	if !destroyKeepSession {
		finisher.LetGo = judged.letGo
		_, settle, err = removeOwningSessionsListed(ctx, reporter, workspaceRoot, []string{instanceDir}, listSessions, sessions, finisher, false)
		if err != nil {
			// The instance and the session records stay, since they lead to
			// the directory that is left.
			if !worktrees.RemovedAny {
				restoreMarker()
				if len(sessions) == 0 && len(settle) == 0 && !jobDirBegan(err) {
					takeBackRemovalRecord(cmd.ErrOrStderr(), workspaceRoot, record)
				}
			}
			return jobDirStop(fmt.Sprintf("instance %s was kept", filepath.Base(instanceDir)), "niwa destroy", err)
		}
	}

	testhook.RemovalBeforeDelete(instanceDir)
	if err := workspace.DestroyInstance(workspaceRoot, instanceDir, workspace.WithDestroyReporter(reporter)); err != nil {
		var started *workspace.RemovalStartedError
		rmDue := !destroyKeepSession && len(sessions) > 0
		if !worktreesDue && !rmDue && !errors.As(err, &started) {
			takeBackRemovalRecord(cmd.ErrOrStderr(), workspaceRoot, record)
		}
		return removalpass.WithAnswer(err, removalpass.DirectoryAnswer(err))
	}

	// The on-reap command and the session record come after the directory,
	// so a command that needs the instance gone sees it gone, and a command
	// that fails keeps the record for the next reap.
	settleRemovedSessions(workspaceRoot, cmd.ErrOrStderr(), settle, false)

	if destroyJSON {
		if err := clidoc.Encode(cmd.OutOrStdout(), destroyDoc{
			Schema:       clidoc.KindDestroy,
			InstanceName: cleanOrEmpty(filepath.Base(instanceDir)),
			InstancePath: cleanOrEmpty(instanceDir),
			Losses:       waivedLosses(waived),
			Released:     released,

			RemovalAnswer: clidoc.AnswerRemoved,
		}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "Destroyed instance: %s\n", instanceDir)
	}

	if landingPath != "" {
		if err := writeLandingPath(landingPath); err != nil {
			return fmt.Errorf("writing landing path: %w", err)
		}
		hintShellInit(cmd)
	}
	return nil
}

// runDestroyAtRoot dispatches the workspace-root cases:
//   - nameArg non-empty → destroy the named instance
//   - nameArg empty + 0 instances → destroy the entire workspace (empty case)
//   - nameArg empty + force → refuse; wiping the workspace is --workspace
//   - nameArg empty + 1 instance → destroy that instance directly
//   - nameArg empty + ≥2 instances → picker
//
// --workspace never reaches here; runDestroy sends it to runDestroyWorkspace.
func runDestroyAtRoot(cmd *cobra.Command, workspaceRoot, nameArg string, force bool) error {
	// --force used to mean "wipe the workspace" when the name was missing, so
	// a teardown script that lost its instance name to an empty variable
	// wiped every instance on the machine. Refuse before enumerating anything.
	if nameArg == "" && force {
		return fmt.Errorf("--force without an instance name does not destroy anything: " +
			"to destroy one instance, run `niwa destroy --force <name>`; " +
			"to destroy every instance and the workspace itself, run `niwa destroy --workspace`")
	}

	instances, err := workspace.EnumerateInstances(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("enumerating instances: %w", err), clidoc.AnswerCouldNotCheck)
	}

	// Named: today's flow. Even at the workspace root, force passes through
	// to the per-instance dirty-check bypass.
	if nameArg != "" {
		instanceDir, err := resolveInstanceByNameAtRoot(workspaceRoot, instances, nameArg)
		if err != nil {
			return err
		}
		return runDestroyInstance(cmd, instanceDir, workspaceRoot, "", force)
	}

	// No name and no --force. Branch by instance count.
	switch len(instances) {
	case 0:
		// Empty workspace: delete the whole thing without --force, lands
		// at the workspace parent. --json describes one instance, so it
		// isn't taken here.
		if destroyJSON {
			return &usageRefusal{err: usageError("--json applies to destroying one instance, and the workspace has none")}
		}
		return runDestroyEmptyWorkspace(cmd, workspaceRoot)
	case 1:
		// Single-instance shortcut: skip the picker.
		return runDestroyInstance(cmd, instances[0], workspaceRoot, "", force)
	default:
		// Picker case.
		return runDestroyPick(cmd, workspaceRoot, instances, force)
	}
}

// resolveInstanceByNameAtRoot finds an instance whose InstanceName matches
// nameArg. Preserves the existing error wording from
// internal/workspace/destroy.go's resolveInstanceByName helper so users
// and scripts that match on the error string continue to work.
func resolveInstanceByNameAtRoot(workspaceRoot string, instances []string, nameArg string) (string, error) {
	var unread error
	for _, dir := range instances {
		state, loadErr := workspace.LoadState(dir)
		if loadErr != nil {
			if filepath.Base(dir) == nameArg {
				unread = markerUnread(dir, loadErr)
			}
			continue
		}
		if state.InstanceName == nameArg {
			return dir, nil
		}
	}
	// One whose state file can't be read is refused here, by its folder's name.
	// "Not found" would send a person looking for another name, though the instance is
	// there and what helps is repairing the file, or moving the folder out, as the
	// refusal says. It is made from the reading above and the folder is never
	// returned: the file can be repaired by the time it is read again, and the
	// instance would then go although this lookup couldn't tell what it is.
	if unread != nil {
		return "", unread
	}

	// A directory holding only an empty .niwa/ has no marker to match: a
	// removal stopped at its last steps. It is found by its base name.
	if left, lerr := workspace.EnumerateLeftovers(workspaceRoot); lerr == nil {
		for _, dir := range left {
			if filepath.Base(dir) == nameArg {
				return dir, nil
			}
		}
	}

	var available []string
	for _, dir := range instances {
		state, loadErr := workspace.LoadState(dir)
		if loadErr != nil {
			continue
		}
		available = append(available, state.InstanceName)
	}

	if len(available) == 0 {
		return "", fmt.Errorf("instance %q not found: no instances exist in workspace", nameArg)
	}
	sort.Strings(available)
	return "", fmt.Errorf("instance %q not found, available instances: %s", nameArg, strings.Join(available, ", "))
}

// runDestroyPick presents an interactive picker over the given instances
// and destroys the chosen one. Refuses with a helpful error when stdin
// is not a TTY.
func runDestroyPick(cmd *cobra.Command, workspaceRoot string, instances []string, force bool) error {
	type entry struct {
		dir  string
		name string
	}

	var entries []entry
	for _, dir := range instances {
		state, err := workspace.LoadState(dir)
		if err != nil {
			continue
		}
		entries = append(entries, entry{dir: dir, name: state.InstanceName})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

	if !IsStdinTTY() || !tui.IsAvailable() {
		fmt.Fprintf(cmd.ErrOrStderr(), "Workspace has multiple instances:\n")
		for _, e := range entries {
			fmt.Fprintf(cmd.ErrOrStderr(), "  %s\n", e.name)
		}
		return fmt.Errorf("no instance specified and not running in a terminal; pass an instance name, or use --workspace --confirm <workspace-name> to destroy the whole workspace")
	}

	choices := make([]tui.Choice, 0, len(entries))
	for _, e := range entries {
		choices = append(choices, tui.Choice{Name: e.name})
	}

	idx, err := tui.Pick("Pick an instance to destroy:", choices)
	if err != nil {
		// Includes ErrCanceled — treat as user-driven abort.
		fmt.Fprintln(cmd.ErrOrStderr(), "Canceled.")
		return err
	}

	return runDestroyInstance(cmd, entries[idx].dir, workspaceRoot, "", force)
}

// runDestroyEmptyWorkspace deletes the workspace root when no instances
// exist. No --force required: an empty root has no instance's work to lose.
// A directory under it that niwa doesn't list is judged first, under a holding
// name, as a whole-workspace destroy judges it; one that holds work, or can't
// be read, keeps the root and is named, and every directory is renamed back.
// Writes a landing path equal to the workspace's parent so the shell wrapper
// drops the user out of the deleted directory.
func runDestroyEmptyWorkspace(cmd *cobra.Command, workspaceRoot string) (retErr error) {
	// Deferred first, so its lines come after every other one, a removal that
	// fails part way included. It is empty until the removal begins.
	var damaged damagedRecords
	defer func() { damaged.report(cmd.ErrOrStderr(), newClaudeCalls(workspaceRoot)) }()

	// Removing the workspace root is a person's, settled before any lock.
	place := unattendedPerson(cmd.ErrOrStderr(), "destroy", workspaceRoot, destroyPlace(workspaceRoot))
	if err := destroyWorkspaceRefusal(workspaceRoot, "destroy", place); err != nil {
		return err
	}
	parent := filepath.Dir(workspaceRoot)

	// The workspace was empty when it was enumerated. An instance restored
	// or provisioned since keeps it: DestroyWorkspace removes no instance it
	// isn't given, and the guard keeps the root while one is in it. The guard
	// also takes the lock of each directory the root holds, under its own
	// name, before it is renamed to a holding name.
	guard, releaseGuard := newUnlistedInstanceGuard(workspaceRoot, nil)
	defer releaseGuard()
	if err := guard(); err != nil {
		return guardStop(err, "run niwa destroy again once it is done")
	}
	if err := protectWorkspaceRefusal(workspaceRoot); err != nil {
		return err
	}
	if err := refuseWorkspaceHold(workspaceRoot); err != nil {
		return err
	}

	// The session records go with the root, and one can be the last thing that
	// leads to a job directory Claude Code left.
	if !destroyKeepSession {
		cc := newClaudeCalls(workspaceRoot)
		defer cc.Close()
		ctx := removalpass.WithClaudeCalls(context.Background(), cc)
		finisher, closeFinisher := newHandFinisher(cc, workspaceRoot, false)
		defer closeFinisher()
		if err := refuseRecordsLeftWithRoot(ctx, finisher, nil, listClaudeSessionsOnce(cc), "niwa destroy"); err != nil {
			return err
		}
	}

	// Before the judgment renames anything, and once more below.
	if err := refuseMountedWorkspace(workspaceRoot); err != nil {
		return err
	}
	// Here, after the judgment and right before the first removal.
	if err := owedWakesInWorkspace(workspaceRoot, nil); err != nil {
		return err
	}
	judgment := newRootJudgment(workspaceRoot)
	defer func() {
		if _, statErr := os.Lstat(workspaceRoot); os.IsNotExist(statErr) {
			return
		}
		if rerr := judgment.restore(cmd.ErrOrStderr()); rerr != nil {
			retErr = joinRestoreError(retErr, rerr)
		}
	}()
	unlisted, err := workspace.UnlistedDirs(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), clidoc.AnswerCouldNotCheck)
	}
	if len(unlisted) > 0 {
		cc := newClaudeCalls(workspaceRoot)
		defer cc.Close()
		ctx := removalpass.WithClaudeCalls(context.Background(), cc)
		scanEnv := removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
		defer scanEnv.Close()
		if err := judgment.holdUnlisted(ctx, scanEnv, unlisted); err != nil {
			return err
		}
		if err := judgment.refusal(); err != nil {
			return err
		}
	}
	if afterDestroyJudgment != nil {
		afterDestroyJudgment(workspaceRoot)
	}
	if err := judgment.lookAgain(context.Background()); err != nil {
		return err
	}
	if err := owedWakesInWorkspace(workspaceRoot, nil); err != nil {
		return err
	}
	if err := refuseMountedWorkspace(workspaceRoot); err != nil {
		return err
	}
	guard = judgment.appearedCheck(guard)
	if err := guard(); err != nil {
		return guardStop(err, "run niwa destroy again once it is done")
	}
	scheduleGone, err := removeScheduleFor(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %v", err), clidoc.AnswerCouldNotCheck)
	}
	defer scheduleGone()
	if err := judgment.unchanged(context.Background()); err != nil {
		return err
	}
	if err := owedWakesInWorkspace(workspaceRoot, nil); err != nil {
		return err
	}
	if err := judgment.writeRecords(cmd.ErrOrStderr()); err != nil {
		return answerOr(err, clidoc.AnswerCouldNotCheck)
	}
	if !destroyKeepSession {
		damaged = readDamagedRecords(workspaceRoot)
	}
	// An unknown home leaves the plugin store alone.
	home, _ := os.UserHomeDir()
	// Read before the root goes, removed after: see destroyedRegistryEntries.
	entries := registryEntriesFor(workspaceRoot)
	if err := workspace.DestroyWorkspace(workspaceRoot, workspace.DestroyWorkspaceOpts{
		Instances: []string{},
		BeforeRootRemoval: func() error {
			if err := guard(); err != nil {
				return err
			}
			return judgment.unlistedUnchanged(context.Background())
		},
		Home:     home,
		StoreOut: cmd.ErrOrStderr(),
	}); err != nil {
		return workspaceRemovalAnswer(err)
	}
	entries.remove(cmd.ErrOrStderr())

	fmt.Fprintf(cmd.OutOrStdout(), "Destroyed workspace: %s\n", workspaceRoot)

	if parent != "" {
		if err := writeLandingPath(parent); err != nil {
			return fmt.Errorf("writing landing path: %w", err)
		}
		hintShellInit(cmd)
	}
	return nil
}

// runDestroyWorkspace handles `niwa destroy --workspace`: refuse a confirm
// that doesn't match the workspace name before doing anything else, judge
// every listed instance as an unforced destroy of it does (releases read) and
// every directory under the root that niwa doesn't list (each renamed to a
// holding name first), and refuse, naming each kept instance or directory and
// removing nothing, when any keeps or can't be read. Only when all are clean
// does it require the workspace name, typed at a prompt or passed as confirm.
// Then it destroys every instance and the workspace root, landing the shell at
// the workspace parent. The scan and the order are an unforced
// single-instance destroy's, on every instance: the walk and the
// configuration check before the scan's first git call, and after the
// confirmation and the vet, every worktree's re-check and fresh status
// before the first worktree removal, then the worktrees, then the sessions.
// A refusal or a failure restores every held directory to its own name.
//
// The confirmation is unconditional because this is the one command that
// removes every other session's instance too; a clean scan says nothing about
// whether anyone meant to do that. Without a terminal it refuses unless
// confirm names the workspace, so an empty variable can never satisfy it.
//
// The confirmation fires BEFORE anything is removed and before
// writeLandingPath. On a mismatch or EOF the workspace stays intact AND no
// landing path is written, so the shell stays where it was.
func runDestroyWorkspace(cmd *cobra.Command, workspaceRoot, confirm string) (retErr error) {
	// --workspace is a person's, settled before the confirmation, the scan
	// and every instance's lock.
	place := unattendedPerson(cmd.ErrOrStderr(), "destroy", workspaceRoot, destroyPlace(workspaceRoot))
	if err := destroyWorkspaceRefusal(workspaceRoot, "destroy --workspace", place); err != nil {
		return err
	}
	workspaceName, err := loadWorkspaceName(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving workspace name for confirmation: %w", err)
	}
	// A wrong --confirm is refused before anything else: the scan reaches
	// every instance's remotes, and its listing is only for a confirmation
	// that can still succeed.
	if confirm != "" && confirm != workspaceName {
		return fmt.Errorf("--confirm %q does not match the workspace name %q; aborting", confirm, workspaceName)
	}

	instances, err := workspace.EnumerateInstances(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("enumerating instances: %w", err), clidoc.AnswerCouldNotCheck)
	}

	// Deferred before everything below, so its lines come after every other
	// one, a removal that fails part way included. It is empty until the
	// removal begins.
	var damaged damagedRecords
	defer func() { damaged.report(cmd.ErrOrStderr(), newClaudeCalls(workspaceRoot)) }()

	// Every instance's lock is taken before anything is checked and held
	// until the workspace is gone. The workspace goes whole or not at all, so
	// one instance another niwa command is acting on refuses all of it.
	releases := make([]func(), 0, len(instances))
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for _, inst := range instances {
		release, err := instancelock.Take(inst, "destroy")
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: instance %s was kept: %s; run niwa destroy --workspace again once it is done",
				filepath.Base(inst), instancelock.Reason(err)), clidoc.AnswerCouldNotCheck)
		}
		releases = append(releases, release)
	}
	if err := protectWorkspaceRefusal(workspaceRoot); err != nil {
		return err
	}

	// Before the scan and any prompt: the workspace goes whole or not at all,
	// so one instance something still needs refuses all of it. --force changes
	// nothing here: an instance niwa owes a wake is destroyed by name first.
	cc := newClaudeCalls(workspaceRoot)
	defer cc.Close()
	ctx := removalpass.WithClaudeCalls(context.Background(), cc)
	listSessions := listClaudeSessionsOnce(cc)
	if kept := destroyPreflight(cmd.ErrOrStderr(), workspaceRoot, instances, removeStepDestroyWorkspace, listSessions); len(kept) > 0 {
		reportDestroyKept(cmd.ErrOrStderr(), kept, false)
		answers := make([]string, 0, len(kept))
		for _, k := range kept {
			answers = append(answers, k.Answer)
		}
		way := owedWakeWayUnheld(workspaceRoot, kept)
		if way != "" {
			way = "; " + way
		}
		answer := removalpass.CombineAnswers(answers...)
		if answer == clidoc.AnswerCouldNotCheck {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: a check couldn't run for %d instance(s); run niwa destroy --workspace again%s", len(kept), way), answer)
		}
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed; %d instance(s) are still needed (destroy the others by name, or run niwa destroy --workspace again once nothing needs them)%s", len(kept), way), answer)
	}

	// Directories the root holds that niwa doesn't list have no lock yet: the
	// guard takes each one's, under its own name, before it is renamed to a
	// holding name, and keeps them until the root is gone. It also refuses an
	// instance that appeared since the listing above.
	guard, releaseGuard := newUnlistedInstanceGuard(workspaceRoot, instances)
	defer releaseGuard()
	if err := guard(); err != nil {
		return guardStop(err, "run niwa destroy --workspace again once it is done")
	}
	// Every lock a registration needs is held now.
	if err := refuseWorkspaceHold(workspaceRoot); err != nil {
		return err
	}
	// Before anything is renamed or the name is asked for, and once more below.
	if err := refuseMountedWorkspace(workspaceRoot); err != nil {
		return err
	}
	// The directories niwa doesn't list weren't in the preflight.
	if err := owedWakesInWorkspace(workspaceRoot, instances); err != nil {
		return err
	}
	// Before the scan, which would keep the whole workspace too, as one with a
	// repository it couldn't check: the command stops here instead, naming the
	// damaged state file and the ways on.
	for _, inst := range instances {
		if err := markerUnreadableError(inst); err != nil {
			return err
		}
	}
	judgment := newRootJudgment(workspaceRoot)
	// Registered after the locks' release, so it runs first: a held directory
	// goes back to its own name while its lock is still held. Not when the root
	// is gone.
	defer func() {
		if _, statErr := os.Lstat(workspaceRoot); os.IsNotExist(statErr) {
			return
		}
		if rerr := judgment.restore(cmd.ErrOrStderr()); rerr != nil {
			retErr = joinRestoreError(retErr, rerr)
		}
	}()

	// Judge every instance as an unforced destroy of it does, and every
	// unlisted directory after them. The scan starts git only through the
	// removal pass's command builder from its own removal environment, which
	// the parallel scan's workers share (its lazily filled parts are under its
	// lock); before its first git call in an instance it runs the removal walk
	// and the configuration check on every repository the walk finds, a
	// flagged one getting no further git call and being listed as loss naming
	// the key.
	scanEnv := removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	defer scanEnv.Close()

	// Each instance's linked worktrees are found before the scan, so its walk
	// reads each through its repository and not a second time as a repository
	// of its own.
	worktrees := make([]*removalpass.DestroyWorktrees, 0, len(instances))
	defer func() {
		for _, w := range worktrees {
			w.Close()
		}
	}()
	found := make(map[string][]removal.Worktree, len(instances))
	created := make(map[string]time.Time, len(instances))
	relSets := make(map[string]release.Set, len(instances))
	for _, inst := range instances {
		w := removalpass.NewDestroyWorktrees(ctx, workspaceRoot, inst, false)
		worktrees = append(worktrees, w)
		found[inst] = w.Found
		// The instance's releases, read once under the lock and bound to the
		// creation time its state records. One that can't be read is no
		// release, so the scan lists what it finds.
		if c, err := removal.InstanceCreated(inst); err == nil {
			created[inst] = c
			relSets[inst] = release.Load(enginebase.HomeDir(), workspaceRoot, filepath.Base(inst), c)
		}
	}
	walk := func(ctx context.Context, dir string) []workspace.WalkedRepository {
		return removalpass.CleanupScanWalk(removalpass.DestroyScanWalk(scanEnv), found[dir])(ctx, dir)
	}
	scans, scanErr := workspace.ScanInstancesParallel(workspaceRoot, instances, 0,
		append(destroyScanOptions(ctx, scanEnv, walk),
			workspace.WithReleasesFor(func(dir string) release.Set { return relSets[dir] }))...)
	if scanErr != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: scanning the instances' repositories: %w", scanErr), clidoc.AnswerCouldNotCheck)
	}
	if len(scans) != len(instances) {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: the scan returned %d result(s) for %d instance(s)", len(scans), len(instances)), clidoc.AnswerCouldNotCheck)
	}
	// The sessions destroy will pass to claude rm, which deletes each one's
	// job directory: each directory is vetted, then judged with its instance
	// below. A vet that fails refuses after the judgment and the confirmation.
	// The session store is read once for them all: a read for each instance
	// could fail for one and leave its sessions' directories unjudged.
	var sessions []removalpass.ClaudeSessionRow
	var byInstance, left map[string][]removalpass.ClaudeSessionRow
	var vetErr error
	var finisher *removalpass.JobDirFinisher
	if !destroyKeepSession {
		var closeFinisher func()
		finisher, closeFinisher = newHandFinisher(cc, workspaceRoot, false)
		defer closeFinisher()
		inInstances, err := owningClaudeMappings(workspaceRoot, instances)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w; run niwa destroy --workspace again once that is settled", err), clidoc.AnswerCouldNotCheck)
		}
		if err := refuseRecordsLeftWithRoot(ctx, finisher, inInstances, listSessions, "niwa destroy --workspace"); err != nil {
			return err
		}
		sessions, byInstance = destroySessionsByInstance(ctx, workspaceRoot, instances, listSessions)
		// With them, the directories Claude Code left of sessions it no
		// longer lists, which destroy removes itself.
		if vetErr = removalpass.VetBeforeRemoval(ctx, cc, sessions); vetErr == nil {
			left, vetErr = destroyLeftSessions(ctx, finisher, instances, listSessions)
		}
	}

	// Each instance's worktrees are read the way an unforced single-instance
	// destroy reads them, one instance after another once the parallel scan is
	// done. Something that changed under the walk refuses the whole destroy.
	for i, inst := range instances {
		var jobs []removalpass.DoomedJobDir
		if vetErr == nil {
			jobs, vetErr = vettedJobDirs(cc, slices.Concat(byInstance[filepath.Clean(inst)], left[filepath.Clean(inst)]))
		}
		findings, err := worktrees[i].Scan(ctx)
		if err != nil {
			return answerOr(err, clidoc.AnswerCouldNotCheck)
		}
		judgment.judgeInstance(ctx, scanEnv, inst, scans[i], worktrees[i], findings, created[inst], relSets[inst], jobs)
	}

	// Then every directory niwa doesn't list, under a holding name.
	unlisted, err := workspace.UnlistedDirs(workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), clidoc.AnswerCouldNotCheck)
	}
	if err := judgment.holdUnlisted(ctx, scanEnv, unlisted); err != nil {
		return err
	}
	if err := judgment.refusal(); err != nil {
		return err
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "This destroys %d instance(s) and the workspace at %s.\n", len(instances), workspaceRoot)
	workspace.FormatScans(scans, cmd.ErrOrStderr(), "")
	for _, line := range judgment.letGo {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}

	if confirm == "" {
		if !IsStdinTTY() {
			return fmt.Errorf("--workspace needs the workspace name and stdin is not a terminal; aborting (pass --confirm %s to confirm without a prompt)", workspaceName)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), `Type "%s" to confirm deletion (or Ctrl-C to abort):`+"\n", workspaceName)
		matched, err := ReadConfirmation("> ", workspaceName, os.Stdin, cmd.ErrOrStderr())
		if err != nil {
			return fmt.Errorf("confirmation aborted: %w", err)
		}
		if !matched {
			return fmt.Errorf("confirmation did not match workspace name; aborting")
		}
	}
	if afterDestroyJudgment != nil {
		afterDestroyJudgment(workspaceRoot)
	}
	// The prompt may have been open for long, so everything is judged again.
	if err := judgment.lookAgain(ctx); err != nil {
		return err
	}
	if err := owedWakesInWorkspace(workspaceRoot, instances); err != nil {
		return err
	}
	if err := refuseMountedWorkspace(workspaceRoot); err != nil {
		return err
	}

	parent := filepath.Dir(workspaceRoot)

	// The workspace's watch schedule goes before any instance: a pass the
	// timer started now would run in a workspace being taken apart. A pass
	// still running after the wait stops the destroy with the schedule
	// disarmed and every instance kept.
	scheduleGone, err := removeScheduleFor(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), workspaceRoot)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %v", err), clidoc.AnswerCouldNotCheck)
	}
	defer scheduleGone()

	// The locks above cover only the instances enumerated before the scan
	// and the prompt. An instance restored or provisioned since (a resume
	// bringing back a destroyed one, say) is under none of them, was never
	// checked, and may have a worker in it. So the workspace is read again
	// here, still under the held locks, and any instance outside that list, or
	// a directory the judgment didn't hold, refuses all of it before a session
	// or a directory goes.
	guard = judgment.appearedCheck(guard)
	if err := guard(); err != nil {
		return guardStop(err, "run niwa destroy --workspace again once it is done")
	}

	// A job directory that failed its vet, in any instance, stops the whole
	// destroy before the first removal step, with nothing removed.
	if vetErr != nil {
		return destroyVetRefusal(vetErr)
	}

	// The worktrees, before the sessions, as an unforced single-instance
	// destroy removes them: every worktree in every instance has its
	// configuration read again and a fresh status taken before the first
	// removal anywhere, so a reason, a read that fails or a change the
	// listing didn't show, in any instance, stops the destroy with every
	// worktree, session and instance kept. Then each instance's worktrees go
	// through the no-follow walk with no git call in between; a worktree the
	// walk won't remove goes with the instance directory.
	for _, w := range worktrees {
		if err := w.Recheck(ctx); err != nil {
			return answerOr(err, clidoc.AnswerCouldNotCheck)
		}
	}
	// The sessions are read again too: only the ones judged may go.
	if !destroyKeepSession {
		if err := destroySessionsUnchanged(ctx, workspaceRoot, instances, listSessions, sessions, false); err != nil {
			return err
		}
	}
	if err := judgment.unchanged(ctx); err != nil {
		return err
	}
	if err := owedWakesInWorkspace(workspaceRoot, instances); err != nil {
		return err
	}
	// The removal record of what it lets go is written after the last read
	// and before the first removal, so no released work goes unrecorded; a
	// write that fails keeps the workspace. The record stays if the removal
	// then fails part way, since released work may already be gone.
	if err := judgment.writeRecords(cmd.ErrOrStderr()); err != nil {
		return answerOr(err, clidoc.AnswerCouldNotCheck)
	}
	judgment.checkWorktrees(ctx)
	// Read again before the first removal: the prompt may have been open for
	// long, and a directory niwa doesn't list was under no lock until late.
	if err := protectWorkspaceRefusal(workspaceRoot); err != nil {
		return err
	}
	if !destroyKeepSession {
		damaged = readDamagedRecords(workspaceRoot)
	}
	for _, w := range worktrees {
		if err := w.RemoveChecked(cmd.ErrOrStderr()); err != nil {
			return answerOr(err, clidoc.AnswerCouldNotCheck)
		}
	}

	reporter := workspace.NewReporter(cmd.ErrOrStderr())
	var keptRunning []string
	var settleMappings []workspace.SessionMapping
	if !destroyKeepSession {
		for _, r := range judgment.records {
			finisher.LetGo = append(finisher.LetGo, r.letGo...)
		}
		keptRunning, settleMappings, err = removeOwningSessionsListed(ctx, reporter, workspaceRoot, instances, listSessions, sessions, finisher, true)
		if err != nil {
			for _, id := range keptRunning {
				reportKeptOnReap(reporter, id, false)
			}
			return jobDirStop("every instance and the workspace were kept", "niwa destroy --workspace", err)
		}
	}

	// Only the locked, checked list is removed, and the root stays while
	// anything else is in it. An unknown home leaves the plugin store alone.
	home, _ := os.UserHomeDir()
	// Read before the root goes, removed after: see destroyedRegistryEntries.
	entries := registryEntriesFor(workspaceRoot)
	err = workspace.DestroyWorkspace(workspaceRoot, workspace.DestroyWorkspaceOpts{
		Reporter:              reporter,
		ProgressOut:           cmd.ErrOrStderr(),
		Instances:             instances,
		BeforeInstanceRemoval: func(dir string) error { return judgment.instanceUnchanged(ctx, dir) },
		BeforeRootRemoval: func() error {
			// Every instance is gone and the root, with the on-reap
			// configuration, is not yet: the command and the records. The
			// commands take time, so the root is checked again after them.
			if err := guard(); err != nil {
				return err
			}
			// A claude rm that failed can still have dropped the session's
			// entry, and that session's record goes with the root too.
			if !destroyKeepSession {
				if err := refuseRecordsLeftWithRoot(ctx, finisher, settleMappings, listClaudeSessionsOnce(cc), "niwa destroy"); err != nil {
					return err
				}
			}
			judgment.onReapRan = settleRemovedSessions(workspaceRoot, cmd.ErrOrStderr(), settleMappings, true)
			if err := guard(); err != nil {
				return err
			}
			if err := judgment.unlistedUnchanged(ctx); err != nil {
				return err
			}
			judgment.reportLeftByOnReap(cmd.ErrOrStderr())
			return nil
		},
		Home:     home,
		StoreOut: cmd.ErrOrStderr(),
	})
	// Whether a kept session's record went with the root is known only now:
	// a root DestroyWorkspace kept (an instance appeared, the guard refused,
	// the removal failed) still holds the record, and a later reap runs the
	// command for it. A root that can't be checked is read as kept: the
	// record may still be there, and a promise of a later reap is the claim
	// that stays true if it is.
	rootGone := false
	if _, statErr := os.Lstat(workspaceRoot); os.IsNotExist(statErr) {
		rootGone = true
	}
	for _, id := range keptRunning {
		reportKeptOnReap(reporter, id, rootGone)
	}
	if err != nil {
		return workspaceRemovalAnswer(err)
	}
	entries.remove(cmd.ErrOrStderr())

	fmt.Fprintf(cmd.OutOrStdout(), "Destroyed workspace: %s\n", workspaceRoot)

	if parent != "" {
		if err := writeLandingPath(parent); err != nil {
			return fmt.Errorf("writing landing path: %w", err)
		}
		hintShellInit(cmd)
	}
	return nil
}

// jobDirStop is a destroy that stopped at a job directory with its session's
// agent entry gone, or before it because the session store couldn't be read:
// kept says what was kept, and command finds the directory again.
func jobDirStop(kept, command string, err error) error {
	answer := removalpass.VetAnswer(err)
	var left *removalpass.JobDirLeftError
	if errors.As(err, &left) || errors.Is(err, errSessionStoreUnread) {
		answer = clidoc.AnswerCouldNotCheck
	}
	return removalpass.WithAnswer(fmt.Errorf("%s: %w%s; run %s again once that is settled", kept, err, strings.TrimSuffix(removalpass.VetRemedy(err), "."), command), answer)
}

// jobDirBegan reports whether part of the job directory err is about is gone.
func jobDirBegan(err error) bool {
	var kept *removalpass.JobDirKeptError
	return errors.As(err, &kept) && kept.Began
}

// afterDestroyJudgment, when set, runs once a whole-workspace destroy has
// judged and confirmed and before it removes anything. A variable so a test can
// change the root, or take a lock, between the two.
var afterDestroyJudgment func(workspaceRoot string)

// guardStop is the refusal of the guard's error: the guard's text and the
// answer it carries (held for something that appeared, could-not-check for
// a read or a lock), with the step to take.
func guardStop(err error, next string) error {
	answer := clidoc.AnswerCouldNotCheck
	var an removalpass.RefusalAnswerer
	if errors.As(err, &an) && an.RefusalAnswer() != "" {
		answer = an.RefusalAnswer()
	}
	return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %v; %s", err, next), answer)
}

// workspaceRemovalAnswer is the answer of an error DestroyWorkspace returns:
// the guard's own answer when it has one, held for the instance it found
// in the root before removing it and for a mount, and could-not-check for a
// removal that failed.
func workspaceRemovalAnswer(err error) error {
	if err != nil && strings.HasPrefix(err.Error(), "kept the workspace root: instance ") {
		return answerOr(err, clidoc.AnswerHeld)
	}
	return answerOr(err, removalpass.DirectoryAnswer(err))
}

// refuseMountedWorkspace is the refusal to destroy a workspace with something
// mounted anywhere below its root, or whose mounts can't be read.
func refuseMountedWorkspace(workspaceRoot string) error {
	err := mounts.Under(workspaceRoot)
	if err == nil {
		return nil
	}
	return removalpass.WithAnswer(fmt.Errorf("nothing was destroyed: %w", err), removalpass.DirectoryAnswer(err))
}

// newUnlistedInstanceGuard returns a check that refuses while workspaceRoot
// holds anything a whole-workspace destroy must not remove along with the
// root: an instance not in listed, or a directory not in listed whose
// instance lock another niwa command holds (a resume part-way through
// restoring an instance, before its state file is written). Each such
// directory whose lock is free has it taken and held until release runs, so
// nothing can start acting on it before the root is gone. The check may run
// more than once; a lock it already holds is not tried again.
func newUnlistedInstanceGuard(workspaceRoot string, listed []string) (check func() error, release func()) {
	known := make(map[string]bool, len(listed))
	for _, p := range listed {
		known[filepath.Base(p)] = true
	}
	held := map[string]func(){}
	release = func() {
		for name, r := range held {
			r()
			delete(held, name)
		}
	}
	check = func() error {
		extra, err := workspace.UnlistedInstance(workspaceRoot, listed)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("enumerating instances: %w", err), clidoc.AnswerCouldNotCheck)
		}
		if extra != "" {
			// Something found: an instance that wasn't there when it was listed.
			return removalpass.WithAnswer(fmt.Errorf("instance %s appeared while destroy ran and was kept", extra), clidoc.AnswerHeld)
		}
		entries, err := os.ReadDir(workspaceRoot)
		if err != nil {
			return removalpass.WithAnswer(fmt.Errorf("reading workspace root: %w", err), clidoc.AnswerCouldNotCheck)
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || known[name] || held[name] != nil || strings.HasPrefix(name, ".") || !workspace.ValidName(name) {
				continue
			}
			r, err := instancelock.Take(filepath.Join(workspaceRoot, name), "destroy")
			if err != nil {
				return removalpass.WithAnswer(fmt.Errorf("instance %s was kept: %s", name, instancelock.Reason(err)), clidoc.AnswerCouldNotCheck)
			}
			held[name] = r
		}
		return nil
	}
	return check, release
}

// loadWorkspaceName reads .niwa/workspace.toml at workspaceRoot and
// returns the EffectiveConfigName-resolved workspace name (honoring any
// `niwa init <name>` override).
func loadWorkspaceName(workspaceRoot string) (string, error) {
	configPath := filepath.Join(workspaceRoot, config.ConfigDir, config.ConfigFile)
	result, err := config.Load(configPath)
	if err != nil {
		return "", fmt.Errorf("loading workspace config: %w", config.ParseProblem(config.ConfigFile, err))
	}
	return removalpass.ResolveEffectiveWorkspaceName(workspaceRoot, result.Config)
}
