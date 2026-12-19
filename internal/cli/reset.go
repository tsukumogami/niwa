package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	rootCmd.AddCommand(resetCmd)
	resetCmd.Flags().BoolVar(&resetForce, "force", false, "skip uncommitted changes check")
	resetCmd.ValidArgsFunction = completeInstanceNames
}

var resetForce bool

// resetPlace places the caller of niwa reset against the workspace at root.
// A variable so a test can place its caller.
var resetPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

var resetCmd = &cobra.Command{
	Use:         "reset [instance]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Reset a workspace instance",
	Long: `Reset destroys and recreates a workspace instance from its configuration.

If no instance name is given, the current directory is used to discover the
enclosing instance. The workspace configuration must come from a remote source
(cloned config repo). Local-only workspaces cannot be reset because the
configuration would be lost; use destroy + init instead.

By default, reset refuses to proceed if any repository in the instance has
uncommitted changes, or if any can't be checked: a recorded repository name
that leads outside the instance, a configuration key that names a program,
or a repository git can't safely read. Use --force to skip this check.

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

	// Who runs this is settled first, before the lock and the uncommitted
	// check, and --force doesn't reach it: reset removes the instance, so it
	// takes destroy's rule, an agent session resetting only an instance
	// whose every session is in its own dispatch subtree.
	place := unattendedPerson(cmd.ErrOrStderr(), "reset", instanceDir, resetPlace(workspaceRoot))
	if err := instanceCallerRefusal(verbReset, workspaceRoot, instanceDir, place); err != nil {
		return err
	}

	// Reset holds the instance's lock once, from before it judges the
	// instance until the new one is ready: it destroys and then creates under
	// the one hold, neither taking the lock again (that would block on this
	// hold), so no apply can start between the two.
	releaseInstance, lockErr := takeInstanceLockWait(instanceDir, "reset")
	if lockErr != nil {
		return busyInstanceError(instanceDir, lockErr)
	}
	defer releaseInstance()

	if !resetForce {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		dirty, unchecked, err := checkResetUncommitted(ctx, workspaceRoot, instanceDir)
		if err != nil {
			return fmt.Errorf("checking for uncommitted changes: %w", err)
		}
		if err := reportResetCheck(cmd.ErrOrStderr(), dirty, unchecked); err != nil {
			return err
		}
	}

	// Load state before destroying to capture the instance name.
	state, err := workspace.LoadState(instanceDir)
	if err != nil {
		return fmt.Errorf("loading instance state: %w", err)
	}

	// Check that the config comes from a remote source (cloned config repo).
	configDir := filepath.Join(workspaceRoot, config.ConfigDir)
	if !isClonedConfig(configDir) {
		return fmt.Errorf("cannot reset a local-only workspace; the config would be lost. Use destroy + init instead.")
	}

	configPath := filepath.Join(configDir, config.ConfigFile)
	result, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading workspace config: %w", err)
	}
	token := resolveGitHubToken()
	gh := github.NewAPIClient(token)

	applier := workspace.NewApplier(gh)
	configureDeveloperHome(applier)
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	// Reset runs runPipeline; wire the plugin auto-installer so the
	// rank-2 overlay notice fired during the pipeline triggers
	// /niwa:migrate-config install. Reset doesn't surface its own
	// --no-install-plugins flag — the persistent
	// auto_install_plugins=false global setting is honored.
	configurePluginAutoInstall(applier, false)

	// Reconcile before the config drives the rebuild (issue #227) -- reset exists
	// to rebuild from the current config. Reports through the applier's default
	// stderr reporter; the cmd-bound one below is DestroyInstance's.
	//
	// This runs before the destroy below on purpose: a reconcile that fails --
	// unreachable source, a refetch that cannot complete -- returns here with
	// the instance still intact, rather than leaving the user with nothing
	// where their instance was.
	result, err = workspace.ReconcileAndReloadConfig(cmd.Context(), configPath, gh, applier.Reporter, result)
	if err != nil {
		return err
	}
	// Surface config-load warnings once, against the effective config.
	for _, w := range result.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	cfg := result.Config

	// The authority record goes with the instance; which dispatch it
	// belongs to is read now, so the record can come back from the root's
	// copy once the instance is recreated.
	authorityDispatchID := instanceDispatchID(workspaceRoot, instanceDir)

	// Destroy the instance.
	if err := workspace.DestroyInstance(workspaceRoot, instanceDir,
		workspace.WithDestroyReporter(workspace.NewReporter(cmd.ErrOrStderr()))); err != nil {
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
	registryName, err := resolveEffectiveWorkspaceName(workspaceRoot, cfg)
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
