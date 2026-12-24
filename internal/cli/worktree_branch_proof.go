package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/remoteurl"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// branchProofForge is what the worktree branch proof asks GitHub: the pull
// requests a head branch has had, and the release check's reads.
type branchProofForge interface {
	release.Forge
	ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error)
}

// worktreeProofForge is the forge the worktree branch proof asks. A variable
// so tests can hand it a fake; the real one is GitHub's own API, whatever
// NIWA_GITHUB_API_URL says outside niwa's test build.
var worktreeProofForge = func(token func() string) branchProofForge {
	return &githubReleaseForge{token: token, removal: true}
}

// ListPullsByHead lists the pull requests in repoOwner/repo whose head is
// headOwner's branch.
func (f *githubReleaseForge) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error) {
	api, err := f.api()
	if err != nil {
		return nil, err
	}
	pulls, err := api.ListPullsByHead(ctx, repoOwner, repo, headOwner, branch)
	return pulls, releaseForgeErr(err)
}

// branchLiveDefault reads a repository's default branch and its live tip
// from url through env. A variable so tests can see every URL the proof
// reads; the cli tests' TestMain refuses any that isn't a local file URL.
var branchLiveDefault = func(ctx context.Context, env *removal.Env, url, recorded string) (string, string, error) {
	return env.LiveDefault(ctx, url, recorded)
}

// worktreeBranchProver proves, for every unforced destroy of a session
// worktree (`niwa worktree destroy`, the hook teardown, the failed-create
// rollback and the reap sweep), that deleting a session branch loses
// nothing: the default branch's live tip on the repository's URL holds the
// branch's tip (LiveDefault), a release is recorded for the branch at its
// tip, or exactly one pull request in the clone's repository on github.com,
// from that repository's own branch, was merged into the default branch with
// the tip in its last head. It only reads; it writes no release, fetches
// nothing and touches no remote branch.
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
	env      *removal.Env
	token    func() string
	forge    branchProofForge

	// mu guards what follows and record and released below: a proof past
	// its deadline can still be running while the destroy reads them.
	mu sync.Mutex
	// liveAsked is whether LiveDefault read the URL, and liveFailure why
	// that read failed, scrubbed for a terminal line, or "".
	liveAsked   bool
	liveFailure string

	// root and created place the removal record a release's proof writes.
	root    string
	created time.Time
	// record names the removal record ProveBranch wrote, and released the
	// release it names, when a release proved the branch.
	record   string
	released []release.Release
	// keptWarning is the last warning ProveBranch kept the branch with, and
	// keptWords and keptPR the release command it names: the instance, the
	// repository and the branch, and the pull request's number or
	// "NUMBER". keptHint prints the command after the warning.
	keptWarning string
	keptWords   []string
	keptPR      string
}

// keptHint is the release command to print after warning, when ProveBranch
// kept the branch with that warning, or "". A warning the destroy wrote
// itself, such as the proof running out of time, names no command, even if
// a late proof recorded one.
func (p *worktreeBranchProver) keptHint(warning string) string {
	if p == nil || warning == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if warning != p.keptWarning || len(p.keptWords) != 3 {
		return ""
	}
	// The command ends the line with nothing around it (backticks copied
	// with it would make a command substitution), and -- comes before the
	// instance, so an instance named -x is an operand.
	format := "niwa release add --repo %s --branch %s --pr " + strings.ReplaceAll(p.keptPR, "%", "%%") + " -- %s"
	return pasteHint("; to release it: ", p.keptWords[2], format, p.keptWords[1], p.keptWords[2], p.keptWords[0])
}

// takeBack drops the removal record ProveBranch wrote, for a branch that
// was kept after all. A branch that isn't there any more keeps its record.
func (p *worktreeBranchProver) takeBack(w io.Writer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !branchesStillThere(p.instanceRoot, p.released) {
		return
	}
	takeBackRemovalRecord(w, p.root, p.record)
	p.record, p.released = "", nil
}

// releasedNow is the releases a proof let the branch go on, read under the
// lock.
func (p *worktreeBranchProver) releasedNow() []release.Release {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.released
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
	cfg, err := sessionlist.LoadWorkspaceConfig(root)
	if err != nil {
		cfg = nil
	}
	if cfg != nil {
		p.recorded = workspace.RepoCloneBranch(cfg, repo)
		if p.recorded == "" {
			p.recorded = cfg.Workspace.DefaultBranch
		}
	}
	p.cloneURL, _ = removalpass.CloneURLsFromConfig(cfg)(repo)
	home := enginebase.HomeDir()
	p.root = root
	if created, err := removal.InstanceCreated(instanceRoot); err == nil {
		p.created = created
		p.releases = release.Load(home, root, filepath.Base(instanceRoot), created)
	}
	env := removalpass.NewRemovalEnv(root, home, os.Getenv("PATH"))
	p.env = env
	p.token = func() string { return env.GitHubToken(ctx) }
	p.forge = worktreeProofForge(p.token)
	return p, env.Close
}

