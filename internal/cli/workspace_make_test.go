package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func TestParseRepoSpec(t *testing.T) {
	for _, c := range []struct {
		spec string
		want repoSpec
	}{
		{"git@host:org/api.git", repoSpec{url: "git@host:org/api.git"}},
		{"url=name=odd.git", repoSpec{url: "name=odd.git"}},
		{"name=api,url=https://host/a,b.git", repoSpec{name: "api", hasName: true, url: "https://host/a,b.git"}},
		{"group=tools,url=file:///x.git", repoSpec{group: "tools", hasGroup: true, url: "file:///x.git"}},
		{"name=api,group=tools,url=u", repoSpec{name: "api", hasName: true, group: "tools", hasGroup: true, url: "u"}},
		{"name=api", repoSpec{name: "api", hasName: true}},
		{"name=api,url=", repoSpec{name: "api", hasName: true}},
	} {
		if got := parseRepoSpec(c.spec); got != c.want {
			t.Errorf("parseRepoSpec(%q) = %+v, want %+v", c.spec, got, c.want)
		}
	}
}

func TestDeriveRepoName(t *testing.T) {
	for url, want := range map[string]string{
		"git@host:org/api.git":           "api",
		"git@host:api.git":               "api",
		"https://host/org/web":           "web",
		"https://host/org/web.git/":      "web",
		"file:///srv/git/alpha.git":      "alpha",
		"ssh://git@host:22/org/docs.git": "docs",
		"/srv/git/beta.git":              "beta",
		"https://host":                   "",
	} {
		if got := deriveRepoName(url); got != want {
			t.Errorf("deriveRepoName(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestListedReposKeepsTheOrderAndDefaultsTheGroup(t *testing.T) {
	repos, err := listedRepos("acme", []string{"file:///x/zeta.git", "name=api,group=tools,url=git@host:org/service.git"})
	if err != nil {
		t.Fatalf("listedRepos: %v", err)
	}
	want := []workspace.ListedRepo{
		{Name: "zeta", Group: "repos", URL: "file:///x/zeta.git"},
		{Name: "api", Group: "tools", URL: "git@host:org/service.git"},
	}
	if len(repos) != len(want) {
		t.Fatalf("got %+v, want %+v", repos, want)
	}
	for i := range want {
		if repos[i] != want[i] {
			t.Errorf("repo %d = %+v, want %+v", i, repos[i], want[i])
		}
	}
}

func TestListedReposRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		specs []string
		want  string
	}{
		{"-bad", []string{"u"}, clidoc.ReasonNameInvalid},
		{".niwa", []string{"u"}, clidoc.ReasonNameInvalid},
		{"acme", nil, clidoc.ReasonReposEmpty},
		{"acme", []string{"name=api"}, clidoc.ReasonURLEmpty},
		{"acme", []string{"name=.git,url=u"}, clidoc.ReasonRepoNameInvalid},
		{"acme", []string{"https://host"}, clidoc.ReasonDerivedNameInvalid},
		{"acme", []string{"group=a b,url=u"}, clidoc.ReasonGroupNameInvalid},
		{"acme", []string{"group=,url=u"}, clidoc.ReasonGroupNameInvalid},
		{"acme", []string{"name=x,url=a", "name=x,url=b"}, clidoc.ReasonRepoNameDuplicate},
		{"acme", []string{"file:///a/x.git", "file:///b/x.git"}, clidoc.ReasonDerivedNameDuplicate},
		{"acme", []string{"file:///a/x.git", "name=x,url=b"}, clidoc.ReasonDerivedNameDuplicate},
	} {
		_, err := listedRepos(c.name, c.specs)
		var rr refusalReasoner
		if !errors.As(err, &rr) || rr.RefusalReason() != c.want {
			t.Errorf("listedRepos(%q, %q) = %v, want reason %s", c.name, c.specs, err, c.want)
		}
	}
}

// A usage error prints nothing on standard output, with --json or without,
// and exits 2.
func TestWorkspaceMakeUsage(t *testing.T) {
	probeRegistry(t, "")
	for _, args := range [][]string{
		{"make", "--json", "--repo", "u"},
		{"make", "--json", "--repo", "u", "acme"},
		{"make", "--json", "--repo", "u", "acme", "dir", "extra"},
		{"make", "--json", "--repo", "u", "", "dir"},
		{"make", "--json", "--repo", "u", "acme", "--", "-dir"},
		{"make", "--json", "--repo", "", "acme", "dir"},
		{"make", "--json", "--bogus", "acme", "dir"},
		{"make", "--json", "acme", "dir", "--repo"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, err := runWorkspaceCommand(t, args...)
			if wsExitCode(err) != 2 {
				t.Fatalf("exit = %d (%v), want 2", wsExitCode(err), err)
			}
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Errorf("error = %T, want a usageRefusal", err)
			}
			if out != "" {
				t.Errorf("standard output = %q, want it empty", out)
			}
		})
	}
}

