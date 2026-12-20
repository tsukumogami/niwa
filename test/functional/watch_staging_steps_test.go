package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// Steps for the staging-controls scenarios: a fake GitHub that requests the
// developer's review on pull requests of a repository the local git server
// holds, so a real `niwa watch --once` pass polls it, fetches each PR's head
// from the bare repository over file:// and stages a review with the fake
// claude, and the checks on what `niwa watch staged` prints.

func registerWatchStagingSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a fake GitHub requests my review on "([^"]*)" PRs:$`, aFakeGitHubRequestsMyReviewOn)
	ctx.Step(`^the output lists "([^"]*)" before "([^"]*)"$`, theOutputListsBefore)
	ctx.Step(`^the staged JSON lists "([^"]*)" then "([^"]*)"$`, theStagedJSONListsThen)
	ctx.Step(`^the scheduler host on PATH has no schedules$`, theSchedulerHostHasNoSchedules)
	ctx.Step(`^the schedule status JSON shows the workspace paused with (\d+) waiting$`, theScheduleStatusShowsPaused)
	ctx.Step(`^the schedule status JSON shows no pause$`, theScheduleStatusShowsNoPause)
	ctx.Step(`^the schedule status JSON shows the last pass held (\d+) by the limit$`, theScheduleStatusShowsHeldByLimit)
	ctx.Step(`^the schedule status JSON shows the last pass failed with (\d+) refused launch(?:es)? and (\d+) staged, naming "([^"]*)"$`, theScheduleStatusShowsARefusedLaunch)
}

// reviewFakePR is one row of the scenario's PR table.
type reviewFakePR struct {
	Number    int
	CreatedAt string
	Draft     bool
	Title     string
}

// reviewFakeGitHub is a running fake: its server, and the head every PR
// reports, which a scenario can move.
type reviewFakeGitHub struct {
	mu    sync.Mutex
	head  string
	first string // the head every PR had when the fake started
	srv   *httptest.Server
}

// heads reports the head the fake started with and the one it serves now.
func (f *reviewFakeGitHub) heads() (first, now string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.first, f.head
}

// moveHead makes every PR report head from now on.
func (f *reviewFakeGitHub) moveHead(head string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head = head
}

// newReviewFakeGitHub serves the GitHub reads a watch pass makes: the login,
// the review-requested search, each PR's head and title, and the head
// comparison. Every PR's head is head, in the repository at cloneURL, until
// moveHead changes it; a comparison of two different commits answers ahead.
// Any other request is answered 404 and recorded, so a scenario failure
// names it.
func newReviewFakeGitHub(owner, repo, head, cloneURL string, prs []reviewFakePR) *httptest.Server {
	return startReviewFakeGitHub(owner, repo, head, cloneURL, prs).srv
}

func startReviewFakeGitHub(owner, repo, head, cloneURL string, prs []reviewFakePR) *reviewFakeGitHub {
	f := &reviewFakeGitHub{head: head, first: head}
	mu := &f.mu
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		head := f.head
		w.Header().Set("Content-Type", "application/json")
		repoAPI := base + "/repos/" + owner + "/" + repo
		pullsPrefix := "/repos/" + owner + "/" + repo + "/pulls/"
		switch {
		case r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"reviewer"}`)
		case r.URL.Path == "/search/issues":
			items := make([]map[string]any, 0, len(prs))
			for _, p := range prs {
				items = append(items, map[string]any{
					"number":         p.Number,
					"html_url":       fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repo, p.Number),
					"created_at":     p.CreatedAt,
					"draft":          p.Draft,
					"repository_url": repoAPI,
					"pull_request":   map[string]string{"url": fmt.Sprintf("%s/pulls/%d", repoAPI, p.Number)},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(items), "items": items})
		case strings.HasPrefix(r.URL.Path, pullsPrefix):
			n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, pullsPrefix))
			if err != nil {
				http.NotFound(w, r)
				return
			}
			for _, p := range prs {
				if p.Number == n {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"title": p.Title,
						"state": "open",
						"head":  map[string]any{"sha": head, "repo": map[string]string{"clone_url": cloneURL}},
					})
					return
				}
			}
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/repos/"+owner+"/"+repo+"/compare/"):
			from, to, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/repos/"+owner+"/"+repo+"/compare/"), "...")
			if from == to {
				fmt.Fprint(w, `{"status":"identical"}`)
			} else {
				fmt.Fprint(w, `{"status":"ahead"}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	base = srv.URL
	f.srv = srv
	return f
}

