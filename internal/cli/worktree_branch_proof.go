package cli

import (
	"context"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
)

// branchProofForge is what the worktree branch proof asks GitHub: the pull
// requests a head branch has had, and the release check's reads.
type branchProofForge interface {
	release.Forge
	ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error)
}

// worktreeProofForge is the forge the worktree branch proof asks. A variable
// so tests can hand it a fake.
var worktreeProofForge = func(token func() string) branchProofForge { return nil }

// worktreeBranchProver proves, for `niwa worktree destroy`, that deleting a
// session branch loses nothing.
type worktreeBranchProver struct {
	instanceRoot string
	recorded     string
	cloneURL     string
	releases     release.Set
	token        func() string
	forge        branchProofForge
}

func (p *worktreeBranchProver) RecordedDefaultBranch() string { return p.recorded }

func (p *worktreeBranchProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	return false, ""
}
