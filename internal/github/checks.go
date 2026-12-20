package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The checks read: whether a pull request's named checks have finished, for
// the wake pass's checks items. ReadPullChecks reads the raw facts of one
// pull request once, and PullCheckState.Evaluate answers for any list of
// names against them, so one read serves every item naming the same pull
// request. No error it returns carries a response body, a header, or a URL.

// ChecksRequestTimeout bounds each request of a checks read when the client
// sets no ChecksTimeout. The wake pass always sets its own constant,
// wakeForgeRequestTimeout; this default is for any other caller, and for
// tests that build a bare client.
const ChecksRequestTimeout = 10 * time.Second

// maxChecksPage caps how much of one checks answer is read. A page of 100
// check runs carries each run's output summary, so it is far larger than a
// pull request's proof; an answer over the cap can't be read.
const maxChecksPage = 8 << 20

// maxChecksErrorBody caps how much of an error answer is read to find its
// message.
const maxChecksErrorBody = 64 << 10

// checksPageSize and maxChecksPages bound every list: 10 pages of 100.
const (
	checksPageSize = 100
	maxChecksPages = 10
)

// maxFallbackRuns bounds the Actions runs whose jobs the fallback reads for
// one pull request. Each run costs at least one more request, and a head
// commit with many runs would otherwise make one pull request cost dozens;
// a name only a later run lists reads as running while any run is still in
// progress, and as not listed once all are done.
const maxFallbackRuns = 10

// ChecksFailure is why a checks read can't answer.
type ChecksFailure int

const (
	// ChecksForbidden is a 401, a 403 other than a rate limit or the
	// fallback's trigger, or another 4xx.
	ChecksForbidden ChecksFailure = iota + 1
	// ChecksRateLimited is a 403 or 429 the forge sent for a rate limit.
	ChecksRateLimited
	// ChecksNotFound is a 404 or a 422.
	ChecksNotFound
	// ChecksServerError is a 5xx, or a request that failed before an answer.
	ChecksServerError
	// ChecksTimeout is a request past its own timeout or the caller's
	// deadline.
	ChecksTimeout
	// ChecksUnreadable is an answer over the size cap, one that doesn't
	// parse, or one missing what the read needs.
	ChecksUnreadable
	// ChecksBudgetSpent is a read the client's BeforeChecksRequest stopped:
	// a request it needed wasn't made. What was read before it is dropped, so
	// a read cut off part way never answers.
	ChecksBudgetSpent
)

// ChecksError is a checks read that couldn't answer. It carries the kind and
// the HTTP status only.
type ChecksError struct {
	Kind   ChecksFailure
	Status int
	// notAccessible marks a 403 whose message says the token can't reach
	// the resource: the check-runs read falls back on it.
	notAccessible bool
}

func (e *ChecksError) Error() string {
	what := map[ChecksFailure]string{
		ChecksForbidden:   "the forge refused the read",
		ChecksRateLimited: "the forge's rate limit was reached",
		ChecksNotFound:    "the forge doesn't know the pull request",
		ChecksServerError: "the forge failed to answer",
		ChecksTimeout:     "the forge took too long to answer",
		ChecksUnreadable:  "the forge's answer can't be read",
		ChecksBudgetSpent: "the request budget was spent",
	}[e.Kind]
	if what == "" {
		what = "the checks read failed"
	}
	if e.Status != 0 {
		return fmt.Sprintf("%s (status %d)", what, e.Status)
	}
	return what
}

// RateLimit is a forge response's rate-limit headers.
type RateLimit struct {
	Remaining int
	Limit     int
	Reset     time.Time
}