// A refusal found before any work is the only line, and nothing is made.
func TestWorkspaceMakeRefusesBeforeWork(t *testing.T) {
	probeRegistry(t, "")
	parent := canonicalTempDir(t)
	folder := filepath.Join(parent, "ws")
	out, err := runWorkspaceCommand(t, "make", "--json", "--repo", "https://host", "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Reason != clidoc.ReasonDerivedNameInvalid || doc.Command != verbWorkspaceMake {
		t.Errorf("refusal = %+v, want derived-name-invalid from workspace make", doc)
	}
	if doc.Request["name"] != "acme" || doc.Request["folder"] != folder {
		t.Errorf("request = %v, want name and folder", doc.Request)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run made %s", folder)
	}
}

// A folder that already holds something is refused, and left as it was.
func TestWorkspaceMakeRefusesAFolderInUse(t *testing.T) {
	probeRegistry(t, "")
	folder := canonicalTempDir(t)
	probeWriteFile(t, filepath.Join(folder, ".keep"), "")
	out, err := runWorkspaceCommand(t, "make", "--json", "--repo", "file:///x/a.git", "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonFolderNotEmpty {
		t.Errorf("reason = %q, want folder-not-empty", doc.Reason)
	}
	if _, err := os.Stat(filepath.Join(folder, workspace.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the refused run claimed the folder")
	}
}

// A name registered at another root is refused before the folder is claimed.
func TestWorkspaceMakeRefusesARegisteredName(t *testing.T) {
	other := canonicalTempDir(t)
	probeRegistry(t, probeEntry("acme", other))
	folder := filepath.Join(canonicalTempDir(t), "ws")
	out, err := runWorkspaceCommand(t, "make", "--json", "--repo", "file:///x/a.git", "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonNameRegistered {
		t.Errorf("reason = %q, want name-registered", doc.Reason)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run made %s", folder)
	}
}

// The JSON Lines sink writes one schema-first line per event, lists the
// repositories in the order given, and closes the step a failure stopped
// with result failed before the refusal.
func TestJSONLinesSink(t *testing.T) {
	var buf bytes.Buffer
	s := newJSONLinesSink(&buf, []string{"web", "api"})
	s.StepStarted(clidoc.StepClone)
	s.Repos([]string{"api", "web"})
	s.RepoStarted("web")
	s.RepoFinished("web", clidoc.OutcomeCloned, "", "")
	if s.OpenStep() != clidoc.StepClone {
		t.Fatalf("open step = %q, want clone", s.OpenStep())
	}
	s.StepFinished(clidoc.StepClone, false)
	if s.OpenStep() != "" {
		t.Errorf("open step = %q after its finish", s.OpenStep())
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	want := []string{
		`{"schema":"niwa.create.progress/v1","event":"step-started","step":"clone"}`,
		`{"schema":"niwa.create.progress/v1","event":"repos","step":"clone","repos":["web","api"]}`,
		`{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"web"}`,
		`{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"web","outcome":"cloned"}`,
		`{"schema":"niwa.create.progress/v1","event":"step-finished","step":"clone","result":"failed"}`,
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), buf.String())
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %s, want %s", i, lines[i], want[i])
		}
		if !json.Valid([]byte(lines[i])) {
			t.Errorf("line %d isn't JSON: %s", i, lines[i])
		}
	}
}

func TestInGivenOrder(t *testing.T) {
	got := inGivenOrder([]string{"c", "a", "x", "b"}, []string{"a", "b", "c"})
	if strings.Join(got, ",") != "a,b,c,x" {
		t.Errorf("inGivenOrder = %v, want a, b, c, x", got)
	}
}

// The text sink writes to the writer it was given and nothing else.
func TestTextSinkWritesProgressLines(t *testing.T) {
	var buf bytes.Buffer
	s := newTextSink(&buf)
	s.StepStarted(clidoc.StepClone)
	s.Repos([]string{"api"})
	s.RepoStarted("api")
	s.RepoFinished("api", clidoc.OutcomeCloned, "", "")
	s.StepFinished(clidoc.StepClone, true)
	text := buf.String()
	for _, want := range []string{"cloning the repositories...", "1 repository to clone", "cloning api", "cloned api"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}
