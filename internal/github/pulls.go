package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// PRRef identifies a pull request the invoking user was directly requested to
// review. Every field is platform-vouched metadata: an attacker who opens a PR
// controls only the PR number (an integer) and the repository it lives in --
// which is further constrained to the workspace's own repos downstream. No
// author-authored free text (title, body, diff, author name) is carried here,
// so a PRRef is safe to interpolate into a dispatch prompt. Draft is a platform
// boolean, not author text: it can't carry anything but true or false.
type PRRef struct {
	Owner     string
	Repo      string
	Number    int
	URL       string
	CreatedAt string // PR created_at; a deterministic ordering key from the search payload
	Draft     bool   // from the search payload's draft field; platform-vouched
}

// CurrentLogin returns the login of the authenticated user (GET /user). The
// watcher needs it to build the user-scoped review-request query, because
// GitHub's search only supports the @me shorthand for review-requested, not
// for the user-review-requested qualifier this feature keys on.
func (c *APIClient) CurrentLogin(ctx context.Context) (string, error) {
	url := c.BaseURL + "/user"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("querying GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API returned status %d for /user", resp.StatusCode)
	}

	var body struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decoding response: %w", err)
	}
	if body.Login == "" {
		return "", fmt.Errorf("GitHub /user returned an empty login")
	}
	return body.Login, nil
}

// searchIssuesResponse is the subset of the /search/issues payload the watcher
// reads. repository_url has the shape
// "<base>/repos/<owner>/<repo>"; owner/repo are parsed from it.
type searchIssuesResponse struct {
	Items []struct {
		Number        int    `json:"number"`
		HTMLURL       string `json:"html_url"`
		CreatedAt     string `json:"created_at"`
		Draft         bool   `json:"draft"`
		RepositoryURL string `json:"repository_url"`
		PullRequest   *struct {
			URL string `json:"url"`
		} `json:"pull_request"`
	} `json:"items"`
}

// SearchReviewRequestedPRs returns the open PRs where login is the
// directly-requested reviewer, using the user-scoped user-review-requested
// qualifier so team-only requests are excluded by construction. Results are
// paginated. Only structural identifiers are returned (see PRRef).
func (c *APIClient) SearchReviewRequestedPRs(ctx context.Context, login string) ([]PRRef, error) {
	if login == "" {
		return nil, fmt.Errorf("SearchReviewRequestedPRs: empty login")
	}
	query := fmt.Sprintf("is:pr is:open user-review-requested:%s", login)

	var all []PRRef
	page := 1
	for {
		reqURL := fmt.Sprintf("%s/search/issues?q=%s&per_page=100&page=%d",
			c.BaseURL, url.QueryEscape(query), page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		c.applyAuth(req)
		req.Header.Set("Accept", "application/vnd.github+json")

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("querying GitHub search: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("GitHub search returned status %d", resp.StatusCode)
		}

		var body searchIssuesResponse
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decoding search response: %w", err)
		}
		resp.Body.Close()

		if len(body.Items) == 0 {
			break
		}
		for _, it := range body.Items {
			// Only real PRs (pull_request present) with a parseable repo.
			if it.PullRequest == nil {
				continue
			}
			owner, repo, ok := ownerRepoFromAPIURL(it.RepositoryURL)
			if !ok {
				continue
			}
			all = append(all, PRRef{
				Owner:     owner,
				Repo:      repo,
				Number:    it.Number,
				URL:       it.HTMLURL,
				CreatedAt: it.CreatedAt,
				Draft:     it.Draft,
			})
		}
		if len(body.Items) < 100 {
			break
		}
		page++
	}
	return all, nil
}

// PullHead identifies the head commit of a PR: the exact SHA (so the fetch pins
// it against a force-push race) and the clone URL of the repo the head lives in
// (the fork, for a cross-repo PR).
type PullHead struct {
	SHA      string
	CloneURL string
}

