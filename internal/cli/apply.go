package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

func init() {
	rootCmd.AddCommand(applyCmd)
	applyCmd.Flags().StringVar(&applyInstance, "instance", "", "target a specific instance by name")
	applyCmd.Flags().BoolVar(&applyAllowDirty, "allow-dirty", false, "apply even if config directory has uncommitted changes")
	applyCmd.Flags().BoolVar(&applyNoPull, "no-pull", false, "skip pulling latest changes into existing repos")
	applyCmd.Flags().BoolVar(&applyAllowPlaintextSecrets, "allow-plaintext-secrets", false,
		"bypass the public-repo plaintext-secrets guardrail and downgrade all .env.example failure-policy failures to warnings. Strictly one-shot -- no state persistence.")
	applyCmd.Flags().BoolVar(&applyForce, "force", false,
		"force apply through a detected URL change against a legacy working tree (PRD R26-R27).")
	applyCmd.Flags().BoolVar(&applyNoInstallPlugins, "no-install-plugins", false,
		"skip auto-installing the embedded niwa Claude Code plugin (otherwise installed once when a rank-2 source is detected).")
	applyCmd.Flags().BoolVar(&applyCascade, "cascade", false,
		"at the workspace root, or with a workspace name, also re-converge every instance beneath the root and each instance's worktrees after refreshing the root-managed config. Without it a root apply refreshes the root only. Has no effect at an instance or a worktree.")
	applyCmd.Flags().BoolVar(&applyNoCascade, "no-cascade", false,
		"at the workspace root, refresh the root-managed config only and do not re-converge the instances beneath it. This is already the default; the flag states it explicitly and silences the line saying instances were skipped. Has no effect at an instance (its worktrees refresh with it under the inherit model) or at a worktree (leaf scope).")
	applyCmd.MarkFlagsMutuallyExclusive("cascade", "no-cascade")
	applyCmd.Flags().IntVar(&applyParallel, "parallel", 0,
		"maximum repos to clone concurrently (>=1). Lower this on slow or flaky networks; 1 clones serially. Overrides the [global] clone_workers config. 0 (the default) uses clone_workers, else niwa's built-in default.")
	registerStrictSecretsFlag(applyCmd, &strictSecretsApply)
	// Last: it declares a mutual-exclusion group against --strict-secrets.
	registerAllowMissingSecretsFlag(applyCmd)
	applyCmd.ValidArgsFunction = completeWorkspaceNames
	_ = applyCmd.RegisterFlagCompletionFunc("instance", completeInstanceNames)
}

var (
	applyInstance              string
	applyAllowDirty            bool
	applyNoPull                bool
	applyAllowPlaintextSecrets bool
	applyForce                 bool
	applyNoInstallPlugins      bool
	applyCascade               bool
	applyNoCascade             bool
	applyParallel              int
)

