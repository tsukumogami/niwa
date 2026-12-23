package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// TestRemovalForgesAskGitHubWhateverTheOverride checks that, as a release
// build runs them, the two pull-request checks a removal makes (the destroy
// scan's and the worktree branch proof's) ask GitHub's own API even when
// NIWA_GITHUB_API_URL names another host, while release add, which a person
// runs and which records the override on the release, still reads it.
func TestRemovalForgesAskGitHubWhateverTheOverride(t *testing.T) {
	saved := removalpass.RemovalAPIURL
	removalpass.RemovalAPIURL = testhook.RemovalGitHubAPIURL
	t.Cleanup(func() { removalpass.RemovalAPIURL = saved })
	const planted = "https://planted.example/api"
	t.Setenv("NIWA_GITHUB_API_URL", planted)
	token := func() string { return "" }

	if got := removalpass.NewDestroyForge(token).(*removalpass.GithubForge).Api().BaseURL; got != github.DefaultAPIURL {
		t.Errorf("destroy scan forge asks %q, want %q", got, github.DefaultAPIURL)
	}
	if got := worktreeProofForge(token).(*githubReleaseForge).api().BaseURL; got != github.DefaultAPIURL {
		t.Errorf("worktree branch proof forge asks %q, want %q", got, github.DefaultAPIURL)
	}
	if got := releaseForge(token).(*githubReleaseForge).api().BaseURL; got != planted {
		t.Errorf("release add's forge asks %q, want the override %q", got, planted)
	}
}

// TestRemovalForgesFollowTheTestHook checks the seam the cli tests use: with
// removalpass.RemovalAPIURL naming a fake, both removal checks ask it.
func TestRemovalForgesFollowTheTestHook(t *testing.T) {
	saved := removalpass.RemovalAPIURL
	removalpass.RemovalAPIURL = func() string { return "http://127.0.0.1:1/fake" }
	t.Cleanup(func() { removalpass.RemovalAPIURL = saved })
	t.Setenv("NIWA_GITHUB_API_URL", "")
	token := func() string { return "" }
	if got := removalpass.NewDestroyForge(token).(*removalpass.GithubForge).Api().BaseURL; got != "http://127.0.0.1:1/fake" {
		t.Errorf("destroy scan forge asks %q, want the hook's fake", got)
	}
	if got := worktreeProofForge(token).(*githubReleaseForge).api().BaseURL; got != "http://127.0.0.1:1/fake" {
		t.Errorf("worktree branch proof forge asks %q, want the hook's fake", got)
	}
}
