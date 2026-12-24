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
// than retrySnapshotLimit. When the pipeline fails, after the clone (a
// content, materializer or setup step) or before it, the snapshot is put
// back: each recorded file and link byte for byte with its mode, and each
// path the run made outside the repository directories removed. The retried
// repository's directory goes only when the run made it, a group directory
// the run made goes once it is empty, and the state file
// is left as it was, so it still records the repository not cloned.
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

	// The snapshot is taken before anything changes, so a run that fails
	// after its clone can put the instance back; one too large to take stops
	// the retry here.
	snap, err := takeRetrySnapshot(instanceRoot, retryRepoDirs(cfg, existing, instanceRoot))
	if err != nil {
		return CreateOutcome{}, fmt.Errorf("snapshotting the instance before the retry: %w", err)
	}
	cloneTargets := map[string]cloneTarget{}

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
		reviewEnv:            existing.isReviewInstance(),
	})
	if err != nil {
		// A step after the clone failed, or the run stopped before it: the
		// instance goes back to what the snapshot recorded, the retried
		// directory goes when the run made it, and the state file, which the
		// run hadn't saved, still records the repository not cloned.
		if rerr := restoreFailedRetry(snap, cloneTargets); rerr != nil {
			return CreateOutcome{}, fmt.Errorf("%w; %v", err, rerr)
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
	a.cleanRemovedFiles(existing, result)

	configName, err := EffectiveConfigName(wsRootState, cfg)
	if err != nil {
		return CreateOutcome{}, fmt.Errorf("resolving effective workspace name: %w", err)
	}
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
