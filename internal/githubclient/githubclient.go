// Package githubclient builds the GitHub clients niwa sends a person's token
// with, once the address they go to has passed niwa's check.
package githubclient

import (
	"fmt"
	"net"
	"net/url"
	"os"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/watch"
)

// apiURLEnv names the server niwa's GitHub requests go to in place of
// GitHub's own API.
const apiURLEnv = "NIWA_GITHUB_API_URL"

// LoopbackHTTP reports whether a plain-http loopback NIWA_GITHUB_API_URL is
// accepted: true only in niwa's test build, whose fake forge answers there.
// It holds for release add and for every client New makes. A variable so a
// test can turn it on or off.
var LoopbackHTTP = testhook.ReleaseAPIURLAcceptsLoopbackHTTP

// APIURL returns NIWA_GITHUB_API_URL, "" when it is unset (GitHub's own API).
// A set value must pass the check niwa watch makes on the same variable
// (watch.CheckEndpointValue): an https URL naming a host, with no user,
// password, query, fragment or control character. The error names the
// variable and the reason, never the value, which can hold a password.
//
// New and release add both go through it, so their rules can't drift apart. A
// scheduled niwa watch pass and niwa watch schedule call watch's check
// themselves.
func APIURL() (string, error) {
	v := os.Getenv(apiURLEnv)
	if v == "" {
		return "", nil
	}
	err := watch.CheckEndpointValue(apiURLEnv, v)
	if err == nil || (LoopbackHTTP() && loopbackHTTPURL(v)) {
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
	return watch.CheckEndpointValue(apiURLEnv, "https"+v[len("http"):]) == nil
}

// Check refuses a NIWA_GITHUB_API_URL New would refuse. A command that makes
// something before it needs the client calls it first, on the paths that go on
// to build one, so a refusal leaves nothing behind. The error carries no
// reason word: dispatch, resume, workspace make and workspace retry add
// clidoc.ReasonGitHubAPIURLInvalid to their own refusals. Its text never holds
// the value.
func Check() error {
	if _, err := APIURL(); err != nil {
		return fmt.Errorf("%w, so niwa sent it no request; correct it, or unset it to use GitHub's own API", err)
	}
	return nil
}

// New returns the GitHub client a command sends its token with, or Check's
// error when NIWA_GITHUB_API_URL is set to an address that fails the check.
// token is asked for only once the address has passed.
//
// Every command builds its client here. The callers that don't are listed,
// each with its reason, in internal/cli's TestGitHubClientsAreBuiltInOnePlace.
func New(token func() string) (*github.APIClient, error) {
	if err := Check(); err != nil {
		return nil, err
	}
	return github.NewAPIClient(token()), nil
}
