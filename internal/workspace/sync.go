package workspace

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/childproc"
)

// RepoSyncStatus captures the state of a repo for sync decisions.
type RepoSyncStatus struct {
	Clean         bool   // working tree is clean (no staged/unstaged changes)
	CurrentBranch string // current branch name (or "HEAD" if detached)
	OnDefault     bool   // current branch matches the configured default
	Behind        int    // commits behind remote
	Ahead         int    // commits ahead of remote
	NoTracking    bool   // no upstream tracking branch configured
}

// SyncResult describes what happened during a sync attempt.
type SyncResult struct {
	Action  string // "pulled", "skipped", "up-to-date", "fetch-failed"
	Reason  string // empty for pulled/up-to-date, explanation for skipped
	Commits int    // number of new commits pulled (0 if skipped)
	// Dropped are the stale remote-tracking refs that stopped the fetch and
	// were deleted. Blocked, set only with "fetch-failed", are the unreadable
	// refs left in the clone that stop every later fetch too. One that a later
	// apply may settle by itself is named in Reason instead.
	Dropped, Blocked []unreadableRef
	// MoveTo is what the Blocked branches and detached HEADs can be moved to
	// (moveTarget). Empty when there are none, or nothing was found.
	MoveTo string
}

// InspectRepo gathers the sync-relevant state of a git repository.
func InspectRepo(ctx context.Context, repoDir, defaultBranch string) (RepoSyncStatus, error) {
	var status RepoSyncStatus

	// Check if working tree is clean.
	out, err := childproc.Command(context.WithoutCancel(ctx), "git", "-C", repoDir, "status", "--porcelain").Output()
	if err != nil {
		return status, fmt.Errorf("checking repo status: %w", err)
	}
	status.Clean = strings.TrimSpace(string(out)) == ""

	// Get current branch name.
	out, err = childproc.Command(context.WithoutCancel(ctx), "git", "-C", repoDir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return status, fmt.Errorf("getting current branch: %w", err)
	}
	status.CurrentBranch = strings.TrimSpace(string(out))
	status.OnDefault = status.CurrentBranch == defaultBranch

	// Get ahead/behind counts relative to upstream.
	out, err = childproc.Command(context.WithoutCancel(ctx), "git", "-C", repoDir, "rev-list", "--count", "--left-right", "@{u}...HEAD").Output()
	if err != nil {
		// No upstream tracking branch.
		status.NoTracking = true
		return status, nil
	}

	parts := strings.Fields(strings.TrimSpace(string(out)))
	if len(parts) == 2 {
		status.Behind, _ = strconv.Atoi(parts[0])
		status.Ahead, _ = strconv.Atoi(parts[1])
	}

	return status, nil
}

// FetchRepo runs git fetch origin for the given repository directory.
// r receives all git output; pass a non-nil *Reporter.
func FetchRepo(ctx context.Context, repoDir string, r *Reporter) error {
	cmd := gitCommand(ctx, "-C", repoDir, "fetch", "origin")
	if err := runGit(ctx, childoutput.StepClone, r, cmd); err != nil {
		return fmt.Errorf("fetching %s: %w", repoDir, err)
	}
	return nil
}

// PullRepo performs a fast-forward-only pull on the given branch and returns
// the number of new commits that were pulled.
// r receives all git output; pass a non-nil *Reporter.
//
// Scope note: this is the WORKSPACE-REPO sync path used by `kind: clone`
// workspace repos (the user's actual code). Config-dir and overlay sync
// went to the snapshot model in the workspace-config-sources redesign;
// don't conflate the two.
func PullRepo(ctx context.Context, repoDir, branch string, r *Reporter) (int, error) {
	// Record current HEAD before pull.
	out, err := childproc.Command(context.WithoutCancel(ctx), "git", "-C", repoDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return 0, fmt.Errorf("getting HEAD before pull: %w", err)
	}
	oldCommit := strings.TrimSpace(string(out))

	// Pull with fast-forward only.
	cmd := gitCommand(ctx, "-C", repoDir, "pull", "--ff-only", "origin", branch)
	if err := runGit(ctx, childoutput.StepClone, r, cmd); err != nil {
		return 0, fmt.Errorf("pulling %s: %w", branch, err)
	}

	// Count new commits.
	out, err = childproc.Command(context.WithoutCancel(ctx), "git", "-C", repoDir, "rev-list", "--count", oldCommit+"..HEAD").Output()
	if err != nil {
		return 0, fmt.Errorf("counting new commits: %w", err)
	}
	count, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return count, nil
}

// SyncRepo fetches, inspects, and optionally pulls a repository. It returns a
// SyncResult describing what action was taken.
// r receives all git output; pass a non-nil *Reporter.
//
// When the fetch fails it drops the remote-tracking refs that gone, with the
// remote, proves stale, and fetches once more (clearStaleRefs). Every result
// after that carries the refs it dropped. A nil gone drops none.
func SyncRepo(ctx context.Context, repoDir, defaultBranch string, gone goneFromMirror, r *Reporter) (SyncResult, error) {
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	err := FetchRepo(ctx, repoDir, r)
	if err == nil {
		return syncFetched(ctx, repoDir, defaultBranch, r)
	}
	dropped, left, cleared := clearStaleRefs(ctx, repoDir, gone)
	if cleared {
		if err = FetchRepo(ctx, repoDir, r); err == nil {
			res, serr := syncFetched(ctx, repoDir, defaultBranch, r)
			res.Dropped = dropped
			return res, serr
		}
	}
	res := SyncResult{Action: "fetch-failed", Reason: err.Error(), Dropped: dropped}
	for _, ref := range left {
		if ref.Retry {
			res.Reason += "; " + undecidedRefNote(ref)
		} else {
			res.Blocked = append(res.Blocked, ref)
		}
	}
	if slices.ContainsFunc(res.Blocked, unreadableRef.moved) {
		res.MoveTo = moveTarget(ctx, repoDir, defaultBranch)
	}
	return res, nil
}

// syncFetched is the rest of a sync once the fetch is done: inspect the clone
// and pull when it's clean and behind on its default branch.
func syncFetched(ctx context.Context, repoDir, defaultBranch string, r *Reporter) (SyncResult, error) {
	status, err := InspectRepo(ctx, repoDir, defaultBranch)
	if err != nil {
		return SyncResult{}, err
	}

	if !status.Clean {
		return SyncResult{Action: "skipped", Reason: "dirty working tree"}, nil
	}

	if !status.OnDefault {
		return SyncResult{
			Action: "skipped",
			Reason: fmt.Sprintf("on branch %s, not %s", status.CurrentBranch, defaultBranch),
		}, nil
	}

	if status.NoTracking {
		return SyncResult{Action: "skipped", Reason: "no upstream tracking branch"}, nil
	}

	if status.Ahead > 0 && status.Behind > 0 {
		return SyncResult{Action: "skipped", Reason: "diverged from remote"}, nil
	}

	if status.Ahead > 0 {
		return SyncResult{Action: "skipped", Reason: "ahead of remote"}, nil
	}

	if status.Behind == 0 {
		return SyncResult{Action: "up-to-date"}, nil
	}

	commits, err := PullRepo(ctx, repoDir, defaultBranch, r)
	if err != nil {
		return SyncResult{}, err
	}

	return SyncResult{Action: "pulled", Commits: commits}, nil
}
