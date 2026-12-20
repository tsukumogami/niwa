package github

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// PullState is what ReadPullHead found for one pull request.
type PullState struct {
	// Closed is a pull request that is merged or closed.
	Closed bool
	// SHA is the open pull request's head commit, empty when Closed.
	SHA string
}

// ReadPullHead reads whether owner/repo#number is still open and, when it is,
// its head commit, in one request under the bounds of a checks read: the
// client's ChecksTimeout, the rate-limit report to OnRateLimit, and
// BeforeChecksRequest, which may refuse the request with ChecksBudgetSpent.
// An error is a *ChecksError. GetPullHead is the unbounded read niwa watch
// makes; the wake pass, which shares its requests among every session, uses
// this one.
func (c *APIClient) ReadPullHead(ctx context.Context, owner, repo string, number int) (PullState, error) {
	if !ValidAccountName(owner) || !ValidAccountName(repo) || number <= 0 {
		return PullState{}, &ChecksError{Kind: ChecksUnreadable}
	}
	var pull struct {
		State string `json:"state"`
		Head  struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", strings.TrimRight(c.BaseURL, "/"), url.PathEscape(owner), url.PathEscape(repo), number)
	if err := c.checksJSON(ctx, u, &pull); err != nil {
		return PullState{}, err
	}
	switch {
	case pull.State == "closed":
		return PullState{Closed: true}, nil
	case pull.State != "open" || !isCommitID(pull.Head.SHA):
		return PullState{}, &ChecksError{Kind: ChecksUnreadable}
	}
	return PullState{SHA: pull.Head.SHA}, nil
}
