package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/guardrail"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(resetCmd)
	resetCmd.Flags().BoolVar(&resetForce, "force", false, "skip the check, end any session running in the instance and reset it anyway")
	resetCmd.ValidArgsFunction = completeInstanceNames
}

var resetForce bool

// resetPlace places the caller of niwa reset against the workspace at root.
// A variable so a test can place its caller.
var resetPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

// resetNameRefusal refuses to reset the instance at dir while name, the one in its
// state, is that of another folder: reset makes the instance again under that name,
// and would build over what is there. The two differ after dir was renamed.
func resetNameRefusal(dir, name string) error {
	target := filepath.Join(filepath.Dir(dir), name)
	there, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if own, ownErr := os.Lstat(dir); err == nil && ownErr == nil && os.SameFile(own, there) {
		return nil
	}
	return fmt.Errorf("cannot reset %s: its state has the name %q, and reset would make the instance again as %s, which is another folder; run niwa apply in %s first, which writes the folder's own name into the state; nothing was reset", dir, name, target, dir)
}

// resetTargetTaken is resetNameRefusal's last look, once the instance at dir is
// gone: something can have come to target, where reset makes it again, meanwhile.
func resetTargetTaken(dir, target string) error {
	_, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	why := "something is there now"
	if err != nil {
		why = fmt.Sprintf("niwa can't tell whether something is there (%v)", err)
	}
	return fmt.Errorf("the instance %s was removed, but it was not made again: reset would make it as %s, and %s, which stays as it is; run niwa create for a new instance", dir, target, why)
}