// GetPullHead returns the head commit SHA and clone URL for a PR
// (GET /repos/{owner}/{repo}/pulls/{number}). The SHA is what the hardened
// fetch pins.
func (c *APIClient) GetPullHead(ctx context.Context, owner, repo string, number int) (PullHead, error) {
	var ph PullHead
	if owner == "" || repo == "" || number <= 0 {
		return ph, fmt.Errorf("GetPullHead: invalid PR coordinates %q/%q#%d", owner, repo, number)
	}
	url := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.BaseURL, owner, repo, number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ph, fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return ph, fmt.Errorf("querying PR: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ph, fmt.Errorf("GitHub PR GET returned status %d", resp.StatusCode)
	}
	var body struct {
		Head struct {
			SHA  string `json:"sha"`
			Repo *struct {
				CloneURL string `json:"clone_url"`
			} `json:"repo"`
		} `json:"head"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return ph, fmt.Errorf("decoding PR: %w", err)
	}
	if body.Head.SHA == "" {
		return ph, fmt.Errorf("PR %s/%s#%d has no head sha", owner, repo, number)
	}
	ph.SHA = body.Head.SHA
	if body.Head.Repo != nil {
		ph.CloneURL = body.Head.Repo.CloneURL
	}
	return ph, nil
}

// PullDetail is the part of a pull request a review's prefetched context
// holds. Title, Body and Author are written by the PR's author (or an account
// they control) and are untrusted text: they go to files only, never into a
// prompt.
type PullDetail struct {
	Title   string
	Body    string
	Author  string
	BaseRef string
	BaseSHA string
	HeadSHA string
}

// maxPullDetailResponse caps how much of a PR GET response GetPullDetail
// reads. GitHub caps a PR body at 65536 characters, so a real response is far
// smaller; the cap only bounds what a misbehaving endpoint can make niwa hold.
const maxPullDetailResponse = 4 << 20

// GetPullDetail returns a PR's title, body, author login, base ref and the
// base and head SHAs (GET /repos/{owner}/{repo}/pulls/{number}). The response
// is read through a size limit, and one over it is an error.
func (c *APIClient) GetPullDetail(ctx context.Context, owner, repo string, number int) (PullDetail, error) {
	var pd PullDetail
	if owner == "" || repo == "" || number <= 0 {
		return pd, fmt.Errorf("GetPullDetail: invalid PR coordinates %q/%q#%d", owner, repo, number)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo), number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return pd, fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return pd, fmt.Errorf("querying PR: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return pd, fmt.Errorf("GitHub PR GET returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPullDetailResponse+1))
	if err != nil {
		return pd, fmt.Errorf("reading PR: %w", err)
	}
	if len(data) > maxPullDetailResponse {
		return pd, fmt.Errorf("GitHub PR GET response is over %d bytes", maxPullDetailResponse)
	}
	var body struct {
		Title string  `json:"title"`
		Body  *string `json:"body"`
		User  *struct {
			Login string `json:"login"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return pd, fmt.Errorf("decoding PR: %w", err)
	}
	if body.Head.SHA == "" {
		return pd, fmt.Errorf("PR %s/%s#%d has no head sha", owner, repo, number)
	}
	pd = PullDetail{
		Title:   body.Title,
		BaseRef: body.Base.Ref,
		BaseSHA: body.Base.SHA,
		HeadSHA: body.Head.SHA,
	}
	if body.Body != nil {
		pd.Body = *body.Body
	}
	if body.User != nil {
		pd.Author = body.User.Login
	}
	return pd, nil
}

