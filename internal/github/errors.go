package github

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/tsukumogami/niwa/internal/shownurl"
)

// StatusError carries a non-2xx HTTP status from GitHub API calls in a
// way that callers can recover via errors.As. The Message field holds
// the exact wrapped text each call site would have produced today, so
// the type can be introduced without changing user-visible error text.
//
// Each construction site precomputes the message so Error() stays
// trivial (no need to switch on Method+StatusCode here). The
// StatusCode field lets classifiers branch on 401/403/404 without
// re-parsing the message string.
type StatusError struct {
	StatusCode int
	Message    string
	URL        string
	// Refusal is what the answer refused. Only the pull request and
	// repository reads in pulls.go set it.
	Refusal Refusal
}

// Error returns the precomputed Message verbatim. Construction sites
// own the wording so callers can preserve byte-for-byte compatibility
// with prior fmt.Errorf-based formatting.
func (e *StatusError) Error() string { return e.Message }

// requestError is err, from making or sending a request, with the request's
// address as a message shows it: a repository's name read from a configured URL
// can hold the URL's query. The *url.Error stays in the chain, so errors.Is and
// errors.As find what they'd find in err.
func requestError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	return &shownRequestError{ue}
}

type shownRequestError struct{ err *url.Error }

func (e *shownRequestError) Error() string {
	if e.err.Op == "parse" {
		// What a parser says holds a part of the address.
		return "the request's address can't be read as a URL"
	}
	shown, ok := shownurl.Show(e.err.URL)
	if !ok || strings.Contains(shown, "@") {
		// An owner's name read from a configured source can hold a login.
		return fmt.Sprintf("%s: %v", e.err.Op, e.err.Err)
	}
	// A name escaped into the path holds the ? as %3F and the # as %23.
	shown, _, _ = strings.Cut(shown, "%3F")
	shown, _, _ = strings.Cut(shown, "%23")
	if base := os.Getenv(apiURLEnv); base != "" && strings.HasPrefix(shown, base) {
		shown = "$" + apiURLEnv + shown[len(base):]
	}
	return fmt.Sprintf("%s %q: %v", e.err.Op, shown, e.err.Err)
}

func (e *shownRequestError) Unwrap() error { return e.err }
