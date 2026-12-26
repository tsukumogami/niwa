package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// GithubForge answers the destroy scan's pull request lookups from the GitHub
// API. The token is resolved on the first lookup, so a destroy whose repos
// never need the forge doesn't run `gh auth token`.
type GithubForge struct {
	once   sync.Once
	token  func() string
	client *github.APIClient

	// commits are the questions about commits this forge asked, each once,
	// and at most VerdictRequestLimit of them.
	commitBudget AskBudget
	commits      answerStore[commitKey, []workspace.CommitPull]
}

// NewDestroyForge returns the forge the destroy scan uses, which takes its
// token from token on the first lookup. Destroy passes the scan's removal
// environment's GitHubToken, so gh starts only from the filtered PATH.
func NewDestroyForge(token func() string) workspace.Forge {
	return &GithubForge{token: token, commitBudget: AskBudget{Limit: VerdictRequestLimit}}
}

// api returns the forge's client, made on the first call.
func (f *GithubForge) Api() *github.APIClient {
	f.once.Do(func() {
		f.client = RemovalGitHubClient(f.token())
	})
	return f.client
}

// RemovalAPIURL is the API base the removal path's pull-request checks ask
// instead of GitHub's own, or "". A variable so the cli unit tests, built
// without the functional tag, can point the checks at a fake.
var RemovalAPIURL = testhook.RemovalGitHubAPIURL

// RemovalGitHubClient is the GitHub client a removal's pull-request check
// asks: GitHub's own API, never the host NIWA_GITHUB_API_URL names, outside
// niwa's test build (testhook.RemovalGitHubAPIURL). A merged pull request
// lets a branch be deleted, so the answer can't come from a server the
// process running the destroy was pointed at.
func RemovalGitHubClient(token string) *github.APIClient {
	c := github.NewAPIClient(token)
	c.BaseURL = github.DefaultAPIURL
	if u := RemovalAPIURL(); u != "" {
		c.BaseURL = u
	}
	hc := *c.HTTPClient
	hc.Transport = plainEnds{base: hc.Transport}
	c.HTTPClient = &hc
	return c
}

// plainEnds gives a request its context ended the context's own error. Go's
// transport gives some of them the context's cause instead, which under a
// removal.TimeLimit is the limit's words: a caller asking for
// context.DeadlineExceeded wouldn't find it, and an answer units share would
// tell one of them about another's limit.
type plainEnds struct{ base http.RoundTripper }

func (t plainEnds) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, plainEnd(req.Context(), err)
	}
	resp.Body = plainEndsBody{resp.Body, req.Context()}
	return resp, nil
}

// plainEndsBody is plainEnds for an answer that breaks off part way.
type plainEndsBody struct {
	io.ReadCloser
	ctx context.Context
}

func (b plainEndsBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	return n, plainEnd(b.ctx, err)
}

func plainEnd(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil && errors.Is(err, context.Cause(ctx)) {
		return ctx.Err()
	}
	return err
}

func (f *GithubForge) HeadPR(ctx context.Context, owner, repo, branch string) (workspace.HeadPR, error) {
	return headPR(ctx, f.Api(), owner, repo, branch)
}

// CommitPulls asks GitHub which pull requests name a commit. Branches at one
// commit share the answer, and a refusal that covers every question ends the
// asking for this forge. Nothing else tells a person why it ended, so the error
// does.
func (f *GithubForge) CommitPulls(ctx context.Context, owner, repo, sha string) ([]workspace.CommitPull, error) {
	pulls, err := f.commits.get(ctx, commitKey{newRepoKey(owner, repo), sha}, func() ([]workspace.CommitPull, error) {
		if err := f.commitBudget.take(); err != nil {
			return nil, err
		}
		pulls, err := commitPulls(ctx, f.Api(), owner, repo, sha)
		return pulls, f.commitBudget.Settle(err)
	})
	if errors.Is(err, workspace.ErrForgeStopped) {
		err = fmt.Errorf("%w: %s", workspace.ErrForgeStopped, LookupStopText(f.commitBudget.Stopped(), f.commitBudget.Limit))
	}
	return pulls, err
}