// parseRateLimit reads X-RateLimit-Remaining, X-RateLimit-Limit and
// X-RateLimit-Reset. All three must be present and integral, the limit
// positive and the others not negative; otherwise there is no rate limit to
// report.
func parseRateLimit(h http.Header) (RateLimit, bool) {
	num := func(key string) (int64, bool) {
		v := strings.TrimSpace(h.Get(key))
		if v == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil && n >= 0
	}
	rem, ok1 := num("X-RateLimit-Remaining")
	lim, ok2 := num("X-RateLimit-Limit")
	reset, ok3 := num("X-RateLimit-Reset")
	if !ok1 || !ok2 || !ok3 || lim <= 0 || rem > lim || lim > 1<<31 {
		return RateLimit{}, false
	}
	return RateLimit{Remaining: int(rem), Limit: int(lim), Reset: time.Unix(reset, 0).UTC()}, true
}

// ParsePullURL reads ref as exactly https://github.com/<owner>/<repo>/pull/<n>:
// lowercase host github.com and nothing else (no user, no port), no query, no
// fragment, no trailing slash or further segment, no escapes, backslashes or
// control characters, an owner and repository ValidAccountName accepts, and
// a number of 1 to 9 decimal digits with no leading zero.
func ParsePullURL(ref string) (owner, repo string, number int, ok bool) {
	const prefix = "https://github.com/"
	if len(ref) > 512 || !strings.HasPrefix(ref, prefix) {
		return "", "", 0, false
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if c < 0x21 || c >= 0x7f || c == '%' || c == '\\' || c == '?' || c == '#' || c == '@' {
			return "", "", 0, false
		}
	}
	parts := strings.Split(ref[len(prefix):], "/")
	if len(parts) != 4 || parts[2] != "pull" {
		return "", "", 0, false
	}
	owner, repo, num := parts[0], parts[1], parts[3]
	if !ValidAccountName(owner) || !ValidAccountName(repo) || len(owner) > 100 || len(repo) > 100 {
		return "", "", 0, false
	}
	if len(num) == 0 || len(num) > 9 || num[0] == '0' {
		return "", "", 0, false
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return "", "", 0, false
		}
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		return "", "", 0, false
	}
	return owner, repo, n, true
}

// CheckOutcome is what a pull request's checks say about a list of names.
type CheckOutcome int

const (
	// CheckFinished is every named check complete, or a pull request that
	// is merged or closed.
	CheckFinished CheckOutcome = iota + 1
	// CheckRunning is a named check listed and not complete, or one only a
	// run still in progress could list.
	CheckRunning
	// CheckUnlisted is a named check no source lists, no names at all, or
	// AllChecks with no check listed or beside another name.
	CheckUnlisted
)

// AllChecks is the reserved name that stands for every check on the pull
// request. It is a list's only name or the list is invalid.
const AllChecks = "*"

// ValidCheckNames reports whether names uses AllChecks properly: not at all,
// or alone.
func ValidCheckNames(names []string) bool {
	return len(names) < 2 || !slices.Contains(names, AllChecks)
}

// PullCheckState is what one read of a pull request found.
type PullCheckState struct {
	// Closed is a pull request that is merged or closed.
	Closed bool
	// HeadSHA is the open pull request's head commit.
	HeadSHA string
	// Runs maps each check run's name at the head to whether one of that
	// name has completed.
	Runs map[string]bool
	// Statuses maps each combined-status context at the head to whether its
	// state is other than pending.
	Statuses map[string]bool
	// Fallback says the check runs couldn't be read and the Actions runs
	// were read instead; Jobs maps each job's name to whether one of that
	// name has completed, and RunInProgress says an Actions run at the head
	// isn't completed.
	Fallback      bool
	Jobs          map[string]bool
	RunInProgress bool
	// Unfinished says some check run, status or fallback job at the head
	// isn't complete. The maps can't say so: they keep one answer a name,
	// and a completed run hides an unfinished one of the same name.
	Unfinished bool
}

// add records one listed check, complete or not, in m, one of s's maps.
func (s *PullCheckState) add(m map[string]bool, name string, complete bool) {
	m[name] = m[name] || complete
	s.Unfinished = s.Unfinished || !complete
}

