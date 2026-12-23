package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// DocumentRepos keeps the exact repositories, adds an applied repository the
// scope contains through a whole-org source, drops one outside the scope or
// off the owner/repo form, and keeps a repository named twice once.
func TestDocumentRepos(t *testing.T) {
	scope := NewWorkspaceScope([]string{"acme/app", "Other/Lib"}, []string{"acme"})
	got := scope.DocumentRepos([]string{
		"acme/tools",  // kept: the whole-org source contains it
		"elsewhere/x", // outside the scope
		"ACME/App",    // a duplicate of an exact repository
		"acme/tools",  // a duplicate of itself
		"acme",        // not owner/repo
		"acme/a/b",    // not owner/repo
		"/app",        // no owner
		"other/thing", // other is exact-only, so not contained
	})
	want := []string{"acme/app", "acme/tools", "other/lib"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("DocumentRepos = %v; want %v", got, want)
	}
	if got := (*WorkspaceScope)(nil).DocumentRepos([]string{"acme/app"}); got != nil {
		t.Errorf("a nil scope watches %v", got)
	}
}

// appliedTestOwnerRepo parses the test URLs, https://forge/<owner>/<repo>.
func appliedTestOwnerRepo(u string) (string, string, bool) {
	rest, ok := strings.CutPrefix(u, "https://forge/")
	if !ok {
		return "", "", false
	}
	return strings.Cut(strings.TrimSuffix(rest, ".git"), "/")
}

func writeAppliedInstance(t *testing.T, root, name string, review bool, urls ...string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	st := &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, InstanceName: name, Root: dir, ReviewInstance: review, Repos: map[string]workspace.RepoState{}}
	for i, u := range urls {
		st.Repos[fmt.Sprintf("r%d", i)] = workspace.RepoState{URL: u, Cloned: true}
	}
	if err := workspace.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	return dir
}

// AppliedRepos reads every instance's recorded repositories, skips an
// instance niwa watch staged (by its review marker or a staged record) and
// names an instance whose instance.json is malformed without failing the
// others.
func TestAppliedRepos(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeAppliedInstance(t, root, "ws", false, "https://forge/acme/tools.git", "https://forge/acme/app.git", "not-a-url")
	writeAppliedInstance(t, root, "ws-2", false, "https://forge/acme/tools.git")
	writeAppliedInstance(t, root, "ws-review", true, "https://forge/acme/planted-by-review.git")
	stagedDir := writeAppliedInstance(t, root, "ws-doc", false, "https://forge/acme/planted-by-doc.git")
	if err := SaveStagedRecord(root, StagedRecord{Handle: "docs_abc", Kind: RecordKindDocument, InstancePath: stagedDir}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "ws-bad", ".niwa")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "instance.json"), []byte("{ not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	repos, skipped := AppliedRepos(root, appliedTestOwnerRepo)
	want := []string{"acme/app", "acme/tools", "acme/tools"}
	if fmt.Sprint(repos) != fmt.Sprint(want) {
		t.Errorf("repos = %v; want %v", repos, want)
	}
	if len(skipped) != 1 || !strings.HasPrefix(skipped[0], "ws-bad: ") {
		t.Errorf("skipped = %q; want one line naming ws-bad", skipped)
	}
}

// When the staged records can't be read, no staged instance can be ruled
// out, so no instance is read, and skipped says so.
func TestAppliedReposUnreadableStagedRecord(t *testing.T) {
	root := t.TempDir()
	writeAppliedInstance(t, root, "ws", false, "https://forge/acme/tools.git")
	dir := filepath.Join(root, ".niwa", "watch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	repos, skipped := AppliedRepos(root, appliedTestOwnerRepo)
	if len(repos) != 0 || len(skipped) != 1 {
		t.Errorf("repos = %v, skipped = %q; want none read and one reason", repos, skipped)
	}
}