var applyCmd = &cobra.Command{
	Use:         "apply [workspace-name]",
	Annotations: map[string]string{applyPipelineAnnotation: "true"},
	Short:       "Apply workspace configuration",
	Long: `Apply converges the subtree rooted at the current scope. It discovers the
workspace configuration and converges everything at or below where you run it,
never climbing above the current scope or touching siblings. The workspace root
is the exception: there apply refreshes the root-managed config only, unless
--cascade asks it to re-converge the instances beneath too. For each managed
repo, apply clones missing repos and pulls latest changes into existing repos
that are clean and on their configured default branch. Repos with uncommitted
changes or on non-default branches are skipped with a warning. Use --no-pull to
skip pulling entirely.

A repo is cloned only into a folder that is missing or empty. When its folder
holds files but isn't a git clone, or niwa can't read it, apply leaves the
folder as it is and fails with an error that names it. Move the files somewhere
else or remove the folder, then run apply again.

The default branch for each repo is resolved from: per-repo branch config,
workspace default_branch setting, or "main" as the fallback.

Scope resolution (when no workspace-name argument is given):
  1. If --instance is set, converge that named instance and its worktrees.
  2. If cwd is inside a worktree, converge that worktree only (never the parent
     instance or sibling worktrees).
  3. If cwd is inside an instance, converge that instance and its worktrees.
  4. If cwd is at the workspace root, materialize the root-managed config and
     stop: the instances beneath the root are left as they are. With --cascade,
     also converge every instance and each instance's worktrees. The workspace
     root itself is never converged as an instance: apply manages only its
     root-level config and clones no repos into the root. The root's own .niwa/
     counts as the root.

From any other directory under the workspace root (one that is not an instance,
a worktree, or the root itself, such as a directory an interrupted create left
behind), apply refuses, with or without --instance. It never falls back to the
root's scope.

At the workspace root, apply refreshes only the root-managed config (hooks,
permission posture, CLAUDE.md) by default. When instances were left as they
were, it says so in one line on stderr and names --cascade. Use --cascade to
re-converge every instance beneath the root as well. --no-cascade states the
root-only default explicitly and drops that line; the two flags can't be
combined. Neither flag has any effect at an instance or a worktree: an instance
always converges together with its worktrees (the inherit model makes a
worktree a derived view of its instance, not an independently skippable
scope), and a worktree is a leaf with nothing below it. This root-only default
is an intentional pre-1.0 change: a root apply used to re-converge every
instance.

Apply destroys nothing and is a no-op
where everything is current, apart from config files the source supplied: a
refresh of .niwa/ replaces those and removes the ones the source dropped. Files
under .niwa/ that the source does not supply are kept.

If a workspace name is given as a positional argument, it is resolved through
the global registry (~/.config/niwa/config.toml) to find the workspace root
directory, which is then applied as a root apply: the root-managed config only,
or every instance as well with --cascade. When the workspace root is itself the
only instance (a workspace created in place by niwa init), apply converges that
instance; --no-cascade there converges nothing.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runApply,
}

// runApply implements the apply command logic. It is extracted from the cobra
// command for testability.
func runApply(cmd *cobra.Command, args []string) error {
	var (
		scope *workspace.ApplyScope
		err   error
	)

	if len(args) == 1 {
		// Registry lookup path: resolve workspace name to root, then apply all.
		scope, err = resolveRegistryScope(args[0])
	} else {
		// Scope resolution from cwd.
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return fmt.Errorf("getting working directory: %w", cwdErr)
		}
		scope, err = workspace.ResolveApplyScope(cwd, applyInstance)
	}
	if err != nil {
		return err
	}

	// Worktree scope: converge that worktree alone, never the parent instance
	// or siblings. This re-syncs the worktree's CLAUDE content through the same
	// shared helper `niwa worktree apply` uses. Under the inherit model a
	// worktree is a derived view of its instance: it inherits the instance's
	// already-materialized environment and does not resolve secrets on the
	// worktree path itself, so it does not need the instance-level applier setup
	// below. --cascade and --no-cascade are no-ops here: a worktree is a leaf
	// scope with no children to descend into.
	if scope.Mode == workspace.ApplyWorktree {
		return runApplyWorktreeScope(cmd, scope)
	}

	configPath := scope.Config
	if configPath == "" {
		return fmt.Errorf("could not locate workspace configuration")
	}

	// Built before anything is taken or written, so an address the check
	// refuses changes nothing. Only a worktree apply, handled above, builds none.
	gh, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		return err
	}

	// A root apply holds the workspace's apply lock for its run, so the
	// removal pass's trim removes no build tree while it converges the
	// instances.
	if scope.Mode == workspace.ApplyAll && scope.WorkspaceRoot != "" {
		release, lockErr := takeApplyLock(cmd.Context(), scope.WorkspaceRoot, cmd.ErrOrStderr())
		if lockErr != nil {
			return lockErr
		}
		defer release()
	}

	configDir := filepath.Dir(configPath)
	result, err := loadConfigExplainingAside(configPath)
	if err != nil {
		return err
	}
	cfg := result.Config

	// PRD R26-R27: detect URL change against a legacy working tree
	// before any sync happens. When the registry's source URL differs
	// from what the on-disk dir is tracking, refuse without --force.
	if changeErr := checkConfigSourceURLChange(configDir, cfg, applyForce); changeErr != nil {
		return changeErr
	}

	applier := newInteractiveApplier(gh)
	provision.ConfigureDeveloperHome(applier)
	applier.NoPull = applyNoPull
	applier.AllowDirty = applyAllowDirty
	// --parallel wins when > 0; otherwise the [global] clone_workers config
	// (resolved below when it loads) sets the default; otherwise the Applier
	// falls back to its built-in default.
	applier.CloneWorkers = applyParallel
	// One collector for the whole command, drained once below: apply may
	// converge several instances, and R6 asks for a single consolidated report
	// rather than one per instance. The collector deduplicates, so a key
	// missing in every instance is named once.
	defer wireKeyReport(applier, cmd.ErrOrStderr())()
	provision.ConfigurePluginInstall(applier, applyNoInstallPlugins)
	if applyAllowDirty {
		// PRD R32: --allow-dirty is meaningless under the snapshot
		// model and slated for removal in v1.1. Print the deprecation
		// notice once per process invocation.
		fmt.Fprintln(os.Stderr, "warning: --allow-dirty is no longer meaningful under the snapshot model and will be removed in v1.1")
	}
	applier.AllowPlaintextSecrets = applyAllowPlaintextSecrets

	// Reconcile the workspace-root config snapshot from its source BEFORE the
	// loaded config drives root materialization and the instance loop below
	// (issue #214). Ordering only: it runs after checkConfigSourceURLChange
	// above, so the --force gate still sees pre-sync state. It is NOT the
	// re-materialization that gate's doc describes -- refreshSnapshot refetches
	// from the source recorded in the provenance marker and never consults the
	// registry's URL, so a marker-bearing snapshot is not re-pointed at a
	// changed registry URL by anything on this path.
	result, err = workspace.ReconcileAndReloadConfig(cmd.Context(), configPath, gh, applier.Reporter, result)
	if err != nil {
		return err
	}
	cfg = result.Config

	// Surface config-load warnings once, reflecting the effective
	// (post-reconcile) config.
	for _, w := range result.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}

	// No agent is resolved here. Every apply prepares the workspace for every
	// agent niwa enumerates, so there is nothing to select.

	// Resolved once for the whole command, against the post-reconcile config,
	// so every instance in the cascade is converged under the same strictness.
	applier.StrictSecrets = strictSecretsFor(cmd, strictSecretsApply, cfg)

	// Resolve the effective workspace name for registry operations.
	// configDir is `<workspaceRoot>/.niwa`, so its parent is where
	// `niwa init <name>` persisted any ConfigNameOverride.
	effectiveName, nameErr := removalpass.ResolveEffectiveWorkspaceName(filepath.Dir(configDir), cfg)
	if nameErr != nil {
		return nameErr
	}

	// Wire global config and ConfigSourceURL from the registry if available.
	if globalCfg, gErr := config.LoadGlobalConfig(); gErr == nil {
		// Always set GlobalConfigDir when the path resolves. SyncConfigDir
		// is a no-op when the directory has no git remote, and the niwa.toml
		// reader silently skips the file when it doesn't exist — so the guard
		// on GlobalConfig.Repo is not needed for safety, and omitting it lets
		// manually-maintained personal overlays (no remote configured) work.
		if gDir, gErr := config.GlobalConfigDir(); gErr == nil {
			applier.GlobalConfigDir = gDir
		}
		// clone_workers is the host-level concurrency default; --parallel (set
		// above) overrides it when provided.
		if applyParallel <= 0 {
			applier.CloneWorkers = globalCfg.CloneWorkers()
		}
		// ConfigSourceURL is the original GitHub URL stored at init time.
		// It enables convention overlay discovery when OverlayURL is not yet
		// in InstanceState (i.e., overlay was never discovered for this instance).
		if entry := globalCfg.LookupWorkspace(effectiveName); entry != nil {
			applier.ConfigSourceURL = entry.SourceURL
		}
	}

	// Workspace-root scope: materialize the root-managed config. This is the
	// top of the subtree at the root scope and runs on every root apply; the
	// root-only default (no --cascade) stops the operation right after it,
	// skipping the instance loop below. MaterializeWorkspaceRoot
	// is content-idempotent — it produces the same bytes when the config is
	// already current — but it does not skip the write: it rewrites the
	// root-managed files via unconditional os.WriteFile on every apply.
	if scope.Mode == workspace.ApplyAll && scope.WorkspaceRoot != "" {
		// Probe the harness once and share the answer with every instance
		// below, so the workspace root and each instance make the same
		// hook-or-deny choice. Narrower scopes write no workspace root, so
		// they leave applier.Harness nil and the Applier probes once itself.
		harness := workspace.ProbeHarness(contextOrBackground(cmd.Context()))
		applier.Harness = &harness
		rootDelegation, delegationErr := rootWorktreeDelegation(cfg, harness)
		if delegationErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not resolve niwa binary path for worktree hooks (%v); installing deny fallback\n", delegationErr)
		}
		if _, mErr := workspace.MaterializeWorkspaceRoot(cfg, scope.WorkspaceRoot, workspace.RootMaterializeOptions{
			EphemeralSessionMode: workspace.EphemeralSessionMode(scope.WorkspaceRoot),
			ConfigDir:            configDir,
			WorktreeDelegation:   rootDelegation,
		}); mErr != nil {
			return fmt.Errorf("materializing workspace-root config: %w", mErr)
		}
		if rootDelegation != nil {
			if w := workspace.RootTrustWarning(applier.DeveloperHome, scope.WorkspaceRoot); w != "" {
				fmt.Fprintf(os.Stderr, "warning: %s\n", w)
			}
		}
	}

	// At the workspace root the operation stops at the root scope unless
	// --cascade asks for the instance loop. The single-instance layout (an
	// empty WorkspaceRoot from resolveRegistryScope) is the exception: there
	// the root is the instance, so a plain apply converges it, and only
	// --no-cascade skips it.
	if scope.Mode == workspace.ApplyAll && !runInstanceLoop(scope) {
		if regErr := updateRegistry(configPath, configDir, effectiveName); regErr != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", regErr)
		}
		if scope.WorkspaceRoot != "" && len(scope.Instances) > 0 && !applyNoCascade {
			fmt.Fprintln(cmd.ErrOrStderr(), rootOnlySkipLine(len(scope.Instances)))
		}
		return nil
	}

	// Apply to each instance, collecting errors instead of aborting on first
	// failure. Each instance's live worktrees are refreshed inside the instance
	// apply pipeline itself (Applier.refreshWorktreeEnvs), so there is no
	// separate per-instance worktree cascade here.
	//
	// A failure is recorded and not printed here. combineInstanceErrors names
	// every failing instance in the returned error, which Execute prints once;
	// printing here as well rendered the same multi-line message twice under
	// two different prefixes.
	//
	// Instances can be removed while the loop runs. One that is gone by the
	// time its apply fails has nothing left to converge, so it is skipped with
	// a warning rather than failing the run: a failure exit then always means
	// an instance that still exists did not converge.
	var applyErrors []instanceError
	cascading := scope.Mode == workspace.ApplyAll && scope.WorkspaceRoot != ""
	for _, instanceRoot := range scope.Instances {
		skipped, applyErr := applyInstanceGuarded(cmd, applier, cfg, configDir, instanceRoot, cascading)
		if skipped {
			continue
		}
		if applyErr != nil {
			if instanceRemoved(instanceRoot) && !errors.Is(applyErr, errInstanceGone) {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: skipped %s: the instance was removed during apply\n", instanceRoot)
				continue
			}
			applyErrors = append(applyErrors, instanceError{
				instance: instanceRoot,
				err:      applyErr,
			})
			// Skip an instance that failed to converge.
			continue
		}
	}

	// Update the global registry after all instances complete. Use the
	// effective name (override-aware) so a user-given `niwa init <name>`
	// keeps the registry entry under that key — without this, every
	// apply would create a duplicate entry under the cloned config's
	// [workspace] name (PRD AC-8d).
	if regErr := updateRegistry(configPath, configDir, effectiveName); regErr != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", regErr)
	}

	if len(applyErrors) > 0 {
		return combineInstanceErrors(applyErrors)
	}

	return nil
}

// errInstanceGone is what applyInstanceGuarded returns for an instance whose
// directory is gone by the time its apply gets the lock. instanceRemoved does
// not turn it into a skipped instance: a single-instance apply fails on it, and
// only a cascading apply skips the instance, as for any removal mid-run.
var errInstanceGone = errors.New("the instance no longer exists")

// applyInstanceGuarded applies to one instance under its instance lock. The
// lock is the command's own, taken here, never inside Applier: Applier is also
// reached by commands that already hold it.
//
// It waits a short while for the lock (a removal or another apply holds it),
// then reads the instance's marker under the lock and applies only a ready
// instance:
//
//   - a lock that isn't free in time refuses with a message that the instance is
//     busy (it names a removal only when the marker already says removing); in
//     a cascade a busy instance whose marker says removing is skipped with a
//     warning, since its removal is the reason, and any other busy instance
//     fails the run;
//   - a marker that isn't ready (provisioning or removing) refuses and names
//     `niwa destroy` as the way to finish it, with no flag to apply anyway; in a
//     cascade the instance is skipped with a warning and the rest still apply;
//   - an instance niwa watch staged a session in refuses (stagedInstanceError);
//     in a cascade it is passed over with a line that says so;
//   - a directory that is gone fails the apply without recreating it; in a
//     cascade it is skipped with the warning an instance removed mid-run gets.
//
// Nothing is written to the directory on any of the refusals. skipped reports
// the cases where the instance is passed over with its warning printed.
//
// Lock order: a root apply already holds the workspace's apply lock, and takes
// each instance's lock under it. The removal pass's trim holds an instance's lock and
// only tries the apply lock, without waiting (see removalpass.TryApplyLockFunc), so neither
// side can wait on the other for good.
func applyInstanceGuarded(cmd *cobra.Command, applier *workspace.Applier, cfg *config.WorkspaceConfig, configDir, instanceRoot string, cascading bool) (skipped bool, err error) {
	errOut := cmd.ErrOrStderr()
	release, lockErr := provision.TakeLock(instanceRoot, "apply")
	if lockErr != nil {
		if cascading {
			if st, err := workspace.LoadState(instanceRoot); err == nil && st.EffectiveLifecycle() == workspace.LifecycleRemoving {
				fmt.Fprintf(errOut, "warning: skipped %s: it is being removed\n", instanceRoot)
				return true, nil
			}
		}
		return false, provision.BusyError(instanceRoot, lockErr)
	}
	defer release()

	state, loadErr := workspace.LoadState(instanceRoot)
	switch {
	case errors.Is(loadErr, fs.ErrNotExist):
		if cascading {
			fmt.Fprintf(errOut, "warning: skipped %s: the instance was removed during apply\n", instanceRoot)
			return true, nil
		}
		return false, fmt.Errorf("instance %s: %w; nothing was applied", filepath.Base(instanceRoot), errInstanceGone)
	case loadErr == nil && !state.IsReady():
		notReady := notReadyInstanceError(instanceRoot, state)
		if cascading {
			fmt.Fprintf(errOut, "warning: skipped %s: %v\n", instanceRoot, notReady)
			return true, nil
		}
		return false, notReady
	case loadErr == nil && workspace.IsReviewInstance(instanceRoot):
		if cascading {
			fmt.Fprintf(errOut, "niwa: left %s as it is: niwa watch staged a session there, so it gets none of this apply's changes to repositories, settings or environment; the next session niwa watch stages gets them, and a person removes this one with niwa watch discard, from a terminal\n", instanceRoot)
			return true, nil
		}
		return false, stagedInstanceError(instanceRoot)
	}
	// A marker that can't be read goes on to Apply, which reports it as it
	// always has.
	return false, applier.Apply(cmd.Context(), cfg, configDir, instanceRoot)
}

// runApplyWorktreeScope converges a single worktree (the ApplyWorktree scope):
// it re-syncs that worktree's CLAUDE content and touches nothing above it. It
// resolves the worktree's repo/purpose/branch from the enclosing instance's
// session lifecycle state by matching the worktree path, then runs the same
// shared content helper `niwa worktree apply` uses.
func runApplyWorktreeScope(cmd *cobra.Command, scope *workspace.ApplyScope) error {
	target := scope.Worktree
	if target.WorktreePath == "" || target.InstanceRoot == "" {
		return fmt.Errorf("worktree scope resolved without a worktree path")
	}

	state, err := lookupWorktreeSession(target.InstanceRoot, target.WorktreePath)
	if err != nil {
		return err
	}

	var setup workspace.SetupResult
	var delivered []string
	written, err := applyContentToWorktree(target.InstanceRoot, target.WorktreePath, state.Repo, state.Purpose, state.EffectiveBranchName(), &setup, &delivered, nil, cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("re-syncing content into worktree %s: %w", target.WorktreePath, err)
	}
	reportWorktreeSetup(cmd.ErrOrStderr(), target.WorktreePath, &setup)
	refreshIgnoredBaseline(cmd.ErrOrStderr(), target.InstanceRoot, state.SessionID, state.WorktreePath, slices.Concat(written, delivered))

	fmt.Fprintf(cmd.OutOrStdout(), "apply: converged worktree at %s\n", target.WorktreePath)
	printWorktreeContentFiles(cmd, written)
	return nil
}

// lookupWorktreeSession finds the session lifecycle state whose recorded
// worktree path matches worktreePath, scanning the instance's sessions dir.
func lookupWorktreeSession(instanceRoot, worktreePath string) (worktree.SessionLifecycleState, error) {
	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	states, err := worktree.ListSessionLifecycleStates(sessionsDir)
	if err != nil {
		return worktree.SessionLifecycleState{}, fmt.Errorf("enumerating worktree sessions: %w", err)
	}
	absTarget, _ := filepath.Abs(worktreePath)
	for _, state := range states {
		absState, _ := filepath.Abs(state.WorktreePath)
		if absState == absTarget {
			return state, nil
		}
	}
	return worktree.SessionLifecycleState{}, fmt.Errorf("no session lifecycle state found for worktree %s", worktreePath)
}

// runInstanceLoop reports whether an ApplyAll apply converges the instances in
// scope. At a workspace root that takes --cascade. In the single-instance
// layout (empty WorkspaceRoot, where the root is the instance) a plain apply
// converges it, and --no-cascade skips it as it always has.
func runInstanceLoop(scope *workspace.ApplyScope) bool {
	if applyCascade {
		return true
	}
	return scope.WorkspaceRoot == "" && !applyNoCascade
}

// rootOnlySkipLine is the stderr line a root apply prints when it left n
// instances as they were.
func rootOnlySkipLine(n int) string {
	if n == 1 {
		return "niwa: refreshed the workspace root only; 1 instance was not re-converged (pass --cascade to re-converge it)"
	}
	return fmt.Sprintf("niwa: refreshed the workspace root only; %d instances were not re-converged (pass --cascade to re-converge them)", n)
}

// loadConfigExplainingAside gives apply and create the same two-folder diagnostic
// as discovery when they read a path straight from the registry.
func loadConfigExplainingAside(path string) (*config.ParseResult, error) {
	result, err := config.Load(path)
	if !errors.Is(err, fs.ErrNotExist) || filepath.Base(path) != config.ConfigFile {
		return result, err
	}

	// Only take the snapshot lock when there is a previous config to check.
	// A refresh can pass through this layout while swapping the folders.
	dir := filepath.Dir(path)
	if _, statErr := os.Stat(filepath.Join(dir+config.PrevSuffix, config.ConfigFile)); statErr != nil {
		return nil, err
	}
	release, lockErr := config.AcquireSnapshotLock(dir)
	if lockErr != nil {
		return nil, lockErr
	}
	defer release()
	if aside := config.ConfigAsideError(dir); aside != nil {
		return nil, aside
	}
	return nil, err
}

// resolveRegistryScope looks up a workspace name in the global registry and
// returns an ApplyAll scope targeting all instances under that workspace root.
func resolveRegistryScope(name string) (*workspace.ApplyScope, error) {
	globalCfg, err := config.LoadGlobalConfig()
	if err != nil {
		return nil, fmt.Errorf("loading global config: %w", err)
	}

	entry := globalCfg.LookupWorkspace(name)
	if entry == nil {
		return nil, fmt.Errorf("workspace %q not found in registry", name)
	}

	configPath := entry.Source
	configDir := filepath.Dir(configPath)
	workspaceRoot := filepath.Dir(configDir)

	instances, err := workspace.EnumerateInstances(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("enumerating instances: %w", err)
	}

	// Single-instance layout: the workspace root is itself the instance
	// (instance.json lives at workspaceRoot/.niwa/instance.json rather than
	// in a child subdirectory). EnumerateInstances only scans children, so
	// it returns empty for this layout. Fall back to treating workspaceRoot
	// as the sole instance.
	//
	// This deliberately does NOT use workspace.IsSingleInstanceLayout, which
	// additionally requires a named instance. That helper answers the worktree
	// commands' question -- "may I create and destroy worktrees in this root?"
	// -- where a freshly initialized root must say no, or worktrees land inside
	// the config directory a refresh rotates. Apply's question is different:
	// "is the root the thing I should apply to?", and for a root with state and
	// no children the answer is yes precisely when it is freshly initialized.
	// That is the bootstrap case -- `niwa init` then `niwa apply <name>` --
	// where instance_name has not been written yet and the per-instance
	// pipeline still has to run the lazy snapshot conversion and the posture
	// write. Sharing the stricter predicate here silently skipped both.
	singleInstanceLayout := false
	if len(instances) == 0 {
		if _, statErr := os.Stat(filepath.Join(workspaceRoot, workspace.StateDir, workspace.StateFile)); statErr == nil {
			instances = []string{workspaceRoot}
			singleInstanceLayout = true
		}
	}

	scope := &workspace.ApplyScope{
		Mode:      workspace.ApplyAll,
		Instances: instances,
		Config:    configPath,
	}
	// Only treat the directory as a materializable workspace root when it is a
	// genuine multi-instance root (instances are children). In the single-
	// instance layout the root IS the instance, so root materialization would
	// collide with the instance-level managed config; leave WorkspaceRoot empty
	// there so the root-config step is skipped.
	if !singleInstanceLayout {
		scope.WorkspaceRoot = workspaceRoot
	}
	return scope, nil
}

// updateRegistry updates the global registry with the workspace config path,
// preserving any existing SourceURL from a prior init --from registration.
func updateRegistry(configPath, configDir, workspaceName string) error {
	absConfigPath, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("could not resolve config path: %w", err)
	}

	workspaceRoot := filepath.Dir(configDir)
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return fmt.Errorf("could not resolve workspace root: %w", err)
	}

	// Preserve SourceURL from any existing registry entry so that convention
	// overlay discovery (which needs the original GitHub URL) keeps working
	// across multiple apply invocations. The entry is read under the lock, so
	// a SourceURL another command wrote meanwhile is the one kept.
	if err := config.UpdateGlobalConfig(func(globalCfg *config.GlobalConfig) error {
		entry := config.RegistryEntry{
			Source: absConfigPath,
			Root:   absRoot,
		}
		if existing := globalCfg.LookupWorkspace(workspaceName); existing != nil {
			entry.SourceURL = existing.SourceURL
		}
		globalCfg.SetRegistryEntry(workspaceName, entry)
		return nil
	}); err != nil {
		return fmt.Errorf("could not update registry: %w", err)
	}

	return nil
}

// instanceError pairs an instance path with its apply error.
type instanceError struct {
	instance string
	err      error
}

// instanceRemoved reports whether instanceRoot is no longer an instance: its
// state file, the mark EnumerateInstances listed it by, no longer exists. Any
// other stat error leaves the instance counted as present, so its failure
// still fails the run.
func instanceRemoved(instanceRoot string) bool {
	_, err := os.Stat(filepath.Join(instanceRoot, workspace.StateDir, workspace.StateFile))
	return errors.Is(err, fs.ErrNotExist)
}

// combineInstanceErrors returns a single error summarizing all instance failures.
func combineInstanceErrors(errs []instanceError) error {
	if len(errs) == 1 {
		return fmt.Errorf("apply failed for %s: %w", errs[0].instance, errs[0].err)
	}

	var combined []error
	for _, ie := range errs {
		combined = append(combined, fmt.Errorf("%s: %w", ie.instance, ie.err))
	}
	return fmt.Errorf("apply failed for %d instances: %w", len(errs), errors.Join(combined...))
}

// checkConfigSourceURLChange implements PRD R26-R27: refuse apply
// when the registered source URL differs from what the on-disk
// `<workspace>/.niwa/` is tracking, unless --force was passed.
//
// "On-disk URL" comes from one of two places:
//   - Provenance marker (.niwa-snapshot.toml): the snapshot model's
//     source-identity surface.
//   - Legacy git remote (`git remote get-url origin`): when the dir
//     is still a working tree from the pre-snapshot model.
//
// When the marker is absent and the dir has no git remote, this
// function returns nil (no comparison possible — local-only workspace
// or freshly-scaffolded init).
//
// When --force is passed, the function returns nil regardless. The
// caller's downstream `EnsureConfigSnapshot` / `SyncConfigDir` then
// re-materializes from the registered URL.
//
// Validates that the new source's `[workspace].name` matches the
// registered name when --force is in effect, per PRD R27 (workspace-
// name-mismatch refusal). When the new cfg has no workspace name set,
// the check is skipped (the existing config-load path validates name
// independently).
func checkConfigSourceURLChange(configDir string, cfg *config.WorkspaceConfig, force bool) error {
	registeredURL := registeredSourceURLForConfigDir(configDir)
	if registeredURL == "" {
		return nil
	}

	onDiskURL := onDiskSourceURL(configDir)
	if onDiskURL == "" {
		// No comparison possible. New workspace or local-only.
		return nil
	}

	if normalizeSourceURL(onDiskURL) == normalizeSourceURL(registeredURL) {
		return nil
	}

	if !force {
		was, now := shownurl.Source(onDiskURL), shownurl.Source(registeredURL)
		if was == now {
			now += " (written another way)"
		}
		return fmt.Errorf(`workspace config source changed
  was:  %s
  now:  %s
  The current %s on disk is from the old source. Replacing it will
  discard any uncommitted edits inside.
To proceed:
  1. cd %s && git status   # check for uncommitted work (legacy working tree)
  2. niwa apply --force     # discard and re-materialize from the new source`,
			was, now, configDir, configDir)
	}

	// --force is set. PRD R27: validate workspace-name match.
	registeredName := registeredWorkspaceNameForConfigDir(configDir)
	if registeredName != "" && cfg != nil && cfg.Workspace.Name != "" && cfg.Workspace.Name != registeredName {
		return fmt.Errorf(
			"workspace name mismatch: registered as %q but new source's workspace.toml declares %q. Use a separate `niwa init` for the new workspace, or align the names.",
			registeredName, cfg.Workspace.Name)
	}
	return nil
}

