//go:build niwa_functional

package testhook

import "os"

// RemovalGitHubAPIURL returns the GitHub API base the removal path's
// pull-request checks ask instead of GitHub's own: only in the test build,
// and only while NIWA_GITHUB_API_URL names one. The functional suite's fake
// forge answers there.
func RemovalGitHubAPIURL() string { return os.Getenv("NIWA_GITHUB_API_URL") }
