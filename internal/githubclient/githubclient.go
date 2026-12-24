// Package githubclient builds the GitHub clients niwa sends a person's token
// with, for the commands and for the Go library, and decides which server the
// token may go to. A few callers build their own client; New names the list.
package githubclient

import (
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

// AddressError refuses the address NIWA_GITHUB_API_URL holds. Its text never
// holds the value. It carries no reason word: a caller that has one to give
// adds clidoc.ReasonGitHubAPIURLInvalid.
type AddressError struct{ err error }

func (e *AddressError) Error() string {
	return e.err.Error() + ", so niwa sent it no request; correct it, or unset it to use GitHub's own API"
}

// Unwrap returns what is wrong with the address.
func (e *AddressError) Unwrap() error { return e.err }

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

// Check refuses, with an *AddressError, a NIWA_GITHUB_API_URL New would
// refuse. A caller that makes something before it needs the client calls it
// first, on the paths that go on to build one, so a refusal leaves nothing
// behind.
func Check() error {
	if _, err := APIURL(); err != nil {
		return &AddressError{err}
	}
	return nil
}

// New returns the GitHub client niwa sends a token with, or Check's error.
// token is asked for only once the address has passed. The client goes to the
// address that was checked, even if the variable changes in the meantime, as a
// program that uses the library can make it do.
//
// Every other caller that builds a client is listed, with its reason, in
// internal/cli's TestGitHubClientsAreBuiltInOnePlace.
func New(token func() string) (*github.APIClient, error) {
	address, err := APIURL()
	if err != nil {
		return nil, &AddressError{err}
	}
	if address == "" {
		address = github.DefaultAPIURL
	}
	c := github.NewAPIClient(token())
	c.BaseURL = address
	return c, nil
}