// commitPulls is the client's answer about sha as the scan reads it. Without a
// sign-in nothing is asked: an answer lets a branch be removed, and GitHub
// answers a stranger about fewer repositories and fewer times an hour.
func commitPulls(ctx context.Context, api *github.APIClient, owner, repo, sha string) ([]workspace.CommitPull, error) {
	if api.Token == "" {
		return nil, errors.New("niwa has no GitHub sign-in")
	}
	pulls, err := api.ListPullsByCommit(ctx, owner, repo, sha)
	if err != nil {
		return nil, err
	}
	out := make([]workspace.CommitPull, 0, len(pulls))
	for _, p := range pulls {
		out = append(out, workspace.CommitPull(p))
	}
	return out, nil
}

// headPRReads is the two reads headPR asks a branch's pull requests with.
type headPRReads interface {
	RepoForkInfo(ctx context.Context, owner, repo string) (fork bool, parent string, err error)
	ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error)
}

// headPR looks up the pull requests owner/repo's branch has had.
func headPR(ctx context.Context, reads headPRReads, owner, repo, branch string) (workspace.HeadPR, error) {
	// A branch in a fork is proposed to the parent repository, so its pull
	// requests live there, and asking the fork finds none. "No PR" would then
	// read as "nothing will delete this branch", which is exactly the wrong
	// answer when the parent merged the PR and the branch is due for deletion.
	// So a fork's branch is looked up in the parent, by the fork owner's head.
	fork, parent, err := reads.RepoForkInfo(ctx, owner, repo)
	if err != nil {
		return workspace.HeadPR{}, err
	}
	if !fork {
		pulls, err := reads.ListPullsByHead(ctx, owner, repo, owner, branch)
		if err != nil {
			return workspace.HeadPR{}, err
		}
		return ClassifyHeadPulls(pulls), nil
	}
	parentOwner, parentRepo, ok := strings.Cut(parent, "/")
	if !ok || parentOwner == "" || parentRepo == "" {
		return workspace.HeadPR{}, fmt.Errorf("%s/%s is a fork, but GitHub named no parent repository to look for its pull requests in", owner, repo)
	}
	pulls, err := reads.ListPullsByHead(ctx, parentOwner, parentRepo, owner, branch)
	if err != nil {
		return workspace.HeadPR{}, fmt.Errorf("%s/%s is a fork of %s, and looking for its pull requests there failed: %w", owner, repo, parent, err)
	}
	pr := ClassifyHeadPulls(pulls)
	if pr.State == workspace.HeadPRNone {
		// No pull request in the parent has this branch as its head. For a
		// fork that is no answer: the branch may never have been proposed.
		// An error reads as could-not-check, never as a pass.
		return workspace.HeadPR{}, fmt.Errorf("%s/%s is a fork of %s, and %s has no pull request from %s:%s, so whether these commits were proposed couldn't be checked", owner, repo, parent, parent, owner, branch)
	}
	pr.Fork = true
	if pr.State == workspace.HeadPROpen {
		for _, p := range pulls {
			if p.State == "open" {
				pr.Open = append(pr.Open, workspace.OpenPull{Number: p.Number, HeadSHA: p.HeadSHA})
			}
		}
	}
	return pr, nil
}

// ClassifyHeadPulls reduces the PRs a head branch has had to one state. An
// open PR wins, since it keeps the branch alive whatever happened before;
// otherwise a merged PR means the branch is due for deletion; otherwise only
// closed-unmerged PRs are left, and nothing keeps the branch.
func ClassifyHeadPulls(pulls []github.PullByHead) workspace.HeadPR {
	var merged, closed *github.PullByHead
	for i := range pulls {
		p := &pulls[i]
		switch {
		case p.State == "open":
			return workspace.HeadPR{State: workspace.HeadPROpen, Number: p.Number}
		case p.MergedAt != "":
			if merged == nil || p.Number > merged.Number {
				merged = p
			}
		default:
			if closed == nil || p.Number > closed.Number {
				closed = p
			}
		}
	}
	switch {
	case merged != nil:
		return workspace.HeadPR{State: workspace.HeadPRMerged, Number: merged.Number}
	case closed != nil:
		return workspace.HeadPR{State: workspace.HeadPRClosed, Number: closed.Number}
	default:
		return workspace.HeadPR{State: workspace.HeadPRNone}
	}
}
