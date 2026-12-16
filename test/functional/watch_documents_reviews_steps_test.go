package functional

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Steps that put review-requested pull requests behind the fake document
// forge, so one pass can meet both sources: the forge keeps answering the
// login, the default branch's tip and the document reads, and passes the
// review search, each PR's head and the head comparison to the review fake
// the staging-control scenarios use. The forge counts the review searches it
// passed on, so a scenario can show a pass never asked for reviews.

// docForgeReview is the review fake mounted behind one scenario's forge.
type docForgeReview struct {
	proxy    *httputil.ReverseProxy
	mu       sync.Mutex
	searches int
}

var (
	docForgeReviewsMu sync.Mutex
	docForgeReviews   = map[*docForgeServer]*docForgeReview{}
)

func registerWatchDocumentReviewSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the fake document forge also requests my review on "([^"]*)" PRs:$`, theFakeDocumentForgeAlsoRequestsMyReviewOn)
	ctx.Step(`^(\d+) review sessions? (?:was|were) staged$`, reviewSessionsWereStaged)
	ctx.Step(`^the fake document forge received no review search$`, theFakeDocumentForgeReceivedNoReviewSearch)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		s := getState(ctx)
		docForgesMu.Lock()
		f := docForges[s]
		docForgesMu.Unlock()
		if f != nil {
			docForgeReviewsMu.Lock()
			delete(docForgeReviews, f)
			docForgeReviewsMu.Unlock()
		}
		return ctx, err
	})
}

// theFakeDocumentForgeAlsoRequestsMyReviewOn starts the review fake for the
// table's PRs and mounts it behind the forge. The review fake's own step
// points niwa at the review fake; the forge's address is put back, so the
// pass keeps reaching both sources through the forge.
func theFakeDocumentForgeAlsoRequestsMyReviewOn(ctx context.Context, ownerRepo string, table *godog.Table) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	docForgesMu.Lock()
	f := docForges[s]
	docForgesMu.Unlock()
	if f == nil {
		return ctx, fmt.Errorf("a fake document forge must be set up first")
	}
	forgeURL := s.envOverrides["NIWA_GITHUB_API_URL"]
	ctx, err := aFakeGitHubRequestsMyReviewOn(ctx, ownerRepo, table)
	if err != nil {
		return ctx, err
	}
	reviewURL, err := url.Parse(s.envOverrides["NIWA_GITHUB_API_URL"])
	if err != nil {
		return ctx, err
	}
	s.envOverrides["NIWA_GITHUB_API_URL"] = forgeURL
	docForgeReviewsMu.Lock()
	docForgeReviews[f] = &docForgeReview{proxy: httputil.NewSingleHostReverseProxy(reviewURL)}
	docForgeReviewsMu.Unlock()
	return ctx, nil
}

// serveReview passes a review request to the mounted review fake and reports
// whether it did: the review search, a PR's head and a head comparison. With
// no review fake mounted it passes nothing, and the forge answers as before.
func (f *docForgeServer) serveReview(w http.ResponseWriter, r *http.Request) bool {
	docForgeReviewsMu.Lock()
	rv := docForgeReviews[f]
	docForgeReviewsMu.Unlock()
	if rv == nil || r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	switch {
	case p == "/search/issues":
		rv.mu.Lock()
		rv.searches++
		rv.mu.Unlock()
	case strings.HasPrefix(p, "/repos/") && (strings.Contains(p, "/pulls/") || strings.Contains(p, "/compare/")):
	default:
		return false
	}
	rv.proxy.ServeHTTP(w, r)
	return true
}

// reviewSessionsWereStaged counts the workspace's staged review records: every
// staged record that isn't a document's.
func reviewSessionsWereStaged(ctx context.Context, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	handles, err := watch.ListStagedHandles(s.workspaceRoot)
	if err != nil {
		return err
	}
	var got []string
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(s.workspaceRoot, h)
		if err != nil {
			return fmt.Errorf("loading staged record %s: %w", h, err)
		}
		if !rec.IsDocument() {
			got = append(got, fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number))
		}
	}
	if len(got) != want {
		if want == 0 {
			return fmt.Errorf("the pass still stages a review session for %s, want none\nstdout:\n%s\nstderr:\n%s", strings.Join(got, ", "), s.stdout, s.stderr)
		}
		return fmt.Errorf("%d review sessions staged (%s), want %d\nstdout:\n%s\nstderr:\n%s", len(got), strings.Join(got, ", "), want, s.stdout, s.stderr)
	}
	return nil
}

func theFakeDocumentForgeReceivedNoReviewSearch(ctx context.Context) error {
	s := getState(ctx)
	docForgesMu.Lock()
	f := docForges[s]
	docForgesMu.Unlock()
	if f == nil {
		return fmt.Errorf("no fake document forge")
	}
	docForgeReviewsMu.Lock()
	rv := docForgeReviews[f]
	docForgeReviewsMu.Unlock()
	if rv == nil {
		return fmt.Errorf("no review fake behind the forge")
	}
	rv.mu.Lock()
	defer rv.mu.Unlock()
	if rv.searches != 0 {
		return fmt.Errorf("the pass searched for review requests %d time(s), want none", rv.searches)
	}
	return nil
}
