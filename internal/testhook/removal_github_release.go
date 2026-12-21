//go:build !niwa_functional

package testhook

import "os"

// RemovalGitHubAPIURL is a stub for the failing test: it still reads the
// override in a release build.
func RemovalGitHubAPIURL() string { return os.Getenv("NIWA_GITHUB_API_URL") }
