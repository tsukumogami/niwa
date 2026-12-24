package cli

import (
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	sourcepkg "github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// checkGitHubAPIURL refuses a NIWA_GITHUB_API_URL newGitHubClient would
// refuse. A command that makes something before it needs the client calls it
// first, on the paths that go on to build one, so a refusal leaves nothing
// behind. The error carries no reason word: dispatch, resume, workspace make
// and workspace retry add clidoc.ReasonGitHubAPIURLInvalid to their own
// refusals. Its text never holds the value.
func checkGitHubAPIURL() error { return githubclient.Check() }

// newGitHubClient returns the GitHub client a command sends its token with,
// or checkGitHubAPIURL's error (githubclient.New).
func newGitHubClient(token func() string) (*github.APIClient, error) {
	return githubclient.New(token)
}

// newSourceFetcher returns the client a fetch of src uses. A source that
// isn't on GitHub is cloned with git and asks the client nothing, so an
// address the check refuses gives it no client instead of an error.
func newSourceFetcher(src sourcepkg.Source) (workspace.FetchClient, error) {
	client, err := newGitHubClient(provision.GitHubToken)
	if err != nil {
		if !src.IsGitHub() {
			return nil, nil
		}
		return nil, err
	}
	return client, nil
}
