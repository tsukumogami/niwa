package clidoc

// The reason words an unknown event in the wake log carries: why the wake
// pass couldn't decide a checks item of a session's koto wait. They are a
// closed set of their own, apart from the refusal reasons, though
// config-unreadable is spelt the same as one. Adding a word here without
// adding it to the "Wake unknown reasons" table of
// docs/guides/program-results.md fails the page test.
const (
	WakeUnknownRefInvalid           = "ref-invalid"
	WakeUnknownRepoOutsideWorkspace = "repo-outside-workspace"
	WakeUnknownConfigUnreadable     = "config-unreadable"
	WakeUnknownNoToken              = "no-token"
	WakeUnknownRateLimited          = "rate-limited"
	WakeUnknownForbidden            = "forbidden"
	WakeUnknownNotFound             = "not-found"
	WakeUnknownServerError          = "server-error"
	WakeUnknownTimeout              = "timeout"
	WakeUnknownResponseUnreadable   = "response-unreadable"
	WakeUnknownCheckNotListed       = "check-not-listed"
	WakeUnknownReadLimit            = "read-limit"
	WakeUnknownSpacingUnavailable   = "spacing-unavailable"
)

var wakeUnknownReasons = []Reason{
	{WakeUnknownRefInvalid, "The item's ref isn't exactly https://github.com/<owner>/<repo>/pull/<n>"},
	{WakeUnknownRepoOutsideWorkspace, "The pull request's repository isn't one the session's workspace declares"},
	{WakeUnknownConfigUnreadable, "The session's workspace configuration can't be read, so its repositories can't be told"},
	{WakeUnknownNoToken, "No GitHub token could be found on the host"},
	{WakeUnknownRateLimited, "The forge's rate limit was reached, or the last answer left under 20% of it before its reset"},
	{WakeUnknownForbidden, "The forge refused the read: a 401, a 403 that isn't a rate limit, or another 4xx"},
	{WakeUnknownNotFound, "The forge answered 404 or 422 for the pull request or its head"},
	{WakeUnknownServerError, "The forge answered 5xx, or the request failed before an answer"},
	{WakeUnknownTimeout, "A request passed its 10 seconds, or the pass's 60-second budget was spent"},
	{WakeUnknownResponseUnreadable, "An answer was over 8 MiB, didn't parse, or lacked what the read needs"},
	{WakeUnknownCheckNotListed, "A check the item names isn't listed by the check runs, the jobs or the combined status, or the item names none"},
	{WakeUnknownReadLimit, "The pass had already read 10 pull requests or made its 30 GitHub requests, or ran out of requests part way through this pull request's read"},
	{WakeUnknownSpacingUnavailable, "The pass couldn't keep its forge reads spaced, so it made no GitHub request: the forge stamp is there and can't be read, it can't be written, or this host's files can't be locked"},
}

// WakeUnknownReasons returns every unknown reason word with its meaning, in
// the order the reference page lists them.
func WakeUnknownReasons() []Reason {
	return append([]Reason(nil), wakeUnknownReasons...)
}
