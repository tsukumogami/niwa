package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
}

// reviewFakePR is one row of the scenario's PR table.
type reviewFakePR struct {
	Number    int
	CreatedAt string
	Draft     bool
}

// newReviewFakeGitHub serves the four GitHub reads a watch pass makes: the
// login, the review-requested search, each PR's head and the head
// comparison. Every PR's head is head, in the repository at cloneURL. Any
// other request is answered 404 and recorded, so a scenario failure names it.
func newReviewFakeGitHub(owner, repo, head, cloneURL string, prs []reviewFakePR) *httptest.Server {
	var mu sync.Mutex
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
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
						"head": map[string]any{"sha": head, "repo": map[string]string{"clone_url": cloneURL}},
					})
					return
				}
			}
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/repos/"+owner+"/"+repo+"/compare/"):
			fmt.Fprint(w, `{"status":"identical"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	base = srv.URL
	return srv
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
		prs = append(prs, reviewFakePR{Number: n, CreatedAt: row.Cells[col["created_at"]].Value, Draft: draft})
	}

	srv := newReviewFakeGitHub(owner, repo, head, cloneURL, prs)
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