// registeredSourceURLForConfigDir looks up the workspace registered
// for configDir's parent and returns its SourceURL, or "" if not
// registered.
func registeredSourceURLForConfigDir(configDir string) string {
	root := filepath.Dir(configDir)
	globalCfg, err := config.LoadGlobalConfig()
	if err != nil {
		return ""
	}
	for _, name := range globalCfg.RegisteredNames() {
		entry := globalCfg.LookupWorkspace(name)
		if entry == nil {
			continue
		}
		if entry.Root == root {
			return entry.SourceURL
		}
	}
	return ""
}

// registeredWorkspaceNameForConfigDir returns the registered workspace
// name for configDir's parent, or "" if not found.
func registeredWorkspaceNameForConfigDir(configDir string) string {
	root := filepath.Dir(configDir)
	globalCfg, err := config.LoadGlobalConfig()
	if err != nil {
		return ""
	}
	for _, name := range globalCfg.RegisteredNames() {
		entry := globalCfg.LookupWorkspace(name)
		if entry == nil {
			continue
		}
		if entry.Root == root {
			return name
		}
	}
	return ""
}

// onDiskSourceURL returns the source URL recorded for the snapshot
// or working tree at configDir. Provenance marker takes precedence
// over the legacy git remote.
func onDiskSourceURL(configDir string) string {
	if data, err := os.ReadFile(filepath.Join(configDir, ".niwa-snapshot.toml")); err == nil {
		// Cheap parse for source_url only.
		for _, line := range splitLines(string(data)) {
			if eq := indexEqual(line); eq > 0 {
				key := trimToken(line[:eq])
				val := trimQuoted(line[eq+1:])
				if key == "source_url" {
					return val
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(configDir, ".git")); err == nil {
		if out, err := runGitOrigin(configDir); err == nil {
			return out
		}
	}
	return ""
}

// normalizeSourceURL strips trailing .git, normalizes ssh-vs-https
// for github.com, and lowercases for case-insensitive comparison.
// Used by checkConfigSourceURLChange to avoid false positives when
// the registered slug is "org/repo" but the on-disk remote is
// "git@github.com:org/repo.git".
func normalizeSourceURL(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, ".git")
	if strings.HasPrefix(s, "git@github.com:") {
		s = "github.com/" + strings.TrimPrefix(s, "git@github.com:")
	}
	if strings.HasPrefix(s, "https://github.com/") {
		s = "github.com/" + strings.TrimPrefix(s, "https://github.com/")
	}
	if strings.HasPrefix(s, "github.com/") {
		s = strings.TrimPrefix(s, "github.com/")
	}
	return strings.ToLower(s)
}

// helpers (small enough to keep local; not exporting).

func splitLines(s string) []string { return strings.Split(s, "\n") }

func indexEqual(s string) int {
	return strings.IndexByte(s, '=')
}

func trimToken(s string) string {
	return strings.TrimSpace(s)
}

func trimQuoted(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func runGitOrigin(dir string) (string, error) {
	out, err := execCommand("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// execCommand is a small indirection so tests could substitute, though
// no test currently does. Using exec.Command directly is fine; keep
// this aliased for symmetry with the wider workspace package's pattern.
var execCommand = exec.Command