var resetCmd = &cobra.Command{
	Use:         "reset [instance]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Reset a workspace instance",
	Long: `Reset destroys and recreates a workspace instance from its configuration.

If no instance name is given, the current directory is used to discover the
enclosing instance. The workspace configuration must come from a remote source
(cloned config repo). Local-only workspaces cannot be reset because the
configuration would be lost; use destroy + init instead.

By default, reset runs the check niwa destroy runs and refuses whatever
destroy would refuse, with the instance left as it was: a session running in
the instance, the workspace's [session.before_remove] command exiting
non-zero for it, uncommitted changes, commits no remote has, stashes and the
other items the removal rule keeps an instance for, and any check that
couldn't run. The refusal names each one and the command that forces, which
it leaves out when the session records can't say whose the instance is.

--force skips that check and deletes what the instance holds. It first ends
each session the check would name as running, as niwa stop does, and deletes
nothing until they have exited: when one can't be ended, or Claude Code's
sessions can't be listed to find them, it refuses. It also refuses in a
session running in the instance, which it would end along with itself.

With or without --force, reset refuses when the session records can't be
read, or when a damaged one, which can't be read or parsed or names no
instance, may name this one, whatever the others say: its session can't be
told, so it can't be ended. For a damaged record the refusal names the file and
what to do about it.
It refuses too when Claude Code still lists a session that was started for the
instance and has no session record.

With or without --force, reset refuses while the session watcher's records say
niwa still owes one of the instance's sessions a wake, or gave up on waking one
it stopped in the middle of its work, or when that can't be told. The refusal
names niwa destroy --force on the instance, the one command that goes past it.

With or without --force, reset refuses while a Claude Code process of one of
the instance's sessions is still running, which can outlast the session's
stop, or when the running processes can't be listed to check for one.

With or without --force, reset refuses when the workspace configuration holds
plaintext secrets and comes from a public GitHub repository, or when niwa
can't tell from its snapshot marker whether it does.

Before anything else, reset places its caller as niwa destroy does, and
--force doesn't reach that check. A person at a terminal outside any agent
session may reset any instance. A dispatched agent session may reset an
instance only when at least one session records it and every such session
is in its own dispatch subtree, a reaped worker counting through its lineage
entry. Every other caller is refused before the lock, with nothing changed.
A scheduled job with no terminal is let through as a person when the
account's ~/.config/niwa/config.toml lists reset in [global]
unattended_person_commands, under the same rules as destroy: see niwa
destroy --help.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runReset,
}

// resetBetweenDestroyAndCreate runs after the destroy and before the create,
// while reset holds the instance lock. A seam so a test can probe that nobody
// else can take the lock in the gap; production does nothing.
var resetBetweenDestroyAndCreate = func(instanceDir string) error { return nil }

// reconcileConfigFunc is the config refresh reset runs before it deletes. A
// seam so a test can change the instance while the refresh runs.
var reconcileConfigFunc = workspace.ReconcileAndReloadConfig

func runReset(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting working directory: %w", err)
	}

	var nameArg string
	if len(args) > 0 {
		nameArg = args[0]
	}

	instanceDir, err := workspace.ResolveInstanceTarget(cwd, nameArg)
	if err != nil {
		return err
	}

	if err := workspace.ValidateInstanceDir(instanceDir); err != nil {
		return err
	}

	// Determine the workspace root (parent of instance directories).
	workspaceRoot := filepath.Dir(instanceDir)

	// Who runs this is settled first, before the lock and the removal
	// check, and --force doesn't reach it: reset removes the instance, so it
	// takes destroy's rule, an agent session resetting only an instance
	// whose every session is in its own dispatch subtree.
	place := unattendedPerson(cmd.ErrOrStderr(), "reset", instanceDir, resetPlace(workspaceRoot))
	if err := instanceCallerRefusal(verbReset, workspaceRoot, instanceDir, place); err != nil {
		return err
	}

	// Every reset builds a GitHub client for its create, so an address the
	// check refuses stops it here, before the lock and before anything is
	// written.
	if err := githubclient.Check(); err != nil {
		return err
	}

	// Reset holds the instance's lock once, from before it judges the
	// instance until the new one is ready: it destroys and then creates under
	// the one hold, neither taking the lock again (that would block on this
	// hold), so no apply can start between the two.
	releaseInstance, lockErr := provision.TakeLock(instanceDir, "reset")
	if lockErr != nil {
		return provision.BusyError(instanceDir, lockErr)
	}
	defer releaseInstance()
	if err := protectRefusal(workspaceRoot, instanceDir, "nothing was reset"); err != nil {
		return err
	}
	if err := refuseProgramHold(workspaceRoot, instanceDir, "nothing was reset"); err != nil {
		return err
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// Every claude listing reset makes runs from an empty directory under
	// ~/.niwa/w-<key>/scratch/, as destroy's do. The claude stop of a forced
	// reset doesn't: like niwa stop's, it runs from niwa's own directory.
	cc := newClaudeCalls(workspaceRoot)
	defer cc.Close()
	ctx = removalpass.WithClaudeCalls(ctx, cc)

	if !resetForce {
		// An unreadable marker names its own ways on.
		if err := markerUnreadableError(instanceDir); err != nil {
			return err
		}
		if err := checkReset(ctx, cmd.ErrOrStderr(), workspaceRoot, instanceDir, cc); err != nil {
			return resetRefused(ctx, workspaceRoot, instanceDir, err)
		}
	} else {
		if err := forcedResetRecords(workspaceRoot, instanceDir); err != nil {
			return err
		}
		// --force doesn't go past an owed wake.
		if err := owedWakeRefusal(verbReset, workspaceRoot, instanceDir); err != nil {
			return err
		}
	}

	// Load state before destroying to capture the instance name.
	state, err := workspace.LoadState(instanceDir)
	if err != nil {
		return fmt.Errorf("loading instance state: %w", err)
	}
	if err := resetNameRefusal(instanceDir, state.InstanceName); err != nil {
		return err
	}

	// Check that the config comes from a remote source (cloned config repo).
	configDir := filepath.Join(workspaceRoot, config.ConfigDir)
	if !isClonedConfig(configDir) {
		return fmt.Errorf("cannot reset a local-only workspace; the config would be lost. Use destroy + init instead.")
	}

	configPath := filepath.Join(configDir, config.ConfigFile)
	result, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading workspace config: %w", config.ParseProblem(config.ConfigFile, err))
	}
	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return err
	}

	applier := workspace.NewApplier(gh)
	provision.ConfigureDeveloperHome(applier)
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	// Reset runs runPipeline; wire the plugin auto-installer so the
	// rank-2 overlay notice fired during the pipeline triggers
	// /niwa:migrate-config install. Reset doesn't surface its own
	// --no-install-plugins flag — the persistent
	// auto_install_plugins=false global setting is honored.
	provision.ConfigurePluginInstall(applier, false)

	// Reconcile before the config drives the rebuild (issue #227) -- reset exists
	// to rebuild from the current config. Reports through the applier's default
	// stderr reporter; the cmd-bound one below is DestroyInstance's.
	//
	// This runs before the destroy below on purpose: a reconcile that fails --
	// unreachable source, a refetch that cannot complete -- returns here with
	// the instance still intact, rather than leaving the user with nothing
	// where their instance was.
	result, err = reconcileConfigFunc(cmd.Context(), configPath, gh, applier.Reporter, result)
	if err != nil {
		return err
	}
	// Surface config-load warnings once, against the effective config.
	for _, w := range result.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	cfg := result.Config

	// The create below checks this config for plaintext secrets and would stop
	// with the instance already gone, so the same check runs here first, and
	// --force doesn't reach it. The create prints the check's warnings; here
	// they are dropped.
	if err := guardrail.CheckGitHubPublicRemoteSecrets(ctx, configDir, cfg, false, io.Discard, false); err != nil {
		return err
	}

	// The authority record goes with the instance; which dispatch it
	// belongs to is read now, so the record can come back from the root's
	// copy once the instance is recreated.
	authorityDispatchID, err := instanceDispatchID(workspaceRoot, instanceDir)
	if err != nil {
		return removalpass.WithAnswer(fmt.Errorf("nothing was reset: the dispatch the instance's authority record belongs to can't be read: %w", err), clidoc.AnswerCouldNotCheck)
	}

	// The last step before the first removal, once nothing else can refuse.
	// Forced, the sessions running in the instance are ended. Unforced, the
	// reconcile above may have taken a while, so the work is judged again, all
	// of it, and this judgment is the one the deletion rests on. Then the
	// linked worktrees and the running sessions are read once more, the
	// instance is judged again for what arrived since, and the removal record
	// of what a release let go is written, as destroy does.
	//
	// Forced, a listed session without a record is looked for before all of that,
	// since its listing can take a while and the looks below are the last ones.
	if resetForce {
		if why := removalpass.UnrecordedSessionWhy(ctx, workspaceRoot, instanceDir); why != "" {
			return removalpass.WithAnswer(forcedResetRefused(errors.New(why)), clidoc.AnswerCouldNotCheck)
		}
	}
	// The folder may have come since the first look.
	if err := resetNameRefusal(instanceDir, state.InstanceName); err != nil {
		return err
	}
	// A mount in the instance stops both, and before the rest: --force doesn't
	// waive it, so its refusal must not name --force as the way out.
	if err := removalpass.MountRefusal(instanceDir); err != nil {
		return err
	}
	var record string
	if resetForce {
		// The configuration was read again and the reconcile ran since the
		// first look, which can take minutes, and the watcher may have stopped
		// a session here meanwhile. This is the last look: ending the sessions
		// comes next, and one that is ended goes with the instance.
		if err := owedWakeRefusal(verbReset, workspaceRoot, instanceDir); err != nil {
			return err
		}
		if err := endResetSessions(ctx, cmd.ErrOrStderr(), workspaceRoot, instanceDir, place); err != nil {
			return err
		}
	} else {
		worktrees, work, err := judgeReset(ctx, cmd.ErrOrStderr(), workspaceRoot, instanceDir)
		if err != nil {
			return resetRefused(ctx, workspaceRoot, instanceDir, err)
		}
		defer worktrees.Close()
		restoreMarker, err := removalpass.BeginRemoval(instanceDir, func() error {
			if err := recheckReset(ctx, workspaceRoot, instanceDir, worktrees); err != nil {
				return err
			}
			if err := owedWakeRefusal(verbReset, workspaceRoot, instanceDir); err != nil {
				return err
			}
			return work.lookAgain(ctx, verbReset, instanceDir, false)
		})
		if err != nil {
			return resetRefused(ctx, workspaceRoot, instanceDir, err)
		}
		if len(work.releasedRels) > 0 || len(work.letGo) > 0 {
			record, err = writeInstanceRemovalRecord(workspaceRoot, instanceDir, work.created, work.releasedRels, nil, work.letGo)
			if err != nil {
				restoreMarker()
				return resetRefused(ctx, workspaceRoot, instanceDir, &releaseRefusal{
					Verb: "reset", Target: filepath.Base(instanceDir), Word: removalpass.RemovalRecordUnwritten,
					Detail: fmt.Sprintf("the removal record of what it lets go couldn't be written, so the instance was kept with nothing removed: %v", err),
				})
			}
		}
		work.printReleased(cmd.ErrOrStderr())
	}

	// Destroy the instance.
	if err := workspace.DestroyInstance(workspaceRoot, instanceDir,
		workspace.WithDestroyReporter(workspace.NewReporter(cmd.ErrOrStderr()))); err != nil {
		var started *workspace.RemovalStartedError
		if !errors.As(err, &started) {
			takeBackRemovalRecord(cmd.ErrOrStderr(), workspaceRoot, record)
		}
		return err
	}

	if err := resetBetweenDestroyAndCreate(instanceDir); err != nil {
		return err
	}

	// Re-create using the same instance name. cfg.Workspace.Name is the
	// config name from workspace.toml (never mutated); state.InstanceName
	// is the directory name being recreated (e.g. "myws-2"). When the
	// workspace was initialized with `niwa init <name>`, the registry
	// entry lives under the override name, not cfg.Workspace.Name.
	registryName, err := removalpass.ResolveEffectiveWorkspaceName(workspaceRoot, cfg)
	if err != nil {
		return err
	}
	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
			applier.GlobalConfigDir = gDir
		}
		if entry := globalCfg.LookupWorkspace(registryName); entry != nil {
			applier.ConfigSourceURL = entry.SourceURL
		}
	}
	// Reset surfaces no flags of its own, so the workspace setting is the only
	// speaker here. It is consulted deliberately: reset rebuilds the same
	// instance the workspace's own create would have built, and an instance
	// that came back weaker than the workspace asked for would be the more
	// surprising outcome.
	applier.StrictSecrets = strictSecretsFor(nil, false, cfg)
	if err := resetTargetTaken(instanceDir, filepath.Join(workspaceRoot, state.InstanceName)); err != nil {
		return err
	}
	instancePath, err := applier.Create(cmd.Context(), cfg, configDir, workspaceRoot, state.InstanceName)
	if err != nil {
		return fmt.Errorf("recreating instance: %w", err)
	}

	restoreAuthorityRecord(cmd.ErrOrStderr(), workspaceRoot, instancePath, authorityDispatchID)

	fmt.Fprintf(cmd.OutOrStdout(), "Reset instance: %s\n", instancePath)
	return nil
}

// isClonedConfig reports whether the config directory was sourced
// from a remote (vs. authored locally). Per PRD R30, the new-model
// signal is the snapshot provenance marker; the legacy signal
// (`.git/` presence) is preserved as a fallback for working trees
// that haven't yet been lazy-converted to snapshots.
//
// When neither signal is present, treat as "user-authored" — same
// behavior as today's no-`.git/` path. This keeps the local-only
// workspace experience unchanged.
func isClonedConfig(configDir string) bool {
	// New-model signal: provenance marker.
	if _, err := os.Stat(filepath.Join(configDir, ".niwa-snapshot.toml")); err == nil {
		return true
	}
	// Legacy signal: .git/ directory.
	gitDir := filepath.Join(configDir, ".git")
	info, err := os.Stat(gitDir)
	if err != nil {
		return false
	}
	return info.IsDir()
}
