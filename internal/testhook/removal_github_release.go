//go:build !niwa_functional

package testhook

// RemovalGitHubAPIURL returns "": a release build's removal path asks only
// GitHub's own API.
func RemovalGitHubAPIURL() string { return "" }