// GetPullDiff returns a PR's diff (GET /repos/{owner}/{repo}/pulls/{number}
// with the diff media type), reading at most limit bytes of it. truncated is
// true when the diff was longer than limit; diff then holds its first limit
// bytes.
func (c *APIClient) GetPullDiff(ctx context.Context, owner, repo string, number int, limit int64) (diff []byte, truncated bool, err error) {
	if owner == "" || repo == "" || number <= 0 {
		return nil, false, fmt.Errorf("GetPullDiff: invalid PR coordinates %q/%q#%d", owner, repo, number)
	}
	if limit <= 0 {
		return nil, false, fmt.Errorf("GetPullDiff: limit must be positive, got %d", limit)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo), number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, false, fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github.diff")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("querying PR diff: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GitHub PR diff GET returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("reading PR diff: %w", err)
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

// Ancestry is the relationship between a dispatched head SHA (base) and a PR's
// current head SHA (head), as reported by the trusted GitHub compare API. It is
// the freshness ancestry signal: the freshness predicate consumes it to tell an
// ordinary head advancement (base still an ancestor of head) from a
// force-push/rebase that moved the head off the dispatched base. The zero value
// is AncestryUnknown so an inconclusive check fails safe (never a wrong
// "diverged").
type Ancestry int

const (
	// AncestryUnknown means the ancestry could not be determined (an API error,
	// an unrecognized status). Callers must treat it conservatively -- it is not
	// evidence of divergence.
	AncestryUnknown Ancestry = iota
	// AncestryAncestor means base is an ancestor of head: the head only advanced
	// (or is identical). This is ordinary advancement, not a freshness failure.
	AncestryAncestor
	// AncestryDiverged means base is no longer an ancestor of head: the head was
	// force-pushed/rebased off the dispatched base, or rewound behind it.
	AncestryDiverged
)

// CompareCommits reports the ancestry relationship between base and head in a
// repository (GET /repos/{owner}/{repo}/compare/{base}...{head}). It answers the
// freshness question "is the dispatched head still an ancestor of the current
// head?" on the trusted GitHub API -- never a git invocation inside the untrusted
// clone, which could execute attacker-supplied hooks. base and head are
// platform-vouched hex SHAs, so the compare path carries no author-authored free
// text.
//
// GitHub's compare status describes head relative to base, and is mapped to an
// Ancestry:
//
//   - "identical": head is base -> AncestryAncestor.
//   - "ahead": head has commits base lacks, so base is an ancestor of head (an
//     ordinary push on top of base) -> AncestryAncestor.
//   - "behind": head is behind base (rewound behind the dispatched base)
//     -> AncestryDiverged.
//   - "diverged": the histories forked (a force-push/rebase off the dispatched
//     head) -> AncestryDiverged.
//
// Any transport/decoding error or an unrecognized status yields AncestryUnknown
// with an error, so the caller can treat an inconclusive check conservatively
// (never discard a still-valid review on a transient API hiccup) rather than
// aborting the pass.
func (c *APIClient) CompareCommits(ctx context.Context, owner, repo, base, head string) (Ancestry, error) {
	if owner == "" || repo == "" || base == "" || head == "" {
		return AncestryUnknown, fmt.Errorf("CompareCommits: invalid coordinates %q/%q %q...%q", owner, repo, base, head)
	}
	url := fmt.Sprintf("%s/repos/%s/%s/compare/%s...%s", c.BaseURL, owner, repo, base, head)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return AncestryUnknown, fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return AncestryUnknown, fmt.Errorf("querying compare: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AncestryUnknown, fmt.Errorf("GitHub compare returned status %d", resp.StatusCode)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return AncestryUnknown, fmt.Errorf("decoding compare: %w", err)
	}
	switch body.Status {
	case "identical", "ahead":
		return AncestryAncestor, nil
	case "behind", "diverged":
		return AncestryDiverged, nil
	default:
		return AncestryUnknown, fmt.Errorf("unrecognized compare status %q", body.Status)
	}
}

// ownerRepoFromAPIURL parses "<base>/repos/<owner>/<repo>" into owner, repo.
func ownerRepoFromAPIURL(apiURL string) (owner, repo string, ok bool) {
	idx := strings.Index(apiURL, "/repos/")
	if idx < 0 {
		return "", "", false
	}
	rest := apiURL[idx+len("/repos/"):]
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// RepoForkInfo reports whether owner/repo is a fork, and of what
// (GET /repos/{owner}/{repo}). Parent is "owner/repo" of the parent, or ""
// when the repository isn't a fork.
func (c *APIClient) RepoForkInfo(ctx context.Context, owner, repo string) (fork bool, parent string, err error) {
	if owner == "" || repo == "" {
		return false, "", fmt.Errorf("RepoForkInfo: invalid coordinates %q/%q", owner, repo)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return false, "", fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return false, "", fmt.Errorf("querying repository: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, "", &StatusError{
			StatusCode: resp.StatusCode,
			URL:        reqURL,
			Message:    fmt.Sprintf("GitHub repository GET returned status %d", resp.StatusCode),
			Refusal:    refusalOf(resp),
		}
	}
	var body struct {
		Fork   bool `json:"fork"`
		Parent *struct {
			FullName string `json:"full_name"`
		} `json:"parent"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false, "", fmt.Errorf("decoding repository: %w", err)
	}
	if body.Parent != nil {
		parent = body.Parent.FullName
	}
	return body.Fork, parent, nil
}

// PullByHead is the part of a pull request ListPullsByHead reports.
type PullByHead struct {
	Number   int
	State    string // "open" or "closed"
	MergedAt string // non-empty when the PR merged
	HeadSHA  string
}

// ListPullsByHead returns every pull request, in any state, whose head is
// branch in headOwner's repository and which is opened against repoOwner/repo
// (GET /repos/{repoOwner}/{repo}/pulls?state=all&head=headOwner:branch). The
// two owners differ for a fork: the pull request lives in the parent
// repository, and its head is the fork owner's branch. Merged PRs are listed
// even after their head branch has been deleted.
//
// The head filter must carry the owner prefix: GitHub silently ignores a bare
// branch name and returns unfiltered PRs, which would attribute some other
// PR's state to this branch. Results are also filtered on head.ref here, so an
// ignored filter can't do that either.
//
// Each part is checked before a request is made, and the head is query-escaped
// whole, so a branch name holding "&" or "#" is one value of the head
// parameter and can't add or end one.
func (c *APIClient) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]PullByHead, error) {
	if !ValidAccountName(repoOwner) || !ValidAccountName(repo) || !ValidAccountName(headOwner) || !validHeadBranch(branch) {
		return nil, fmt.Errorf("ListPullsByHead: invalid coordinates %q/%q head %q:%q", repoOwner, repo, headOwner, branch)
	}
	var all []PullByHead
	for page := 1; ; page++ {
		reqURL := fmt.Sprintf("%s/repos/%s/%s/pulls?state=all&per_page=100&page=%d&head=%s",
			c.BaseURL, url.PathEscape(repoOwner), url.PathEscape(repo), page, url.QueryEscape(headOwner+":"+branch))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		c.applyAuth(req)
		req.Header.Set("Accept", "application/vnd.github+json")

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("querying pull requests: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			refusal := refusalOf(resp)
			resp.Body.Close()
			return nil, &StatusError{
				StatusCode: resp.StatusCode,
				URL:        reqURL,
				Message:    fmt.Sprintf("GitHub pull request list returned status %d", resp.StatusCode),
				Refusal:    refusal,
			}
		}
		var body []struct {
			Number   int     `json:"number"`
			State    string  `json:"state"`
			MergedAt *string `json:"merged_at"`
			Head     struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decoding pull request list: %w", err)
		}
		for _, p := range body {
			if p.Head.Ref != branch {
				continue
			}
			pr := PullByHead{Number: p.Number, State: p.State, HeadSHA: p.Head.SHA}
			if p.MergedAt != nil {
				pr.MergedAt = *p.MergedAt
			}
			all = append(all, pr)
		}
		if len(body) < 100 {
			return all, nil
		}
	}
}

// PullByCommit is the part of a pull request ListPullsByCommit reports. Every
// field is GitHub's own metadata, never text the pull request's author wrote.
type PullByCommit struct {
	Number int
	Merged bool
	// BaseRepo is the "owner/repo" the pull request is in, BaseRef the
	// branch it targets and BaseDefault that repository's default branch.
	BaseRepo    string
	BaseRef     string
	BaseDefault string
}

// ListPullsByCommit returns the pull requests GitHub names for the commit sha
// in owner/repo (GET /repos/{owner}/{repo}/commits/{sha}/pulls), in one
// request. A commit GitHub doesn't know, a 422, has none. An answer that can
// be missing one, a full page or an entry without a field, is an error.
func (c *APIClient) ListPullsByCommit(ctx context.Context, owner, repo, sha string) ([]PullByCommit, error) {
	if !ValidAccountName(owner) || !ValidAccountName(repo) || !isCommitID(sha) {
		return nil, fmt.Errorf("ListPullsByCommit: invalid coordinates %q/%q %q", owner, repo, sha)
	}
	const perPage = 100
	reqURL := fmt.Sprintf("%s/repos/%s/%s/commits/%s/pulls?per_page=%d", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo), sha, perPage)
	var body []struct {
		Number   int     `json:"number"`
		MergedAt *string `json:"merged_at"`
		Base     struct {
			Ref  string `json:"ref"`
			Repo *struct {
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repo"`
		} `json:"base"`
	}
	if err := c.getProofJSON(ctx, "list of a commit's pull requests", reqURL, &body); err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.StatusCode == http.StatusUnprocessableEntity {
			return nil, nil
		}
		return nil, err
	}
	if body == nil {
		return nil, errors.New("decoding a commit's pull requests: the answer isn't a list")
	}
	if len(body) >= perPage {
		return nil, fmt.Errorf("GitHub names %d or more pull requests for commit %s, and niwa reads only that many", perPage, sha)
	}
	var out []PullByCommit
	for _, p := range body {
		if p.Number <= 0 || p.Base.Ref == "" || p.Base.Repo == nil || p.Base.Repo.FullName == "" || p.Base.Repo.DefaultBranch == "" {
			return nil, fmt.Errorf("decoding a commit's pull requests: an entry for commit %s leaves out a field the check needs", sha)
		}
		out = append(out, PullByCommit{
			Number:      p.Number,
			Merged:      p.MergedAt != nil && *p.MergedAt != "",
			BaseRepo:    p.Base.Repo.FullName,
			BaseRef:     p.Base.Ref,
			BaseDefault: p.Base.Repo.DefaultBranch,
		})
	}
	return out, nil
}

