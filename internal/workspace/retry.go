package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// RetryRepo clones repo into the existing instance at instanceRoot, which
// records it as not cloned, and leaves every other repository as it is.
//
// The pipeline runs as it does for Apply, with three differences. Only repo
// is cloned: the other repositories are still discovered and classified, so
// the instance-level files come out as on any apply, but the mirror step, the
// clone and every per-repository step skip them, and no git command runs in
// their directories. A failed clone is a result, as with KeepGoing (which
// RetryRepo always sets): the failure is classified, repo stays cloned:
// false, the instance is kept and the outcome's Failed names it. And the
// directory is left in place when it was there before the clone. What is in it
// goes, a file somebody added while the retry ran included.
//
// The other repositories' entries in the state are carried forward unchanged,
// and so is every managed file the previous state lists outside repo's
// directory that this run didn't write again: a retry removes no file it
// didn't write. The recorded Claude trust and directory trust are carried as
// they are, and a retry writes and withdraws none: it always runs as
// WithholdTrust does, so the retried repository gets no trust entry and no
// MCP server approval, whatever opts says. It doesn't refresh the
// configuration snapshot, rewrite the instance's .gitignore or prewarm
// plugins.
//
// Before the pipeline runs, RetryRepo snapshots every directory, regular
// file and symlink under the instance root outside the repository
// directories the configuration or the state lists, links kept as links,
// and stops with an error, having changed nothing, when that would hold more
// than retrySnapshotLimit. It also logs what niwa's own steps write or remove
// outside the repository directories as they do it (retryWrites). When the
// pipeline fails, after the clone (a content or materializer step) or before
// it, or ctx is cancelled by the time it ends, that log is undone and the
// snapshot is only compared with: a path niwa wrote goes back to what it was
// just before the write, but only while it is still what niwa left. A path
// something else added, changed or deleted during the run stays as it is, one
// niwa wrote first included, and so does a file a setup script wrote there,
// which niwa can't tell from anyone else's. The returned error is the
// pipeline's own followed by the names of the paths kept that way, the first
// keptPathsNamed of them and a count of the rest. The retried repository's
// directory goes only when the run made it, a group directory the run made goes
// once it is empty, and the state file is left as it was, so it still records
// the repository not cloned.
//
// Two failures take nothing back when no other step fails. When niwa's own
// plugin or the launch plugin list can't be delivered, the state is saved with
// repo cloned and the failure is returned after it, as in Apply. When the
// state itself can't be saved, the clone and the files stay with no record of
// them.
//
// opts.Progress hears the clone step's start, the repository list (repo
// alone), repo's start and finish, the clone step's finish, the content
// step's start and finish, and the state step's start and finish around the
// save. cfg is read as Apply reads it.
func (a *Applier) RetryRepo(ctx context.Context, cfg *config.WorkspaceConfig, configDir, instanceRoot, repo string, opts CreateOptions) (CreateOutcome, error) {
	now := time.Now()
	progress := opts.Progress
	if progress != nil {
		progress.StepStarted(StepClone)
	}

	hookNiwa, err := hookNiwaToKeep(instanceRoot)
	if err != nil {
		return CreateOutcome{}, err
	}
	instanceRoot = preparedRoot(instanceRoot, hookNiwa)
	existing, err := LoadState(instanceRoot)
	if err != nil {
		return CreateOutcome{}, fmt.Errorf("loading the instance's state: %w", err)
	}
	workspaceRoot := filepath.Dir(instanceRoot)
	wsRootState, _ := LoadState(workspaceRoot)
	var wsDisclosedNotices []string
	if wsRootState != nil {
		wsDisclosedNotices = wsRootState.DisclosedNotices
	}
	configName, err := EffectiveConfigName(wsRootState, cfg)
	if err != nil {
		return CreateOutcome{}, fmt.Errorf("resolving effective workspace name: %w", err)
	}

	// The snapshot is taken before anything changes, so a run that fails can
	// name what is different; one too large to take stops the retry here.
	repoDirs := retryRepoDirs(cfg, existing, instanceRoot)
	snap, err := takeRetrySnapshot(instanceRoot, repoDirs)
	if err != nil {
		return CreateOutcome{}, fmt.Errorf("snapshotting the instance before the retry: %w", err)
	}
	cloneTargets := map[string]cloneTarget{}
	writes := &retryWrites{root: snap.root, repoDirs: repoDirs}

	result, err := a.runPipeline(ctx, cfg, configDir, instanceRoot, now, &pipelineOpts{
		command:              "retry",
		existingState:        existing,
		skipGlobal:           existing.SkipGlobal,
		overlayURL:           existing.OverlayURL,
		noOverlay:            existing.NoOverlay,
		noWorktreeDelegation: existing.NoWorktreeDelegation,
		configSourceURL:      a.ConfigSourceURL,
		disclosedNotices:     wsDisclosedNotices,
		progress:             progress,
		withholdTrust:        true,
		keepGoing:            true,
		onlyRepos:            map[string]bool{repo: true},
		cloneTargets:         cloneTargets,
		writes:               writes,
		niwaPath:             hookNiwa,
		reviewEnv:            existing.isReviewInstance(),
	})
	if err == nil {
		// The steps after the clone can finish without an error though ctx
		// was cancelled. Such a run fails here, before its clone is
		// recorded, and what niwa wrote is taken back below.
		err = ctx.Err()
	}
	if err != nil {
		// A step after the clone failed, or the run stopped before it: what
		// niwa wrote is taken back, the retried directory goes when the run
		// made it, and the state file, which the run hadn't saved, still
		// records the repository not cloned. The failure itself comes first
		// in the error, unchanged.
		kept, rerr := restoreFailedRetry(snap, writes, cloneTargets)
		if rerr != nil {
			err = fmt.Errorf("%w; %v", err, rerr)
		}
		if len(kept) > 0 {
			err = fmt.Errorf("%w; left as they are, because something other than niwa may have changed them during the retry: %s", err, listKeptPaths(kept))
		}
		return CreateOutcome{}, err
	}
	if progress != nil {
		progress.StepFinished(StepContent, true)
		progress.StepStarted(StepState)
	}

	repos := make(map[string]RepoState, len(existing.Repos)+1)
	for name, rs := range existing.Repos {
		repos[name] = rs
	}
	for name, rs := range result.repoStates {
		repos[name] = rs
	}

	var repoDir string
	for _, cr := range result.classified {
		if cr.Repo.Name == repo {
			repoDir = filepath.Join(instanceRoot, cr.Group, cr.Repo.Name)
		}
	}
	result.managedFiles = append(result.managedFiles, carriedManagedFiles(existing, result, repoDir)...)
	a.cleanRemovedFiles(instanceRoot, existing, result)

	overlayURL, overlayCommit := existing.OverlayURL, existing.OverlayCommit
	if result.overlayURL != "" {
		overlayURL, overlayCommit = result.overlayURL, result.overlayCommit
	}
	trust := carriedClaudeTrust(existing)

	state := &InstanceState{
		SchemaVersion:        SchemaVersion,
		ConfigName:           &configName,
		InstanceName:         existing.InstanceName,
		InstanceNumber:       existing.InstanceNumber,
		Root:                 instanceRoot,
		Created:              existing.Created,
		LastApplied:          now,
		SkipGlobal:           existing.SkipGlobal,
		NoOverlay:            existing.NoOverlay,
		NoWorktreeDelegation: existing.NoWorktreeDelegation,
		ReviewInstance:       existing.ReviewInstance,
		OverlayURL:           overlayURL,
		OverlayCommit:        overlayCommit,
		ManagedFiles:         result.managedFiles,
		Repos:                repos,
		Shadows:              result.shadows,
		AuthSources:          result.authSources,
		TrustKeys:            existing.TrustKeys,
		ClaudeTrust:          trust.root,
		ClaudeTrustRepos:     trust.repos,
		LeaveUserConfig:      result.leaveUserConfig,
		ClaudePermissions:    result.claudePermissions,
		ApprovedMCPServers:   result.approvedMCPServers,
		DefaultWorktreeRepo:  result.worktreeDefault,
	}
	if err := a.saveInstanceState(instanceRoot, state); err != nil {
		return CreateOutcome{}, fmt.Errorf("saving instance state: %w", err)
	}
	if progress != nil {
		progress.StepFinished(StepState, true)
	}

	a.logSetupIncomplete(result.setupIncomplete)
	for _, w := range result.warnings {
		a.Reporter.DeferWarn("%s", w)
	}
	a.Reporter.FlushDeferred()

	outcome := CreateOutcome{InstanceRoot: instanceRoot, Failed: result.failed}
	// As in Apply: the record reaches the state file first, then the failure
	// reaches the caller.
	return outcome, result.procedureErr
}

// carriedManagedFiles returns the previous state's managed files that this
// run didn't write and that don't lie in repoDir, the retried repository's
// directory. A retry runs no per-repository step for the other repositories
// or their worktrees, so their files are missing from the run's result;
// carrying them, and any instance-level file the run didn't rewrite, keeps
// cleanRemovedFiles from deleting them.
func carriedManagedFiles(existing *InstanceState, result *pipelineResult, repoDir string) []ManagedFile {
	written := make(map[string]bool, len(result.managedFiles))
	for _, mf := range result.managedFiles {
		written[filepath.Clean(mf.Path)] = true
	}
	var carried []ManagedFile
	for _, mf := range existing.ManagedFiles {
		if written[filepath.Clean(mf.Path)] {
			continue
		}
		if repoDir != "" && pathUnder(repoDir, mf.Path) {
			continue
		}
		carried = append(carried, mf)
	}
	return carried
}
