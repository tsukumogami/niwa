package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

func scaffoldListDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The file reads back as the list it was written from: the name, each
// group, each repository's url and group, and setup scripts turned off.
func TestScaffoldFromList_RoundTrips(t *testing.T) {
	dir := scaffoldListDir(t)
	repos := []ListedRepo{
		{Name: "api", Group: "repos", URL: "git@host:org/api.git"},
		{Name: "web.app", Group: "front", URL: `https://host/org/we"b\app.git`},
		{Name: "docs", Group: "repos", URL: "file:///srv/git/docs.git"},
	}
	if err := ScaffoldFromList(dir, "acme", repos); err != nil {
		t.Fatalf("ScaffoldFromList: %v", err)
	}

	res, err := config.Load(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	if err != nil {
		t.Fatalf("the written file doesn't load: %v", err)
	}
	cfg := res.Config
	if cfg.Workspace.Name != "acme" {
		t.Errorf("name = %q, want acme", cfg.Workspace.Name)
	}
	for _, g := range []string{"repos", "front"} {
		if _, ok := cfg.Groups[g]; !ok {
			t.Errorf("group %q is missing", g)
		}
	}
	if len(cfg.Repos) != len(repos) {
		t.Fatalf("read %d repositories, want %d", len(cfg.Repos), len(repos))
	}
	for _, r := range repos {
		got, ok := cfg.Repos[r.Name]
		if !ok {
			t.Errorf("repository %q is missing", r.Name)
			continue
		}
		if got.URL != r.URL || got.Group != r.Group {
			t.Errorf("repository %q read as url %q group %q, want %q and %q", r.Name, got.URL, got.Group, r.URL, r.Group)
		}
		if got.SetupDir == nil || *got.SetupDir != "" {
			t.Errorf("repository %q doesn't turn setup scripts off", r.Name)
		}
	}
}

// The header comes first, then the tables in the order given.
func TestScaffoldFromList_KeepsTheOrderGiven(t *testing.T) {
	dir := scaffoldListDir(t)
	repos := []ListedRepo{
		{Name: "zeta", Group: "b", URL: "file:///z.git"},
		{Name: "alpha", Group: "a", URL: "file:///a.git"},
	}
	if err := ScaffoldFromList(dir, "acme", repos); err != nil {
		t.Fatalf("ScaffoldFromList: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, listConfigHeader+"\n[workspace]\n") {
		t.Errorf("the file doesn't open with the header and the workspace table:\n%s", text)
	}
	order := []string{"[groups.b]", "[groups.a]", "[repos.zeta]", "[repos.alpha]"}
	last := -1
	for _, want := range order {
		at := strings.Index(text, want)
		if at < 0 {
			t.Fatalf("%s is missing:\n%s", want, text)
		}
		if at < last {
			t.Errorf("%s is out of order:\n%s", want, text)
		}
		last = at
	}
}

// A control character in a URL is escaped, so it can't end the string or
// the line and add keys of its own.
func TestScaffoldFromList_EscapesAHostileURL(t *testing.T) {
	dir := scaffoldListDir(t)
	url := "file:///x.git\"\nsetup_dir = \"scripts\x01"
	if err := ScaffoldFromList(dir, "acme", []ListedRepo{{Name: "x", Group: "repos", URL: url}}); err != nil {
		t.Fatalf("ScaffoldFromList: %v", err)
	}
	res, err := config.Load(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	if err != nil {
		t.Fatalf("the written file doesn't load: %v", err)
	}
	got := res.Config.Repos["x"]
	if got.URL != url {
		t.Errorf("url read back as %q, want %q", got.URL, url)
	}
	if got.SetupDir == nil || *got.SetupDir != "" {
		t.Error("the URL turned setup scripts back on")
	}
}

func TestScaffoldFromList_RefusesBadNames(t *testing.T) {
	for _, c := range []struct {
		name  string
		repos []ListedRepo
	}{
		{"-acme", nil},
		{".niwa", nil},
		{"acme", []ListedRepo{{Name: ".GIT", Group: "repos", URL: "u"}}},
		{"acme", []ListedRepo{{Name: "api", Group: "a/b", URL: "u"}}},
		{"acme", []ListedRepo{{Name: "api", Group: "repos", URL: "u"}, {Name: "api", Group: "other", URL: "v"}}},
	} {
		dir := scaffoldListDir(t)
		if err := ScaffoldFromList(dir, c.name, c.repos); err == nil {
			t.Errorf("ScaffoldFromList(%q, %v) wrote a file", c.name, c.repos)
		}
		if _, err := os.Stat(filepath.Join(dir, StateDir, WorkspaceConfigFile)); err == nil {
			t.Errorf("ScaffoldFromList(%q, %v) left a file behind", c.name, c.repos)
		}
	}
}

func TestValidListName(t *testing.T) {
	for _, c := range []struct {
		name string
		want bool
	}{
		{"api", true},
		{"a.b_c-d", true},
		{"9lives", true},
		{"", false},
		{".hidden", false},
		{"_under", false},
		{"-dash", false},
		{".Niwa", false},
		{"has space", false},
		{"a/b", false},
	} {
		if got := ValidListName(c.name); got != c.want {
			t.Errorf("ValidListName(%q) = %t, want %t", c.name, got, c.want)
		}
	}
}
