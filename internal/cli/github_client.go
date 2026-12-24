package cli

import (
	"fmt"
	"net"
	"net/url"
	"os"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	sourcepkg "github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// gitHubAPIURLEnv names the server niwa's GitHub requests go to in place of
// GitHub's own API.
const gitHubAPIURLEnv = "NIWA_GITHUB_API_URL"

// releaseAPIURLLoopbackHTTP reports whether a plain-http loopback
// NIWA_GITHUB_API_URL is accepted: true only in niwa's test build, whose
// fake forge answers there. It holds for release add and for every client
// newGitHubClient makes. A variable so a test can turn it on or off.
var releaseAPIURLLoopbackHTTP = testhook.ReleaseAPIURLAcceptsLoopbackHTTP

// checkedGitHubAPIURL returns NIWA_GITHUB_API_URL, "" when it is unset
// (GitHub's own API). A set value must pass the check niwa watch makes on the
// same variable (watch.CheckEndpointValue): an https URL naming a host, with
// no user, password, query, fragment or control character. The error names
// the variable and the reason, never the value, which can hold a password.
//
// It is the one place a command checks the variable: newGitHubClient and
// release add both go through it, so their rules can't drift apart.
func checkedGitHubAPIURL() (string, error) {
	v := os.Getenv(gitHubAPIURLEnv)
	if v == "" {
		return "", nil
	}
	err := watch.CheckEndpointValue(gitHubAPIURLEnv, v)
	if err == nil || (releaseAPIURLLoopbackHTTP() && loopbackHTTPURL(v)) {
		return v, nil
	}
	return "", err
}

// loopbackHTTPURL reports whether v is a plain-http URL on a loopback
// address that passes every other rule of watch's check: it is checked again
// with https in http's place, so the two can't differ in anything else.
func loopbackHTTPURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	return watch.CheckEndpointValue(gitHubAPIURLEnv, "https"+v[len("http"):]) == nil
}

// gitHubAPIURLError is a command's refusal to build a GitHub client for a
// NIWA_GITHUB_API_URL that fails the check. Its text never holds the value.
type gitHubAPIURLError struct{ err error }

func (e *gitHubAPIURLError) Error() string {
	return fmt.Sprintf("%v, so niwa sent it no request; correct it, or unset it to use GitHub's own API", e.err)
}

func (e *gitHubAPIURLError) Unwrap() error { return e.err }

// RefusalReason is the word a --json refusal carries.
func (e *gitHubAPIURLError) RefusalReason() string { return clidoc.ReasonGitHubAPIURLInvalid }

// checkGitHubAPIURL refuses a NIWA_GITHUB_API_URL newGitHubClient would
// refuse. A command that makes something before it needs the client calls it
// first, on the paths that go on to build one, so a refusal leaves nothing
// behind.
func checkGitHubAPIURL() error {
	if _, err := checkedGitHubAPIURL(); err != nil {
		return &gitHubAPIURLError{err: err}
	}
	return nil
}

// newGitHubClient returns the GitHub client a command sends its token with,
// or a *gitHubAPIURLError when NIWA_GITHUB_API_URL is set to an address that
// fails the check. token is asked for only once the address has passed.
//
// Every command builds its client here. The callers that don't are listed,
// each with its reason, in TestGitHubClientsAreBuiltInOnePlace.
func newGitHubClient(token func() string) (*github.APIClient, error) {
	if err := checkGitHubAPIURL(); err != nil {
		return nil, err
	}
	return github.NewAPIClient(token()), nil
}

// newSourceFetcher returns the client a fetch of src uses. A source that
// isn't on GitHub is cloned with git and asks the client nothing, so an
// address the check refuses gives it no client instead of an error.
func newSourceFetcher(src sourcepkg.Source) (workspace.FetchClient, error) {
	client, err := newGitHubClient(resolveGitHubToken)
	if err != nil {
		if !src.IsGitHub() {
			return nil, nil
		}
		return nil, err
	}
	return client, nil
}