// Evaluate answers for names. A merged or closed pull request has finished.
// Otherwise each name, matched exactly, is complete when a check run or a
// fallback job of that name has completed, or the combined status has that
// context with a state other than pending; it is running when one of those
// lists it and it isn't complete, or, on the fallback, when no list names
// it while an Actions run is still in progress; and unlisted otherwise. Any
// unlisted name makes the whole item unlisted, then any running one makes it
// running, and otherwise it has finished. No names at all is unlisted, so a
// list naming nothing never finishes an open pull request.
//
// AllChecks alone asks about every check at the head: running while any of
// them, or on the fallback any Actions run, isn't complete; unlisted when
// there are none; and finished otherwise. It can finish early, since nothing
// at the head announces a check that only starts after the others end.
// AllChecks beside another name is unlisted.
func (s *PullCheckState) Evaluate(names []string) CheckOutcome {
	if s == nil {
		return CheckUnlisted
	}
	if s.Closed {
		return CheckFinished
	}
	if len(names) == 0 || !ValidCheckNames(names) {
		return CheckUnlisted
	}
	if names[0] == AllChecks {
		switch {
		case s.Unfinished || s.RunInProgress:
			return CheckRunning
		case len(s.Runs)+len(s.Statuses)+len(s.Jobs) == 0:
			return CheckUnlisted
		}
		return CheckFinished
	}
	running := false
	for _, n := range names {
		done, listed := false, false
		for _, m := range []map[string]bool{s.Runs, s.Statuses, s.Jobs} {
			if c, ok := m[n]; ok {
				listed = true
				done = done || c
			}
		}
		switch {
		case done:
		case listed:
			running = true
		case s.Fallback && s.RunInProgress:
			running = true
		default:
			return CheckUnlisted
		}
	}
	if running {
		return CheckRunning
	}
	return CheckFinished
}

// PullChecks reads the pull request owner/repo#number and answers for names.
// It's the one-shot form, for a caller asking about one item. The wake pass
// calls ReadPullChecks and Evaluate apart instead, so it can keep one pull
// request's state for the pass and answer every session waiting on it, each
// with its own names, from that one read.
func (c *APIClient) PullChecks(ctx context.Context, owner, repo string, number int, names []string) (CheckOutcome, error) {
	st, err := c.ReadPullChecks(ctx, owner, repo, number)
	if err != nil {
		return 0, err
	}
	return st.Evaluate(names), nil
}