// ValidAccountName reports whether s can be a GitHub owner or repository
// name: letters, digits, ".", "_" and "-", and not "." or "..".
func ValidAccountName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validHeadBranch reports whether s can be a branch name in a head filter:
// non-empty, with no control character. Characters that mean something in a
// query string are legal in a branch name and are escaped, not refused.
func validHeadBranch(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// MaxProofResponse caps how much of one answer the proof reads (GetPullProof,
// GetRepoDefault and CompareStatus) take. An answer over it is an error, never
// a pass: a real answer to any of the three is far smaller, so the cap only
// bounds what a misbehaving endpoint can make niwa hold.
const MaxProofResponse = 1 << 20

// PullProof is the part of a pull request a release's proof check reads.
// Every field is forge metadata, never text the pull request's author wrote.
type PullProof struct {
	Merged bool
	// BaseRef is the branch the pull request targets, BaseSHA the base
	// commit the forge reports, BaseRepo the base repository's
	// "owner/repo" and BaseDefault that repository's default branch.
	BaseRef     string
	BaseSHA     string
	BaseRepo    string
	BaseDefault string
	// HeadSHA is the pull request's last head commit.
	HeadSHA string
}

// RepoDefault is the part of a repository a release's proof check reads: its
// default branch and, when it is a fork, its parent's "owner/repo".
type RepoDefault struct {
	DefaultBranch string
	Fork          bool
	Parent        string
}

// getProofJSON GETs reqURL and decodes its body into out. A non-2xx answer is
// a *StatusError naming what (the call's name), so a caller can tell 401,
// 403, 404 and 422 apart; a body over MaxProofResponse or one that doesn't
// decode is a plain error.
func (c *APIClient) getProofJSON(ctx context.Context, what, reqURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("querying %s: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &StatusError{
			StatusCode: resp.StatusCode,
			URL:        reqURL,
			Message:    fmt.Sprintf("GitHub %s returned status %d", what, resp.StatusCode),
			Refusal:    refusalOf(resp),
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxProofResponse+1))
	if err != nil {
		return fmt.Errorf("reading %s: %w", what, err)
	}
	if len(data) > MaxProofResponse {
		return fmt.Errorf("GitHub %s answer is over %d bytes", what, MaxProofResponse)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding %s: %w", what, err)
	}
	return nil
}

