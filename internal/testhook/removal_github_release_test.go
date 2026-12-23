//go:build !niwa_functional

package testhook

import "testing"

// TestRelease_RemovalGitHubAPIURLIsEmpty checks the untagged build never
// points the removal path's pull-request checks away from GitHub, whatever
// the environment says.
func TestRelease_RemovalGitHubAPIURLIsEmpty(t *testing.T) {
	t.Setenv("NIWA_GITHUB_API_URL", "https://planted.example/api")
	if got := RemovalGitHubAPIURL(); got != "" {
		t.Fatalf("RemovalGitHubAPIURL() = %q in a release build", got)
	}
}