// ReadPullChecks reads what Evaluate needs about owner/repo#number: the pull
// request's state and head commit, then for an open one the check runs at the
// head (filter=latest) and the combined status at the head. A check-runs read
// the forge answers 403 "Resource not accessible" falls back to the Actions
// runs at the head and the jobs (filter=latest) of the first maxFallbackRuns
// of them. Each list reads at most 10 pages of 100. Each request has its own
// timeout; ctx bounds them all. Every response with usable rate-limit
// headers is reported to OnRateLimit. Each request is first offered to
// BeforeChecksRequest, and one it refuses ends the read with
// ChecksBudgetSpent and no state. An error is a *ChecksError.
func (c *APIClient) ReadPullChecks(ctx context.Context, owner, repo string, number int) (*PullCheckState, error) {
	if !ValidAccountName(owner) || !ValidAccountName(repo) || number <= 0 {
		return nil, &ChecksError{Kind: ChecksUnreadable}
	}
	base := fmt.Sprintf("%s/repos/%s/%s", strings.TrimRight(c.BaseURL, "/"), url.PathEscape(owner), url.PathEscape(repo))

	var pull struct {
		State *string `json:"state"`
		Head  struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := c.checksJSON(ctx, fmt.Sprintf("%s/pulls/%d", base, number), &pull); err != nil {
		return nil, err
	}
	st := &PullCheckState{}
	switch {
	case pull.State == nil:
		return nil, &ChecksError{Kind: ChecksUnreadable}
	case *pull.State == "closed":
		st.Closed = true
		return st, nil
	case *pull.State != "open":
		return nil, &ChecksError{Kind: ChecksUnreadable}
	}
	if !isCommitID(pull.Head.SHA) {
		return nil, &ChecksError{Kind: ChecksUnreadable}
	}
	st.HeadSHA = pull.Head.SHA
	commit := base + "/commits/" + st.HeadSHA

	st.Runs = map[string]bool{}
	err := c.checksPages(ctx, commit+"/check-runs?filter=latest", func(body []byte) (int, error) {
		var page struct {
			CheckRuns *[]struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"check_runs"`
		}
		if json.Unmarshal(body, &page) != nil || page.CheckRuns == nil {
			return 0, &ChecksError{Kind: ChecksUnreadable}
		}
		for _, r := range *page.CheckRuns {
			st.add(st.Runs, r.Name, r.Status == "completed")
		}
		return len(*page.CheckRuns), nil
	})
	var ce *ChecksError
	if errors.As(err, &ce) && ce.notAccessible {
		st.Runs = nil
		if err := c.readFallback(ctx, base, st); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	st.Statuses = map[string]bool{}
	err = c.checksPages(ctx, commit+"/status?", func(body []byte) (int, error) {
		var page struct {
			Statuses *[]struct {
				Context string `json:"context"`
				State   string `json:"state"`
			} `json:"statuses"`
		}
		if json.Unmarshal(body, &page) != nil || page.Statuses == nil {
			return 0, &ChecksError{Kind: ChecksUnreadable}
		}
		for _, s := range *page.Statuses {
			if s.State == "" {
				return 0, &ChecksError{Kind: ChecksUnreadable}
			}
			st.add(st.Statuses, s.Context, s.State != "pending")
		}
		return len(*page.Statuses), nil
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

// readFallback reads the Actions runs at st's head and the jobs of the first
// maxFallbackRuns of them into st.
func (c *APIClient) readFallback(ctx context.Context, base string, st *PullCheckState) error {
	st.Fallback, st.Jobs = true, map[string]bool{}
	var ids []int64
	err := c.checksPages(ctx, base+"/actions/runs?head_sha="+st.HeadSHA, func(body []byte) (int, error) {
		var page struct {
			Runs *[]struct {
				ID     int64  `json:"id"`
				Status string `json:"status"`
			} `json:"workflow_runs"`
		}
		if json.Unmarshal(body, &page) != nil || page.Runs == nil {
			return 0, &ChecksError{Kind: ChecksUnreadable}
		}
		for _, r := range *page.Runs {
			if r.ID <= 0 {
				return 0, &ChecksError{Kind: ChecksUnreadable}
			}
			if r.Status != "completed" {
				st.RunInProgress = true
			}
			ids = append(ids, r.ID)
		}
		return len(*page.Runs), nil
	})
	if err != nil {
		return err
	}
	if len(ids) > maxFallbackRuns {
		ids = ids[:maxFallbackRuns]
	}
	for _, id := range ids {
		err := c.checksPages(ctx, fmt.Sprintf("%s/actions/runs/%d/jobs?filter=latest", base, id), func(body []byte) (int, error) {
			var page struct {
				Jobs *[]struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"jobs"`
			}
			if json.Unmarshal(body, &page) != nil || page.Jobs == nil {
				return 0, &ChecksError{Kind: ChecksUnreadable}
			}
			for _, j := range *page.Jobs {
				st.add(st.Jobs, j.Name, j.Status == "completed")
			}
			return len(*page.Jobs), nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// checksPages reads the list at reqURL (which already carries its query, or
// ends in "?") a page of 100 at a time, handing each body to each, which
// returns the page's entry count. It stops at a short page or after
// maxChecksPages.
func (c *APIClient) checksPages(ctx context.Context, reqURL string, each func([]byte) (int, error)) error {
	sep := "&"
	if strings.HasSuffix(reqURL, "?") {
		sep = ""
	}
	for page := 1; page <= maxChecksPages; page++ {
		body, err := c.checksGet(ctx, fmt.Sprintf("%s%sper_page=%d&page=%d", reqURL, sep, checksPageSize, page))
		if err != nil {
			return err
		}
		n, err := each(body)
		if err != nil {
			return err
		}
		if n < checksPageSize {
			return nil
		}
	}
	return nil
}

// checksJSON reads reqURL and decodes it into out.
func (c *APIClient) checksJSON(ctx context.Context, reqURL string, out any) error {
	body, err := c.checksGet(ctx, reqURL)
	if err != nil {
		return err
	}
	if json.Unmarshal(body, out) != nil {
		return &ChecksError{Kind: ChecksUnreadable}
	}
	return nil
}

// checksTimeout is the client's per-request timeout.
func (c *APIClient) checksTimeout() time.Duration {
	if c.ChecksTimeout > 0 {
		return c.ChecksTimeout
	}
	return ChecksRequestTimeout
}

// checksGet makes one GET under its own timeout and returns a 200 answer's
// body, read through the page cap. Any other answer is a *ChecksError. A
// request BeforeChecksRequest refuses isn't made.
func (c *APIClient) checksGet(ctx context.Context, reqURL string) ([]byte, error) {
	if c.BeforeChecksRequest != nil && !c.BeforeChecksRequest() {
		return nil, &ChecksError{Kind: ChecksBudgetSpent}
	}
	rctx, cancel := context.WithTimeout(ctx, c.checksTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, &ChecksError{Kind: ChecksUnreadable}
	}
	c.applyAuth(req)
	req.Header.Set("Accept", "application/vnd.github+json")
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &ChecksError{Kind: transportFailure(rctx, err)}
	}
	defer resp.Body.Close()
	if rl, ok := parseRateLimit(resp.Header); ok && c.OnRateLimit != nil {
		c.OnRateLimit(rl)
	}
	if resp.StatusCode == http.StatusOK {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksPage+1))
		switch {
		case err != nil:
			return nil, &ChecksError{Kind: transportFailure(rctx, err)}
		case len(data) > maxChecksPage:
			return nil, &ChecksError{Kind: ChecksUnreadable}
		}
		return data, nil
	}
	return nil, statusFailure(resp)
}

// statusFailure maps a non-200 answer to its failure. Only the error body's
// message is read, and only to tell the fallback's trigger apart; it is never
// kept.
func statusFailure(resp *http.Response) *ChecksError {
	code := resp.StatusCode
	e := &ChecksError{Status: code}
	rateLimited := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0" || resp.Header.Get("Retry-After") != ""
	switch {
	case code == http.StatusTooManyRequests, code == http.StatusForbidden && rateLimited:
		e.Kind = ChecksRateLimited
	case code == http.StatusNotFound, code == http.StatusUnprocessableEntity:
		e.Kind = ChecksNotFound
	case code == http.StatusForbidden:
		e.Kind = ChecksForbidden
		var body struct {
			Message string `json:"message"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxChecksErrorBody))
		if json.Unmarshal(data, &body) == nil && strings.Contains(body.Message, "Resource not accessible") {
			e.notAccessible = true
		}
	case code >= 400 && code < 500:
		e.Kind = ChecksForbidden
	case code >= 500:
		e.Kind = ChecksServerError
	default:
		e.Kind = ChecksUnreadable
	}
	return e
}

// transportFailure is a request that failed before or while its answer was
// read: a timeout when its own timeout or the caller's deadline passed, or
// the network says so, and a server error otherwise.
func transportFailure(ctx context.Context, err error) ChecksFailure {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || (errors.As(err, &ne) && ne.Timeout()) {
		return ChecksTimeout
	}
	return ChecksServerError
}
