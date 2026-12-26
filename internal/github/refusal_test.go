package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRefusals_AreToldApart(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		want    Refusal
		stops   bool
	}{
		{name: "primary limit", status: 403, headers: map[string]string{"X-RateLimit-Remaining": "0"},
			body: `{"message": "API rate limit exceeded for user ID 1."}`, want: RefusalRateLimit, stops: true},
		{name: "429 with nothing else", status: 429, want: RefusalRateLimit, stops: true},
		{name: "secondary limit with only Retry-After", status: 403,
			headers: map[string]string{"X-RateLimit-Remaining": "4321", "Retry-After": "60"},
			body:    `{"message": "Forbidden"}`, want: RefusalRateLimit, stops: true},
		{name: "secondary limit with only the message", status: 403,
			headers: map[string]string{"X-RateLimit-Remaining": "4321"},
			body:    `{"message": "You have exceeded a secondary rate limit. Please wait a few minutes."}`, want: RefusalRateLimit, stops: true},
		{name: "abuse detection", status: 403,
			body: `{"message": "You have triggered an abuse detection mechanism."}`, want: RefusalRateLimit, stops: true},
		{name: "bad credentials", status: 401, body: `{"message": "Bad credentials"}`, want: RefusalCredentials, stops: true},
		{name: "too many bad logins", status: 403,
			body: `{"message": "Maximum number of login attempts exceeded. Please try again later."}`, want: RefusalCredentials, stops: true},
		{name: "one repository", status: 403, headers: map[string]string{"X-RateLimit-Remaining": "4321"},
			body: `{"message": "Resource not accessible by personal access token"}`, want: RefusalRepository},
		{name: "one organization", status: 403,
			body: `{"message": "Resource protected by organization SAML enforcement."}`, want: RefusalRepository},
		{name: "a 403 that can't be placed", status: 403, body: "<html>no</html>", want: RefusalRepository},
		{name: "not found", status: 404, headers: map[string]string{"X-RateLimit-Remaining": "0"},
			body: `{"message": "Not Found"}`, want: RefusalNotFound},
		{name: "server error", status: 502, want: RefusalNone},
	}
	reads := map[string]struct {
		call func(*APIClient) error
		text string
	}{
		"RepoForkInfo": {
			func(c *APIClient) error {
				_, _, err := c.RepoForkInfo(context.Background(), "acme", "widget")
				return err
			},
			"GitHub repository GET returned status ",
		},
		"ListPullsByHead": {
			func(c *APIClient) error {
				_, err := c.ListPullsByHead(context.Background(), "acme", "widget", "acme", "feat-x")
				return err
			},
			"GitHub pull request list returned status ",
		},
		"ListPullsByCommit": {
			func(c *APIClient) error {
				_, err := c.ListPullsByCommit(context.Background(), "acme", "widget", "0123456789abcdef0123456789abcdef01234567")
				return err
			},
			"GitHub list of a commit's pull requests returned status ",
		},
	}
	for _, tc := range cases {
		for name, read := range reads {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					for k, v := range tc.headers {
						w.Header().Set(k, v)
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				c := NewAPIClient("test-token")
				c.BaseURL = srv.URL

				err := read.call(c)
				var se *StatusError
				if !errors.As(err, &se) {
					t.Fatalf("error %v is no StatusError", err)
				}
				if se.Refusal != tc.want || se.Refusal.StopsEverything() != tc.stops {
					t.Errorf("refusal %d, stops everything %t; want %d, %t", se.Refusal, se.Refusal.StopsEverything(), tc.want, tc.stops)
				}
				// The text is what it was before the refusals were typed.
				if want := read.text + httpStatusDigits(tc.status); err.Error() != want {
					t.Errorf("text %q, want %q", err, want)
				}
			})
		}
	}
}

func httpStatusDigits(code int) string {
	return string([]byte{byte('0' + code/100), byte('0' + code/10%10), byte('0' + code%10)})
}