// GetPullProof reads what a release's proof check needs from a pull request
// (GET /repos/{owner}/{repo}/pulls/{number}): whether it merged, its base
// branch, base commit, base repository and that repository's default branch,
// and its last head commit.
func (c *APIClient) GetPullProof(ctx context.Context, owner, repo string, number int) (PullProof, error) {
	if owner == "" || repo == "" || number <= 0 {
		return PullProof{}, fmt.Errorf("GetPullProof: invalid PR coordinates %q/%q#%d", owner, repo, number)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo), number)
	var body struct {
		Merged *bool `json:"merged"`
		Base   struct {
			Ref  string `json:"ref"`
			SHA  string `json:"sha"`
			Repo *struct {
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repo"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := c.getProofJSON(ctx, "pull request read", reqURL, &body); err != nil {
		return PullProof{}, err
	}
	// A field the check decides on that the answer leaves out is a decode
	// failure, never a default: a missing merged must not read as false and
	// a missing base must not read as some branch.
	if body.Merged == nil || body.Base.Ref == "" || body.Base.SHA == "" || body.Base.Repo == nil ||
		body.Base.Repo.FullName == "" || body.Base.Repo.DefaultBranch == "" || body.Head.SHA == "" {
		return PullProof{}, fmt.Errorf("decoding pull request read: PR %s/%s#%d leaves out a field the proof check needs", owner, repo, number)
	}
	return PullProof{
		Merged:      *body.Merged,
		BaseRef:     body.Base.Ref,
		BaseSHA:     body.Base.SHA,
		BaseRepo:    body.Base.Repo.FullName,
		BaseDefault: body.Base.Repo.DefaultBranch,
		HeadSHA:     body.Head.SHA,
	}, nil
}

// GetRepoDefault reads a repository's default branch and fork parent
// (GET /repos/{owner}/{repo}).
func (c *APIClient) GetRepoDefault(ctx context.Context, owner, repo string) (RepoDefault, error) {
	if owner == "" || repo == "" {
		return RepoDefault{}, fmt.Errorf("GetRepoDefault: invalid coordinates %q/%q", owner, repo)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo))
	var body struct {
		DefaultBranch string `json:"default_branch"`
		Fork          bool   `json:"fork"`
		Parent        *struct {
			FullName string `json:"full_name"`
		} `json:"parent"`
	}
	if err := c.getProofJSON(ctx, "repository read", reqURL, &body); err != nil {
		return RepoDefault{}, err
	}
	if body.DefaultBranch == "" {
		return RepoDefault{}, fmt.Errorf("decoding repository read: %s/%s names no default branch", owner, repo)
	}
	out := RepoDefault{DefaultBranch: body.DefaultBranch, Fork: body.Fork}
	if body.Parent != nil {
		out.Parent = body.Parent.FullName
	}
	return out, nil
}

