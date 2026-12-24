package cli

import (
	"context"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// sweepRequestLimit is how many requests one sweep of the session
// worktrees sends. It is lower than a verdict-only run's because the sweep
// runs unasked, in front of a dispatch among others: 60 proves about
// twelve merged branches, at up to five requests each when a branch's
// pull requests fit on one page. A variable only so that a test can lower it.
var sweepRequestLimit = 60

// budgetedProofForge is the worktree branch proof's forge under a budget,
// which only the sweep puts around it. It stores nothing, since a proof is
// the last look before a branch is deleted.
type budgetedProofForge struct {
	branchProofForge
	budget *removalpass.AskBudget
}

// underBudget is forge under budget. GitHub's own counts its requests as they
// go out.
func underBudget(forge branchProofForge, budget *removalpass.AskBudget) branchProofForge {
	if gh, ok := forge.(*githubReleaseForge); ok {
		forge = &githubReleaseForge{token: gh.token, removal: true, budget: budget}
	}
	return budgetedProofForge{branchProofForge: forge, budget: budget}
}

func budgeted[T any](b *removalpass.AskBudget, call func() (T, error)) (T, error) {
	if !b.Open() {
		var none T
		return none, workspace.ErrForgeStopped
	}
	v, err := call()
	return v, b.Settle(err)
}

func (f budgetedProofForge) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error) {
	return budgeted(f.budget, func() ([]github.PullByHead, error) {
		return f.branchProofForge.ListPullsByHead(ctx, repoOwner, repo, headOwner, branch)
	})
}

func (f budgetedProofForge) Repo(ctx context.Context, owner, repo string) (release.RepoInfo, error) {
	return budgeted(f.budget, func() (release.RepoInfo, error) { return f.branchProofForge.Repo(ctx, owner, repo) })
}

func (f budgetedProofForge) Pull(ctx context.Context, owner, repo string, n int) (release.PullInfo, error) {
	return budgeted(f.budget, func() (release.PullInfo, error) { return f.branchProofForge.Pull(ctx, owner, repo, n) })
}

func (f budgetedProofForge) Compare(ctx context.Context, owner, repo, base, head string) (string, error) {
	return budgeted(f.budget, func() (string, error) { return f.branchProofForge.Compare(ctx, owner, repo, base, head) })
}