// aFakeGitHubRequestsMyReviewOn starts the fake for the repository the local
// git server holds under ownerRepo and points niwa at it. The table's columns
// are number, created_at and draft.
func aFakeGitHubRequestsMyReviewOn(ctx context.Context, ownerRepo string, table *godog.Table) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	owner, repo, ok := strings.Cut(ownerRepo, "/")
	if !ok || owner == "" || repo == "" {
		return ctx, fmt.Errorf("want owner/repo, got %q", ownerRepo)
	}
	cloneURL, ok := s.repoURLs[ownerRepo]
	if !ok {
		return ctx, fmt.Errorf("no source repo %q on the local git server", ownerRepo)
	}
	out, err := fixtureGitBare(strings.TrimPrefix(cloneURL, "file://"), "rev-parse", "refs/heads/main")
	if err != nil {
		return ctx, fmt.Errorf("reading %s's head: %w\n%s", ownerRepo, err, out)
	}
	head := strings.TrimSpace(string(out))

	if len(table.Rows) < 2 {
		return ctx, fmt.Errorf("the PR table has no rows")
	}
	col := map[string]int{}
	for i, c := range table.Rows[0].Cells {
		col[c.Value] = i
	}
	for _, name := range []string{"number", "created_at", "draft"} {
		if _, ok := col[name]; !ok {
			return ctx, fmt.Errorf("the PR table has no %q column", name)
		}
	}
	var prs []reviewFakePR
	for _, row := range table.Rows[1:] {
		n, err := strconv.Atoi(row.Cells[col["number"]].Value)
		if err != nil {
			return ctx, fmt.Errorf("PR number %q: %w", row.Cells[col["number"]].Value, err)
		}
		draft, err := strconv.ParseBool(row.Cells[col["draft"]].Value)
		if err != nil {
			return ctx, fmt.Errorf("PR draft %q: %w", row.Cells[col["draft"]].Value, err)
		}
		pr := reviewFakePR{Number: n, CreatedAt: row.Cells[col["created_at"]].Value, Draft: draft}
		if i, ok := col["title"]; ok {
			// The cell is a Go string body, so a scenario can serve control
			// characters, escape sequences and invisible marks as \x1b,
			// \u200b and the like.
			title, err := strconv.Unquote(`"` + row.Cells[i].Value + `"`)
			if err != nil {
				return ctx, fmt.Errorf("PR title %q: %w", row.Cells[i].Value, err)
			}
			pr.Title = title
		}
		prs = append(prs, pr)
	}

	fake := startReviewFakeGitHub(owner, repo, head, cloneURL, prs)
	srv := fake.srv
	s.reviewFake = fake
	s.cleanups = append(s.cleanups, srv.Close)
	s.envOverrides["NIWA_GITHUB_API_URL"] = srv.URL
	s.envOverrides["GITHUB_TOKEN"] = "fake-token"
	return ctx, nil
}

func theOutputListsBefore(ctx context.Context, first, second string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	i, j := strings.Index(s.stdout, first), strings.Index(s.stdout, second)
	if i < 0 || j < 0 {
		return fmt.Errorf("the output doesn't list both %q and %q:\n%s", first, second, s.stdout)
	}
	if i >= j {
		return fmt.Errorf("the output lists %q after %q:\n%s", first, second, s.stdout)
	}
	return nil
}