// LiveDefault reads the default branch (the recorded one, else the one the
// URL's HEAD names) and its tip from the repository's URL in the workspace
// configuration, through the removal environment: in no repository, so the
// clone's remotes and insteadOf never apply, with the person's global and
// system git configuration set aside, no prompt, and only the person's own
// credential helpers. A failure is remembered for ProveBranch's warning.
func (p *worktreeBranchProver) LiveDefault(ctx context.Context, repoPath string) (string, string, string) {
	if p.env == nil || p.cloneURL == "" {
		return "", "", ""
	}
	name, tip, err := branchLiveDefault(ctx, p.env, p.cloneURL, p.recorded)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.liveAsked = true
	if err != nil {
		p.liveFailure = removal.ScrubEvidence(proofLine(err.Error()), 300)
		return "", "", p.liveFailure
	}
	return name, tip, ""
}

// liveRead reports whether LiveDefault read the URL and, when that read
// failed, why, with the URL itself taken out so failures of the same kind on
// different repositories read the same.
func (p *worktreeBranchProver) liveRead() (asked bool, failure string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.liveAsked || p.liveFailure == "" {
		return p.liveAsked, ""
	}
	failure = p.liveFailure
	if u := removal.ScrubEvidence(p.cloneURL, 300); u != "" {
		failure = strings.ReplaceAll(failure, u, "<url>")
	}
	return true, failure
}

// ProveBranch reports whether branch, at tip, may be deleted and, when it
// may not, the warning that says why and names the release command.
func (p *worktreeBranchProver) ProveBranch(ctx context.Context, repoPath, branch, tip string) (bool, string) {
	repo := filepath.Base(repoPath)
	if rel, err := filepath.Rel(p.instanceRoot, repoPath); err == nil {
		repo = filepath.ToSlash(rel)
	}
	// A plain word: <number> pasted into a shell is two redirects. Pasted
	// unchanged, --pr NUMBER is refused as no pull request.
	pr := "NUMBER"
	// keep is the warning a kept branch gets. The release command it asks for
	// isn't in it: keptHint prints that after the warning, from the words
	// recorded here, so cleaning the warning never changes the command.
	keep := func(why string) (bool, string) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.liveFailure != "" {
			why += "; the default branch couldn't be read from the repository's URL: " + p.liveFailure
		}
		warning := fmt.Sprintf("branch %s was not deleted: %s. If a merged pull request holds its commits, release the branch from a person's shell outside the workspace's instances, such as the workspace root; a later removal of the instance then lets the branch go",
			branch, why)
		p.keptWarning, p.keptWords, p.keptPR = warning, []string{filepath.Base(p.instanceRoot), repo, branch}, pr
		return false, warning
	}

	// A release recorded for the branch at this commit is enough on its
	// own. As every removal a release lets an item go in, the removal
	// record is written before anything is deleted; one that can't be
	// written keeps the branch. A proof whose deadline has passed writes
	// none: the destroy has already kept the branch. The check and the
	// write hold the lock, and the destroy's deadline ends ctx before it
	// returns, so a record is either written before that, and taken back
	// with the kept branch, or not written at all.
	item := release.Item{Repo: repo, Kind: release.KindBranch, Name: branch}
	if rel, ok := p.releases.Applies(repo, item, tip); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		if ctx.Err() != nil {
			return false, fmt.Sprintf("branch %s was not deleted: the proof that its commits are merged ran out of time", branch)
		}
		name, err := removalpass.WriteRemovalRecord(p.root, release.Removal{
			Instance:      filepath.Base(p.instanceRoot),
			Created:       p.created,
			WorkspaceRoot: p.root,
			RemovedAt:     time.Now(),
			Released:      []release.Release{rel},
		}, p.instanceRoot)
		if err != nil {
			return false, fmt.Sprintf("branch %s was not deleted: %s: the removal record of its release couldn't be written: %s", branch, removalpass.RemovalRecordUnwritten, proofLine(err.Error()))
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

// printKeptBranch prints, when a destroy kept the session's branch, the line
// that says so and why. The branch and worktree path come from the session
// record and the reason can quote either, so all of it is scrubbed. hint,
// from branchHint, ends the line as it is: it is a command pasteCommand
// checked, or a note with the name escaped and scrubbed.
func printKeptBranch(w io.Writer, st worktree.SessionLifecycleState, warning, hint string) {
	if warning == "" {
		return
	}
	branch := st.EffectiveBranchName()
	reason := strings.TrimPrefix(warning, "branch "+branch+" was not deleted: ")
	fmt.Fprintf(w, "niwa: kept branch %s of worktree %s: %s%s\n",
		removal.ScrubEvidence(branch, 200), removal.ScrubEvidence(st.WorktreePath, 400), removal.ScrubEvidence(reason, 1200), hint)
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
