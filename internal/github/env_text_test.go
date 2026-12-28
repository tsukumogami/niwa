package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/childoutput"
)

type answered func(*http.Request) (*http.Response, error)

func (f answered) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type breaksOff struct{}

func (breaksOff) Read([]byte) (int, error) { return 0, errors.New("read planted-host: reset") }

// Each request's error is what it always was, and with childoutput's mark it
// names the variable instead of the address.
func TestRequestErrorsKeepTheAddressApart(t *testing.T) {
	refused := answered(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") })
	breaks := answered(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(breaksOff{})}, nil
	})
	const base, bad = "https://planted-host/planted-path", "https://planted-host:planted-port"
	list := func(ctx context.Context, c *APIClient) error { _, err := c.ListRepos(ctx, "org"); return err }
	head := func(ctx context.Context, c *APIClient) error {
		_, _, _, err := c.HeadCommit(ctx, "o", "r", "main", "")
		return err
	}
	fetch := func(ctx context.Context, c *APIClient) error {
		body, _, _, _, err := c.FetchTarball(ctx, "o", "r", "main", "")
		if err == nil {
			defer body.Close()
			_, err = io.ReadAll(body)
		}
		return err
	}
	for _, c := range []struct {
		name  string
		ask   func(context.Context, *APIClient) error
		base  string
		via   answered
		today string
	}{
		{"list, refused", list, base, refused, `querying GitHub: Get "https://planted-host/planted-path/orgs/org/repos?per_page=100&page=1": no route`},
		{"list, no address", list, bad, refused, `creating request: parse "https://planted-host:planted-port/orgs/org/repos?per_page=100&page=1": invalid port ":planted-port" after host`},
		{"head, refused", head, base, refused, `github: HeadCommit request failed: Get "https://planted-host/planted-path/repos/o/r/commits/main": no route`},
		{"head, no address", head, bad, refused, `github: building HeadCommit request: parse "https://planted-host:planted-port/repos/o/r/commits/main": invalid port ":planted-port" after host`},
		{"head, broken off", head, base, breaks, `github: reading HeadCommit body: read planted-host: reset`},
		{"fetch, refused", fetch, base, refused, `github: FetchTarball request failed: Get "https://planted-host/planted-path/repos/o/r/tarball/main": no route`},
		{"fetch, no address", fetch, bad, refused, `github: building FetchTarball request: parse "https://planted-host:planted-port/repos/o/r/tarball/main": invalid port ":planted-port" after host`},
		{"fetch, broken off", fetch, base, breaks, `read planted-host: reset`},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := &APIClient{HTTPClient: &http.Client{Transport: c.via}, BaseURL: c.base}
			if err := c.ask(t.Context(), client); err == nil || err.Error() != c.today {
				t.Errorf("without the mark it's\n%v, want\n%s", err, c.today)
			}
			err := c.ask(childoutput.Apart(t.Context()), client)
			if err == nil || !strings.Contains(err.Error(), "the server NIWA_GITHUB_API_URL names") {
				t.Fatalf("it doesn't name the variable: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), "planted") {
					t.Errorf("it shows the address: %v", e)
				}
			}
		})
	}
}