// theStagedJSONListsThen checks a niwa.watch.staged/v1 document lists exactly
// the two requests in that order, each from github and opened by its handle.
func theStagedJSONListsThen(ctx context.Context, first, second string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var doc struct {
		Schema   string `json:"schema"`
		Sessions []struct {
			Source  string `json:"source"`
			Request string `json:"request"`
			Handle  string `json:"handle"`
			State   string `json:"state"`
			Reason  string `json:"reason"`
			Open    string `json:"open"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("decoding the staged JSON: %w\n%s", err, s.stdout)
	}
	if len(doc.Sessions) != 2 || doc.Sessions[0].Request != first || doc.Sessions[1].Request != second {
		return fmt.Errorf("want sessions %q then %q:\n%s", first, second, s.stdout)
	}
	for _, row := range doc.Sessions {
		if row.Source != "github" || row.Handle == "" || row.Open != "niwa watch open "+row.Handle || row.State != "fresh" {
			return fmt.Errorf("row %+v: want source github, state fresh and open naming its handle", row)
		}
	}
	return nil
}

// theSchedulerHostHasNoSchedules puts a systemctl that can't reach a user bus
// and a crontab with no table beside the fake claude, so schedule status
// reads no real scheduler on the host running the suite.
func theSchedulerHostHasNoSchedules(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.pathPrefix == "" {
		return ctx, fmt.Errorf("no fake bin directory on PATH; set up the fake claude first")
	}
	scripts := map[string]string{
		"systemctl": "#!/bin/sh\necho 'Failed to connect to bus: No medium found' >&2\nexit 1\n",
		"crontab":   "#!/bin/sh\necho 'no crontab for tester' >&2\nexit 1\n",
	}
	for name, body := range scripts {
		path := filepath.Join(s.pathPrefix, name)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			return ctx, err
		}
		if err := os.Chmod(path, 0o755); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// schedulePause decodes the pause object of a niwa.watch.schedule.status/v1
// document; nil when the document has none.
func schedulePause(ctx context.Context) (*struct {
	Paused  bool   `json:"paused"`
	Since   string `json:"since"`
	Waiting int    `json:"waiting"`
}, error) {
	s := getState(ctx)
	if s == nil {
		return nil, fmt.Errorf("no test state")
	}
	var doc struct {
		Schema string `json:"schema"`
		Pause  *struct {
			Paused  bool   `json:"paused"`
			Since   string `json:"since"`
			Waiting int    `json:"waiting"`
		} `json:"pause"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return nil, fmt.Errorf("decoding the status JSON: %w\n%s", err, s.stdout)
	}
	if doc.Schema != "niwa.watch.schedule.status/v1" {
		return nil, fmt.Errorf("schema %q:\n%s", doc.Schema, s.stdout)
	}
	return doc.Pause, nil
}

func theScheduleStatusShowsPaused(ctx context.Context, waiting int) error {
	p, err := schedulePause(ctx)
	if err != nil {
		return err
	}
	if p == nil || !p.Paused || p.Since == "" || p.Waiting != waiting {
		return fmt.Errorf("want paused with a since time and %d waiting, got %+v", waiting, p)
	}
	return nil
}

// theScheduleStatusShowsHeldByLimit checks the workspace's last pass in a
// niwa.watch.schedule.status/v1 document carries held_by_limit.
func theScheduleStatusShowsHeldByLimit(ctx context.Context, held int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var doc struct {
		Schema   string         `json:"schema"`
		LastPass map[string]any `json:"last_pass"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("decoding the status JSON: %w\n%s", err, s.stdout)
	}
	if doc.Schema != "niwa.watch.schedule.status/v1" {
		return fmt.Errorf("schema %q:\n%s", doc.Schema, s.stdout)
	}
	if got, ok := doc.LastPass["held_by_limit"].(float64); !ok || int(got) != held {
		return fmt.Errorf("want last_pass.held_by_limit %d:\n%s", held, s.stdout)
	}
	return nil
}

// theScheduleStatusShowsARefusedLaunch checks the status document's last pass:
// failed, counting refused refused launches and staged staged reviews, with
// its error naming the refused PR.
func theScheduleStatusShowsARefusedLaunch(ctx context.Context, refused, staged int, pr string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var doc struct {
		Schema   string         `json:"schema"`
		LastPass map[string]any `json:"last_pass"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("decoding the status JSON: %w\n%s", err, s.stdout)
	}
	if doc.Schema != "niwa.watch.schedule.status/v1" {
		return fmt.Errorf("schema %q:\n%s", doc.Schema, s.stdout)
	}
	if got, ok := doc.LastPass["launch_refused"].(float64); !ok || int(got) != refused {
		return fmt.Errorf("want last_pass.launch_refused %d:\n%s", refused, s.stdout)
	}
	if got, _ := doc.LastPass["staged"].(float64); int(got) != staged {
		return fmt.Errorf("want last_pass.staged %d:\n%s", staged, s.stdout)
	}
	if got, _ := doc.LastPass["outcome"].(string); got != "failed" {
		return fmt.Errorf("want last_pass.outcome failed:\n%s", s.stdout)
	}
	if got, _ := doc.LastPass["error"].(string); !strings.Contains(got, pr) {
		return fmt.Errorf("want last_pass.error naming %s:\n%s", pr, s.stdout)
	}
	return nil
}

func theScheduleStatusShowsNoPause(ctx context.Context) error {
	p, err := schedulePause(ctx)
	if err != nil {
		return err
	}
	if p != nil {
		return fmt.Errorf("want no pause object, got %+v", p)
	}
	return nil
}
