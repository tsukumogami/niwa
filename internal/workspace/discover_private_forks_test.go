package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
)

// privateForkName is a made-up name with the shape of a temporary private
// fork's.
const privateForkName = "widget-ghsa-23cf-gh9j-mpqr"

// listedNames discovers testorg, which lists repos, and returns the names
// kept.
func listedNames(t *testing.T, repos []github.Repo, source config.SourceConfig) ([]string, error) {
	t.Helper()
	source.Org = "testorg"
	applier := NewApplier(&mockGitHubClient{repos: map[string][]github.Repo{"testorg": repos}})
	kept, err := applier.discoverAllRepos(context.Background(), []config.SourceConfig{source})
	var names []string
	for _, r := range kept {
		names = append(names, r.Name)
	}
	return names, err
}

// Temporary private forks don't count toward max_repos; every other
// repository still does.
func TestDiscoverRepos_PrivateForksAreNotCounted(t *testing.T) {
	repos := []github.Repo{
		{Name: "widget", Visibility: "public"},
		{Name: privateForkName, Visibility: "private", Private: true},
		{Name: "gadget", Visibility: "private", Private: true},
		{Name: "gadget-ghsa-vwxc-2345-6789", Visibility: "private", Private: true},
	}
	names, err := listedNames(t, repos, config.SourceConfig{MaxRepos: 2})
	if err != nil {
		t.Fatalf("temporary private forks counted toward max_repos: %v", err)
	}
	if want := []string{"widget", "gadget"}; !slices.Equal(names, want) {
		t.Errorf("listed %v, want %v without the temporary private forks", names, want)
	}

	_, err = listedNames(t, repos, config.SourceConfig{MaxRepos: 1})
	if err == nil || !strings.Contains(err.Error(), "has 2 repos, which exceeds the max_repos threshold of 1") {
		t.Errorf("over max_repos without the forks: error = %v, want the refusal to count 2 repos", err)
	}
}

// Only a private repository whose name ends in the full pattern is left out.
func TestDiscoverRepos_LookAlikesStay(t *testing.T) {
	type look struct{ name, visibility string }
	looks := []look{
		{privateForkName, "public"},
		{privateForkName, "internal"},
		{"ghsa-23cf-gh9j-mpqr", "private"},
		{"-ghsa-23cf-gh9j-mpqr", "private"},
		{"widgetghsa-23cf-gh9j-mpqr", "private"},
		{"widget-ghsa-23cf-gh9j", "private"},
		{"widget-ghsa-23cf-gh9j-mpq", "private"},
		{"widget-ghsa-23cf-gh9j-mpqrv", "private"},
		{"widget-ghsa-23cf-gh9j-mpqr-vwxc", "private"},
		{"widget-ghsa-23cf-gh9j-mpqr-docs", "private"},
		{"widget-ghsa-23cfgh9jmpqr", "private"},
		{"widget-ghsa-23cf_gh9j_mpqr", "private"},
		{"widget-GHSA-23cf-gh9j-mpqr", "private"},
		{"widget-ghsa-23CF-gh9j-mpqr", "private"},
		{"widget-ghsa-notes", "private"},
	}
	// Every letter and digit GitHub's advisory ids don't use, in each group.
	for _, c := range "01abdeiklnostuyz" {
		looks = append(looks,
			look{fmt.Sprintf("widget-ghsa-23c%c-gh9j-mpqr", c), "private"},
			look{fmt.Sprintf("widget-ghsa-23cf-%ch9j-mpqr", c), "private"},
			look{fmt.Sprintf("widget-ghsa-23cf-gh9j-mpq%c", c), "private"},
		)
	}
	for _, l := range looks {
		repos := []github.Repo{{Name: l.name, Visibility: l.visibility, Private: l.visibility != "public"}}
		names, err := listedNames(t, repos, config.SourceConfig{})
		if err != nil || !slices.Equal(names, []string{l.name}) {
			t.Errorf("%s repository %q: listed %v (%v), want it kept", l.visibility, l.name, names, err)
		}
	}
}

// Every character an advisory id can hold is matched in every group.
func TestDiscoverRepos_PrivateForkCharacters(t *testing.T) {
	for _, c := range "23456789cfghjmpqrvwx" {
		g := strings.Repeat(string(c), 4)
		name := fmt.Sprintf("w-ghsa-%s-%s-%s", g, g, g)
		names, err := listedNames(t, []github.Repo{{Name: name, Visibility: "private", Private: true}}, config.SourceConfig{})
		if err != nil || len(names) != 0 {
			t.Errorf("%q: listed %v (%v), want temporary private forks left out", name, names, err)
		}
	}
}

// A name in a source's repos list is used as written.
func TestDiscoverRepos_ExplicitListKeepsAPrivateForkName(t *testing.T) {
	names, err := listedNames(t, nil, config.SourceConfig{Repos: []string{"widget", privateForkName}})
	if want := []string{"widget", privateForkName}; err != nil || !slices.Equal(names, want) {
		t.Errorf("listed %v (%v), want %v", names, err, want)
	}
}

// Create clones the organisation's repositories and not a temporary private
// fork it lists beside them.
func TestCreate_PrivateForksAreNotCloned(t *testing.T) {
	sb := newBorrowSandbox(t)
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	niwaDir := filepath.Join(root, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[workspace]\nname = \"ws\"\n[[sources]]\norg = \"testorg\"\n[groups.private]\nvisibility = \"private\"\n"
	if err := os.WriteFile(filepath.Join(niwaDir, WorkspaceConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := config.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	applier := NewApplier(&mockGitHubClient{repos: map[string][]github.Repo{"testorg": {
		{Name: "app", Visibility: "private", Private: true, CloneURL: "file://" + sb.remotes["app"]},
		{Name: privateForkName, Visibility: "private", Private: true, CloneURL: "file://" + sb.remotes["lib"]},
	}}})
	applier.DeveloperHome = filepath.Join(base, "home")
	outcome, err := applier.CreateWith(context.Background(), res.Config, niwaDir, root, "inst", CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	group := filepath.Join(outcome.InstanceRoot, "private")
	if _, err := os.Stat(filepath.Join(group, "app", "README.md")); err != nil {
		t.Errorf("app wasn't cloned: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(group, privateForkName)); !os.IsNotExist(err) {
		t.Errorf("temporary private forks were cloned: %s is there (%v)", privateForkName, err)
	}
}