// CompareStatus returns the forge's compare status of head against base
// (GET /repos/{owner}/{repo}/compare/{base}...{head}): "identical", "ahead",
// "behind" or "diverged". base and head must be 40-hex commit ids, checked
// here before they go into the path. A non-2xx answer is a *StatusError, so a
// caller can tell a 404 or 422 (the forge doesn't know a commit) apart.
func (c *APIClient) CompareStatus(ctx context.Context, owner, repo, base, head string) (string, error) {
	if owner == "" || repo == "" || !isCommitID(base) || !isCommitID(head) {
		return "", fmt.Errorf("CompareStatus: invalid coordinates %q/%q %q...%q", owner, repo, base, head)
	}
	reqURL := fmt.Sprintf("%s/repos/%s/%s/compare/%s...%s", c.BaseURL, url.PathEscape(owner), url.PathEscape(repo), base, head)
	var body struct {
		Status string `json:"status"`
	}
	if err := c.getProofJSON(ctx, "compare", reqURL, &body); err != nil {
		return "", err
	}
	switch body.Status {
	case "identical", "ahead", "behind", "diverged":
		return body.Status, nil
	}
	return "", fmt.Errorf("decoding compare: unrecognized status %q", body.Status)
}

// isCommitID reports whether s is a full 40-hex commit id.
func isCommitID(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
