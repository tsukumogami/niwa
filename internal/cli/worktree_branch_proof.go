package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/remoteurl"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// branchProofForge is what the worktree branch proof asks GitHub: the pull
// requests a head branch has had, and the release check's reads.
type branchProofForge interface {
	release.Forge
	ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error)
}

// worktreeProofForge is the forge the worktree branch proof asks. A variable
// so tests can hand it a fake; the real one is the GitHub API.
var worktreeProofForge = func(token func() string) branchProofForge {
	return &githubReleaseForge{token: token}
}

// ListPullsByHead lists the pull requests in repoOwner/repo whose head is
// headOwner's branch.
func (f *githubReleaseForge) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error) {
	pulls, err := f.api().ListPullsByHead(ctx, repoOwner, repo, headOwner, branch)
	return pulls, releaseForgeErr(err)
}

// worktreeBranchProver proves, for `niwa worktree destroy`, that deleting a
// session branch loses nothing, when no local ref shows it: a release
// recorded for the branch at its tip, or exactly one pull request in the
// clone's repository on github.com, from that repository's own branch,
// merged into the default branch with the tip in its last head. It only
// reads; it writes no release and touches no remote branch.
type worktreeBranchProver struct {
	instanceRoot string
	// recorded is the repository's default branch as the workspace
	// configuration names it, or "".
	recorded string
	// cloneURL is the repository's URL as the workspace configuration
	// names it, never the clone's own remote, which the instance's agent
	// can rewrite.
	cloneURL string
	releases release.Set
	token    func() string
	forge    branchProofForge

	// root and created place the removal record a release's proof writes.
	root    string
	created time.Time
	// record names the removal record ProveBranch wrote, and released the
	// release it names, when a release proved the branch.
	record   string
	released []release.Release
}

// takeBack drops the removal record ProveBranch wrote, for a branch that
// was kept after all.
func (p *worktreeBranchProver) takeBack(w io.Writer) {
	takeBackRemovalRecord(w, p.root, p.record)
	p.record, p.released = "", nil
}

// newWorktreeBranchProver builds the prover for repo's session branch in the
// instance at instanceRoot, from the workspace configuration and the
// instance's releases. A configuration or release store that can't be read
// gives a prover that proves less, never more. The returned func releases
// what it holds.
func newWorktreeBranchProver(ctx context.Context, instanceRoot, repo string) (*worktreeBranchProver, func()) {
	p := &worktreeBranchProver{instanceRoot: instanceRoot}
	root, ok := verdictWorkspaceRoot(instanceRoot)
	if !ok {
		return p, func() {}
	}
	cfg, err := loadWorkspaceConfig(root)
	if err != nil {
		cfg = nil
	}
	if cfg != nil {
		p.recorded = workspace.RepoCloneBranch(cfg, repo)
		if p.recorded == "" {
			p.recorded = cfg.Workspace.DefaultBranch
		}
	}
	p.cloneURL, _ = cloneURLsFromConfig(cfg)(repo)
	home := userHomeDir()
	p.root = root
	if created, err := removal.InstanceCreated(instanceRoot); err == nil {
		p.created = created
		p.releases = release.Load(home, root, filepath.Base(instanceRoot), created)
	}
	env := newRemovalEnv(root, home, os.Getenv("PATH"))
	p.token = func() string { return env.GitHubToken(ctx) }
	p.forge = worktreeProofForge(p.token)
	return p, env.Close
}

func (p *worktreeBranchProver) RecordedDefaultBranch() string { return p.recorded }

// ProveBranch reports whether branch, at tip, may be deleted and, when it
// may not, the warning that says why and names the release command.
func (p *worktreeBranchProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	repo := filepath.Base(repoPath)
	if rel, err := filepath.Rel(p.instanceRoot, repoPath); err == nil {
		repo = filepath.ToSlash(rel)
	}
	pr := "<number>"
	keep := func(why string) (bool, string) {
		return false, fmt.Sprintf("branch %s was not deleted: %s. If a merged pull request holds its commits, run `niwa release add %s --repo %s --branch %s --pr %s` from a person's shell outside the workspace's instances, such as the workspace root; a later removal of the instance then lets the branch go",
			branch, why, filepath.Base(p.instanceRoot), repo, branch, pr)
	}

	// A release recorded for the branch at this commit is enough on its
	// own. As every removal a release lets an item go in, the removal
	// record is written before anything is deleted; one that can't be
	// written keeps the branch.
	item := release.Item{Repo: repo, Kind: release.KindBranch, Name: branch}
	if rel, ok := p.releases.Applies(repo, item, tip); ok {
		name, err := writeRemovalRecord(p.root, release.Removal{
			Instance:      filepath.Base(p.instanceRoot),
			Created:       p.created,
			WorkspaceRoot: p.root,
			RemovedAt:     time.Now(),
			Released:      []release.Release{rel},
		}, p.instanceRoot)
		if err != nil {
			return false, fmt.Sprintf("branch %s was not deleted: %s: the removal record of its release couldn't be written: %s", branch, removalRecordUnwritten, proofLine(err.Error()))
		}
		p.record, p.released = name, []release.Release{rel}
		return true, ""
	}

	var owner, name string
	if u, err := remoteurl.Parse(p.cloneURL, false); err == nil {
		owner, name, _ = u.OwnerRepo()
	}
	if owner == "" || name == "" {
		return keep("the repository's URL in the workspace configuration isn't on github.com, so no pull request can be checked")
	}
	token := ""
	if p.token != nil {
		token = p.token()
	}
	if token == "" || p.forge == nil {
		return keep("there's no GitHub login to check its pull request with")
	}

	listCtx, cancel := context.WithTimeout(ctx, release.CallTimeout)
	pulls, err := p.forge.ListPullsByHead(listCtx, owner, name, owner, branch)
	cancel()
	if err != nil {
		return keep(fmt.Sprintf("looking up its pull requests in %s/%s failed: %s", owner, name, proofLine(err.Error())))
	}
	switch {
	case len(pulls) == 0:
		return keep(fmt.Sprintf("no pull request in %s/%s has %s:%s as its head", owner, name, owner, branch))
	case len(pulls) > 1:
		return keep(fmt.Sprintf("%d pull requests in %s/%s have %s:%s as their head, so none is taken as its proof", len(pulls), owner, name, owner, branch))
	}
	pull := pulls[0]
	pr = strconv.Itoa(pull.Number)
	switch {
	case pull.State == "open":
		return keep(fmt.Sprintf("pull request #%d is open", pull.Number))
	case pull.MergedAt == "":
		return keep(fmt.Sprintf("pull request #%d was closed without merging", pull.Number))
	}
	v, err := release.Verify(ctx, p.forge, p.cloneURL, pr, tip)
	if err != nil {
		return keep(fmt.Sprintf("pull request #%d can't be checked: %s", pull.Number, proofLine(err.Error())))
	}
	if !v.Passed() {
		return keep(v.Detail)
	}
	return true, ""
}

// proofLine is s up to its first line break.
func proofLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}
