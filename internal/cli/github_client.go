package cli

import (
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	sourcepkg "github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// newSourceFetcher returns the client a fetch of src uses. A source that
// isn't on GitHub is cloned with git and asks the client nothing, so an
// address the check refuses gives it no client instead of an error.
func newSourceFetcher(src sourcepkg.Source) (workspace.FetchClient, error) {
	client, err := githubclient.New(provision.GitHubToken)
	if err != nil {
		if !src.IsGitHub() {
			return nil, nil
		}
		return nil, err
	}
	return client, nil
}
