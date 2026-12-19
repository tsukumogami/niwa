package github

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// ReadPullHead reads the head commit of owner/repo#number, whatever the pull
// request's state, in one request under the bounds of a checks read: the
// client's ChecksTimeout, the rate-limit report to OnRateLimit, and
// BeforeChecksRequest, which may refuse the request with ChecksBudgetSpent.
// An error is a *ChecksError. GetPullHead is the unbounded read niwa watch
// makes; the wake pass, which shares its requests among every session, uses
// this one.
func (c *APIClient) ReadPullHead(ctx context.Context, owner, repo string, number int) (string, error) {
	if !ValidAccountName(owner) || !ValidAccountName(repo) || number <= 0 {
		return "", &ChecksError{Kind: ChecksUnreadable}
	}
	var pull struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	u := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", strings.TrimRight(c.BaseURL, "/"), url.PathEscape(owner), url.PathEscape(repo), number)
	if err := c.checksJSON(ctx, u, &pull); err != nil {
		return "", err
	}
	if !isCommitID(pull.Head.SHA) {
		return "", &ChecksError{Kind: ChecksUnreadable}
	}
	return pull.Head.SHA, nil
}
