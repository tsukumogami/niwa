package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

func TestRepoURLReason(t *testing.T) {
	invalid, creds := clidoc.ReasonURLInvalid, clidoc.ReasonURLCredentials
	for _, c := range []struct{ url, want string }{
		{"-uhack", invalid},
		{"--upload-pack=touch x", invalid},
		{"ext::sh -c touch% x", invalid},
		{"fd::17", invalid},
		{"https://host/o/r x.git", invalid},
		{"https://host/o/r\tx.git", invalid},
		{"https://host/o/\x01r.git", invalid},
		{"ssh://-oProxyCommand=x/o/r", invalid},
		{"ssh://git@-oProxyCommand=x/o", invalid},
		{"git@-oProxyCommand=x:o/r", invalid},
		{"-oProxyCommand=x:o/r", invalid},
		{"https://u:p@host/o/r", creds},
		{"ssh://git:p@host/o/r", creds},
		{"git:p@host:o/r", creds},
		{"https://token@host/o/r", creds},
		{"HTTP://token@host/o/r", creds},
		{"https://host/o/r?token=x", creds},
		{"https://host?token=x", creds},
		{"https://host/o/r?", creds},
		{"ssh://git@host/o/r", ""},
		{"ssh://git@host:22/o/r.git", ""},
		{"git@host:o/r", ""},
		{"host:o/r", ""},
		{"https://host/o/r.git", ""},
		{"https://host:8443/o/r.git", ""},
		{"file:///srv/git/r.git", ""},
		{"/srv/git/r.git", ""},
		{"./r:odd.git", ""},
		{"ssh://[::1]/o/r", ""},
		{`https://host/o/a"]b=c#d'e.git`, ""},
	} {
		if got := repoURLReason(c.url); got != c.want {
			t.Errorf("repoURLReason(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}

// makeRefusalCase is one input niwa workspace make refuses before it writes
// anything. folder makes the folder argument and returns it with the
// directory whose entries must be the same afterwards.
type makeRefusalCase struct {
	label  string
	args   []string
	folder func(t *testing.T) (folder, watch string)
	want   string
	// noEcho is set when the folder argument can't be printed, so the
	// request leaves it out.
	noEcho bool
}

const makeOKURL = "https://example.invalid/o/r.git"

func missingFolder(t *testing.T) (string, string) {
	f := filepath.Join(canonicalTempDir(t), "ws")
	return f, f
}

func folderHolding(name string) func(t *testing.T) (string, string) {
	return func(t *testing.T) (string, string) {
		f := canonicalTempDir(t)
		probeWriteFile(t, filepath.Join(f, name), "")
		return f, f
	}
}

func folderUnder(marker string) func(t *testing.T) (string, string) {
	return func(t *testing.T) (string, string) {
		top := canonicalTempDir(t)
		probeWriteFile(t, filepath.Join(top, filepath.FromSlash(marker)), "{}")
		return filepath.Join(top, "sub"), top
	}
}

func symlinkFolder(t *testing.T) (string, string) {
	target := canonicalTempDir(t)
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link, target
}

func fileFolder(t *testing.T) (string, string) {
	parent := canonicalTempDir(t)
	f := filepath.Join(parent, "file")
	probeWriteFile(t, f, "kept")
	return f, parent
}

func makeRefusalCases() []makeRefusalCase {
	repo := []string{"--repo", makeOKURL}
	with := func(extra ...string) []string { return append(append([]string{}, repo...), extra...) }
	return []makeRefusalCase{
		{label: "no repo", args: []string{"acme"}, folder: missingFolder, want: clidoc.ReasonReposEmpty},
		{label: "name .git", args: with(".git"), folder: missingFolder, want: clidoc.ReasonNameInvalid},
		{label: "name .NIWA", args: with(".NIWA"), folder: missingFolder, want: clidoc.ReasonNameInvalid},
		{label: "name ..", args: with(".."), folder: missingFolder, want: clidoc.ReasonNameInvalid},
		{label: "name a/b", args: with("a/b"), folder: missingFolder, want: clidoc.ReasonNameInvalid},
		{label: "repo name", args: []string{"--repo", "name=.git,url=" + makeOKURL, "acme"}, folder: missingFolder, want: clidoc.ReasonRepoNameInvalid},
		{label: "derived name", args: []string{"--repo", "https://host/org/.git", "acme"}, folder: missingFolder, want: clidoc.ReasonDerivedNameInvalid},
		{label: "group name", args: []string{"--repo", "group=a b,url=" + makeOKURL, "acme"}, folder: missingFolder, want: clidoc.ReasonGroupNameInvalid},
		{label: "repo name twice", args: []string{"--repo", "name=x,url=https://h/a.git", "--repo", "name=x,url=https://h/b.git", "acme"}, folder: missingFolder, want: clidoc.ReasonRepoNameDuplicate},
		{label: "derived name twice", args: []string{"--repo", "https://h/a/x.git", "--repo", "https://h/b/x.git", "acme"}, folder: missingFolder, want: clidoc.ReasonDerivedNameDuplicate},
		{label: "empty url", args: []string{"--repo", "name=api,url=", "acme"}, folder: missingFolder, want: clidoc.ReasonURLEmpty},
		{label: "dash url", args: []string{"--repo=-uhack", "acme"}, folder: missingFolder, want: clidoc.ReasonURLInvalid},
		{label: "helper url", args: []string{"--repo", "ext::sh", "acme"}, folder: missingFolder, want: clidoc.ReasonURLInvalid},
		{label: "space url", args: []string{"--repo", "https://host/o/r x.git", "acme"}, folder: missingFolder, want: clidoc.ReasonURLInvalid},
		{label: "dash host", args: []string{"--repo", "ssh://-oProxyCommand=x/o/r", "acme"}, folder: missingFolder, want: clidoc.ReasonURLInvalid},
		{label: "token url", args: []string{"--repo", "https://token@example.invalid/o/r.git", "acme"}, folder: missingFolder, want: clidoc.ReasonURLCredentials},
		{label: "symlink folder", args: with("acme"), folder: symlinkFolder, want: clidoc.ReasonFolderInvalid},
		{label: "file folder", args: with("acme"), folder: fileFolder, want: clidoc.ReasonFolderInvalid},
		{label: "control character", args: with("acme"), folder: func(t *testing.T) (string, string) {
			parent := canonicalTempDir(t)
			return filepath.Join(parent, "a\x01b"), parent
		}, want: clidoc.ReasonFolderInvalid, noEcho: true},
		{label: "folder with a file", args: with("acme"), folder: folderHolding(".keep"), want: clidoc.ReasonFolderNotEmpty},
		{label: "folder with .DS_Store", args: with("acme"), folder: folderHolding(".DS_Store"), want: clidoc.ReasonFolderNotEmpty},
		{label: "inside a workspace", args: with("acme"), folder: folderUnder(".niwa/workspace.toml"), want: clidoc.ReasonFolderInWorkspace},
		{label: "inside a workspace mid-refresh", args: with("acme"), folder: folderUnder(".niwa.prev/workspace.toml"), want: clidoc.ReasonFolderInWorkspace},
		{label: "inside an instance", args: with("acme"), folder: folderUnder(".niwa/instance.json"), want: clidoc.ReasonFolderInInstance},
		{label: "inside an instance of a workspace", args: with("acme"), folder: func(t *testing.T) (string, string) {
			top := canonicalTempDir(t)
			probeWriteFile(t, filepath.Join(top, ".niwa", "workspace.toml"), "")
			probeWriteFile(t, filepath.Join(top, "acme", ".niwa", "instance.json"), "{}")
			return filepath.Join(top, "acme", "sub"), top
		}, want: clidoc.ReasonFolderInInstance},
		{label: "registered name", args: with("taken"), folder: missingFolder, want: clidoc.ReasonNameRegistered},
		{label: "GitHub API address", args: with("acme"), folder: func(t *testing.T) (string, string) {
			t.Setenv("NIWA_GITHUB_API_URL", "http://ghe.example/api/v3")
			return missingFolder(t)
		}, want: clidoc.ReasonGitHubAPIURLInvalid},
	}
}

// entriesOf lists dir's entries, nil when dir doesn't exist.
func entriesOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Every input the command refuses ends, under --json, in one refusal line
// naming its reason and echoing the name and folder, with exit 1 and nothing
// written: the folder and what holds it are as they were and the registry is
// byte for byte the same. Without --json the same input exits 1 with the
// reason in the error's line and nothing on standard output.
func TestWorkspaceMakeRefusals(t *testing.T) {
	for _, c := range makeRefusalCases() {
		t.Run(c.label, func(t *testing.T) {
			probeRegistry(t, probeEntry("taken", canonicalTempDir(t)))
			regPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml")
			regBefore, err := os.ReadFile(regPath)
			if err != nil {
				t.Fatal(err)
			}
			folder, watch := c.folder(t)
			watchBefore := entriesOf(t, watch)
			args := append([]string{"make", "--json"}, c.args...)
			args = append(args, folder)
			name := c.args[len(c.args)-1]

			out, err := runWorkspaceCommand(t, args...)
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
			}
			if strings.Count(out, "\n") != 1 {
				t.Fatalf("standard output holds %d lines, want 1:\n%s", strings.Count(out, "\n"), out)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != c.want || doc.Command != verbWorkspaceMake {
				t.Errorf("refusal = %+v, want %s from workspace make", doc, c.want)
			}
			if doc.Request["name"] != name {
				t.Errorf("request name = %q, want %q", doc.Request["name"], name)
			}
			if got, ok := doc.Request["folder"]; c.noEcho == ok || (!c.noEcho && got != folder) {
				t.Errorf("request folder = %q (present %t), want %q", got, ok, folder)
			}
			if got := entriesOf(t, watch); strings.Join(got, "\n") != strings.Join(watchBefore, "\n") || (got == nil) != (watchBefore == nil) {
				t.Errorf("%s holds %q after the refusal, want %q", watch, got, watchBefore)
			}
			if regAfter, err := os.ReadFile(regPath); err != nil || !bytes.Equal(regAfter, regBefore) {
				t.Errorf("the registry changed:\n%s\nwant:\n%s", regAfter, regBefore)
			}

			plain := append([]string{"make"}, c.args...)
			plain = append(plain, folder)
			out, err = runWorkspaceCommand(t, plain...)
			if wsExitCode(err) != 1 {
				t.Fatalf("without --json: exit = %d (%v), want 1", wsExitCode(err), err)
			}
			if out != "" {
				t.Errorf("without --json: standard output = %q, want it empty", out)
			}
			if !strings.Contains(err.Error(), "("+c.want+")") {
				t.Errorf("without --json: the error line %q doesn't name %s", err.Error(), c.want)
			}
		})
	}
}

// Every reason the guide documents for workspace make is one the refusal
// cases above produce.
func TestWorkspaceMakeRefusalsCoverEveryReason(t *testing.T) {
	produced := map[string]bool{}
	for _, c := range makeRefusalCases() {
		produced[c.want] = true
	}
	for _, r := range []string{
		clidoc.ReasonReposEmpty, clidoc.ReasonNameInvalid, clidoc.ReasonRepoNameInvalid,
		clidoc.ReasonDerivedNameInvalid, clidoc.ReasonGroupNameInvalid, clidoc.ReasonRepoNameDuplicate,
		clidoc.ReasonDerivedNameDuplicate, clidoc.ReasonURLEmpty, clidoc.ReasonURLCredentials,
		clidoc.ReasonURLInvalid, clidoc.ReasonFolderInvalid, clidoc.ReasonFolderNotEmpty,
		clidoc.ReasonFolderInWorkspace, clidoc.ReasonFolderInInstance, clidoc.ReasonNameRegistered,
		clidoc.ReasonGitHubAPIURLInvalid,
	} {
		if !produced[r] {
			t.Errorf("no refusal case produces %s", r)
		}
	}
}

// A URL carrying a secret is refused without the secret reaching the
// refusal line or the error, whichever form carries it. Subtests are named
// by index: a subtest named after its URL would put the secret in its own
// temporary directory's path, and so in the refusal's folder.
func TestWorkspaceMakeKeepsCredentialsOutOfTheRefusal(t *testing.T) {
	for i, url := range []string{
		"https://u:s3cret@host/o/r.git",
		"ssh://git:s3cret@host/o/r.git",
		"git:s3cret@host:o/r.git",
		"https://s3cret@host/o/r.git",
		"https://host/o/r.git?token=s3cret",
	} {
		t.Run(fmt.Sprintf("form-%d", i), func(t *testing.T) {
			probeRegistry(t, "")
			folder := filepath.Join(canonicalTempDir(t), "ws")
			out, err := runWorkspaceCommand(t, "make", "--json", "--repo", url, "acme", folder)
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonURLCredentials {
				t.Errorf("reason = %q, want url-credentials", doc.Reason)
			}
			if strings.Contains(out, "s3cret") || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the secret reached the refusal:\n%s\n%v", out, err)
			}
			if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the refused run made %s", folder)
			}
		})
	}
}

// A registry that can't be written fails the run once it has claimed the
// folder: the register step finishes failed, the refusal is failed, and the
// rollback leaves no folder behind. The repositories are given by bare login
// names, which pass the URL checks and reach the config step.
func TestWorkspaceMakeFailsWhenTheRegistryCantBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	xdg := canonicalTempDir(t)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", canonicalTempDir(t))
	regDir := filepath.Join(xdg, "niwa")
	if err := os.Mkdir(regDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(regDir, 0o755) })
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, err := runWorkspaceCommand(t, "make", "--json",
		"--repo", "git@example.invalid:o/api.git",
		"--repo", "ssh://git@example.invalid/o/web.git",
		"acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	want := []string{
		`{"schema":"niwa.create.progress/v1","event":"step-started","step":"config"}`,
		`{"schema":"niwa.create.progress/v1","event":"step-finished","step":"config","result":"ok"}`,
		`{"schema":"niwa.create.progress/v1","event":"step-started","step":"register"}`,
		`{"schema":"niwa.create.progress/v1","event":"step-finished","step":"register","result":"failed"}`,
	}
	if len(lines) != len(want)+1 {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want)+1, out)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %s, want %s", i+1, lines[i], want[i])
		}
	}
	if doc := decodeRefusal(t, []byte(lines[len(lines)-1]+"\n")); doc.Reason != clidoc.ReasonFailed || doc.Command != verbWorkspaceMake {
		t.Errorf("refusal = %+v, want failed from workspace make", doc)
	} else if doc.Detail != makeFailureDetail {
		t.Errorf("refusal detail = %q, want the fixed %q, never the error's text", doc.Detail, makeFailureDetail)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the rollback left %s behind: %v", folder, entriesOf(t, folder))
	}
	if got := entriesOf(t, regDir); len(got) != 0 {
		t.Errorf("the registry directory holds %v", got)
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
