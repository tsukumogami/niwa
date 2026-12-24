package github

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Refusal says what a failed GitHub answer refused, so a caller asking many
// questions knows whether the next one can still be answered. Only
// RefusalRateLimit and RefusalCredentials say no to every question; the
// others are about the one repository asked for.
type Refusal int

const (
	// RefusalNone is an answer that refused nothing (a 5xx, say), or a
	// StatusError whose call site doesn't tell refusals apart.
	RefusalNone Refusal = iota
	// RefusalRateLimit is a primary or secondary rate limit.
	RefusalRateLimit
	// RefusalCredentials is a login GitHub doesn't take.
	RefusalCredentials
	// RefusalRepository is a login that is good but may not read this
	// repository, and every 403 that can't be placed.
	RefusalRepository
	// RefusalNotFound is a 404: no such repository, or one this login may
	// not know about.
	RefusalNotFound
)

// StopsEverything reports whether every further request would be refused the
// same way.
func (r Refusal) StopsEverything() bool {
	return r == RefusalRateLimit || r == RefusalCredentials
}

// maxRefusalBody caps how much of a refusal's body is read for its message.
const maxRefusalBody = 64 << 10

// refusalOf places a non-2xx answer. GitHub sends its rate limits as 429 or
// as 403, and a secondary limit's 403 can carry X-RateLimit-Remaining above
// 0, so a 403 is a rate limit when any one of the remaining count, Retry-After
// or the message says so. The body's message is only matched, never kept.
func refusalOf(resp *http.Response) Refusal {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return RefusalRateLimit
	case http.StatusUnauthorized:
		return RefusalCredentials
	case http.StatusNotFound:
		return RefusalNotFound
	case http.StatusForbidden:
	default:
		return RefusalNone
	}
	if strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0" || resp.Header.Get("Retry-After") != "" {
		return RefusalRateLimit
	}
	var body struct {
		Message string `json:"message"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusalBody))
	if json.Unmarshal(data, &body) != nil {
		return RefusalRepository
	}
	msg := strings.ToLower(body.Message)
	switch {
	case strings.Contains(msg, "rate limit"), strings.Contains(msg, "abuse detection"):
		return RefusalRateLimit
	case strings.Contains(msg, "login attempts exceeded"):
		// What GitHub answers, for a while, to a good login too after
		// several bad ones.
		return RefusalCredentials
	}
	return RefusalRepository
}
