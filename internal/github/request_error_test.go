package github

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// repoCalls are the calls whose address holds a repository's name.
func repoCalls(c *APIClient, repo string) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"HeadCommit":     func(ctx context.Context) error { _, _, _, err := c.HeadCommit(ctx, "o", repo, "", ""); return err },
		"FetchTarball":   func(ctx context.Context) error { _, _, _, _, err := c.FetchTarball(ctx, "o", repo, "", ""); return err },
		"GetRepo":        func(ctx context.Context) error { _, err := c.GetRepo(ctx, "o", repo); return err },
		"CompareCommits": func(ctx context.Context) error { _, err := c.CompareCommits(ctx, "o", repo, "a", "b"); return err },
		"RepoForkInfo":   func(ctx context.Context) error { _, _, err := c.RepoForkInfo(ctx, "o", repo); return err },
		"GetRepoDefault": func(ctx context.Context) error { _, err := c.GetRepoDefault(ctx, "o", repo); return err },
	}
}

func TestARequestErrorShowsTheAddressWithoutItsQuery(t *testing.T) {
	cause := errors.New("no route")
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: failingTransport{cause}}}
	for _, repo := range []string{"r?token=made-up", "r#made-up"} {
		for name, call := range repoCalls(c, repo) {
			err := call(context.Background())
			if err == nil {
				t.Fatalf("%s succeeded", name)
			}
			if text := err.Error(); !strings.Contains(text, "https://host.invalid/repos/o/r") || !strings.HasSuffix(text, ": no route") || strings.Contains(text, "made-up") {
				t.Errorf("%s of %q: the error is %q, want the address without its query", name, repo, text)
			}
			if !errors.Is(err, cause) {
				t.Errorf("%s: errors.Is doesn't find the cause", name)
			}
		}
	}
	for name, call := range repoCalls(c, "r%zz?made-up\x7f") {
		if strings.HasPrefix(name, "RepoForkInfo") || strings.HasPrefix(name, "GetRepoDefault") {
			continue // these two escape the name
		}
		if err := call(context.Background()); err == nil || !strings.HasSuffix(err.Error(), "request: the request's address can't be read as a URL") {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}

func TestARequestErrorForAPlainAddressIsTheClientsOwn(t *testing.T) {
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: failingTransport{errors.New("no route")}}}
	_, _, _, err := c.HeadCommit(context.Background(), "o", "r", "v1", "")
	if want := `github: HeadCommit request failed: Get "https://host.invalid/repos/o/r/commits/v1": no route`; err == nil || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
}

func TestARequestErrorKeepsWhatCallersLookFor(t *testing.T) {
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: failingTransport{&net.OpError{Op: "dial", Err: context.DeadlineExceeded}}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range repoCalls(c, "r?token=made-up") {
		err := call(context.Background())
		var timeout net.Error
		if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Errorf("%s: %v isn't found to be a timeout", name, err)
		}
		var ue *url.Error
		if !errors.As(err, &ue) {
			t.Errorf("%s: errors.As finds no *url.Error in %v", name, err)
		}
	}
	c.HTTPClient = &http.Client{Transport: ctxTransport{}}
	for name, call := range repoCalls(c, "r?token=made-up") {
		if err := call(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v isn't found to be canceled", name, err)
		}
	}
}

type ctxTransport struct{}

func (ctxTransport) RoundTrip(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() }

func TestARequestErrorLeavesOutAnAddressWithALoginInTheOwner(t *testing.T) {
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: failingTransport{errors.New("no route")}}}
	for _, owner := range []string{"app:made-up-pw@host", "made-up-token@host"} {
		_, _, _, err := c.HeadCommit(context.Background(), owner, "r", "v1", "")
		if err == nil || err.Error() != "github: HeadCommit request failed: Get: no route" {
			t.Errorf("the error is %v", err)
		}
	}
}

func TestAGetRepoStatusNamesTheRepositoryWithoutItsQuery(t *testing.T) {
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: statusTransport(404)}}
	_, err := c.GetRepo(context.Background(), "o", "r?token=made-up")
	if err == nil || err.Error() != "github: GetRepo returned 404 for o/r" {
		t.Errorf("the error is %v", err)
	}
}

type statusTransport int

func (s statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(s), Body: http.NoBody, Header: http.Header{}, Request: r}, nil
}

func TestARequestErrorNamesTheAddressVariable(t *testing.T) {
	t.Setenv("NIWA_GITHUB_API_URL", "https://host.invalid/made-up")
	c := NewAPIClient("")
	c.HTTPClient = &http.Client{Transport: failingTransport{errors.New("no route")}}
	_, _, _, err := c.HeadCommit(context.Background(), "o", "r", "v1", "")
	if want := `github: HeadCommit request failed: Get "$NIWA_GITHUB_API_URL/repos/o/r/commits/v1": no route`; err == nil || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
}

func TestAStatusNamesTheOrgWithoutALogin(t *testing.T) {
	c := &APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: notFound{}}}
	_, err := c.ListRepos(context.Background(), "https://made-up-user:made-up-pw@host.invalid/org")
	if want := `GitHub API returned status 404 for org "https://host.invalid/org"`; err == nil || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
}

type notFound struct{}

func (notFound) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
}
