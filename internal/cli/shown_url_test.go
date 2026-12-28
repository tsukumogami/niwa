package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The login is made up, and git is a stand-in, so nothing leaves the machine.
const (
	loginURL      = "https://made-up-user:made-up-pw@host.invalid/org/repo.git?token=made-up-query"
	loginURLShown = "https://host.invalid/org/repo.git"
)

// showsNoLogin fails unless text holds every want and no part of the login.
func showsNoLogin(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%q doesn't hold %q", text, want)
		}
	}
	if strings.Contains(text, "made-up") {
		t.Errorf("%q holds a part of the login", text)
	}
}

func TestConfigSetGlobalShowsTheURLWithoutItsLogin(t *testing.T) {
	isolateProvisioning(t)
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in *rev-parse*) echo 0123456789012345678901234567890123456789;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := runCobra(runConfigSetGlobal, loginURL)
	if r.err != nil {
		t.Fatal(r.all())
	}
	showsNoLogin(t, r.all(), "Cloning global config from: "+loginURLShown+"\n", "Global config registered: "+loginURLShown+"\n")
	cfg, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GlobalConfig.Repo != loginURL {
		t.Errorf("the registered source is %q, want it as given", cfg.GlobalConfig.Repo)
	}

	r = runCobra(runConfigSetGlobal, "https://made-up-user:made-up-pw@host.invalid/org")
	if r.err == nil {
		t.Fatal("a URL with no repository was taken")
	}
	showsNoLogin(t, r.err.Error(), `parsing global config source "https://host.invalid/org": URL "https://host.invalid/org" missing owner/repo`)
}

func TestInitShowsTheSourceWithoutItsLogin(t *testing.T) {
	src, err := workspace.ParseSourceURL(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{
		loginURL:                          loginURLShown,
		"https://made-up:org/repo@v1":     "the configured source",
		"git@github.com:org/repo.git":     "git@github.com:org/repo.git",
		"https://github.com/org/repo.git": "https://github.com/org/repo.git",
	} {
		got, err := describeCloneSource(raw, src, "https")
		if err != nil {
			t.Fatal(err)
		}
		showsNoLogin(t, got, want)
	}
	src.Ref = "v1"
	got, err := describeCloneSource("a/slug", src, "https")
	if err != nil {
		t.Fatal(err)
	}
	showsNoLogin(t, got, "https://host.invalid/org/", " (ref v1)")
}

func TestSourceInspectShowsTheSlugWithoutItsLogin(t *testing.T) {
	for slug, wants := range map[string][]string{
		"made-up-user:made-up-pw@host.invalid/org/repo": {`could not parse slug "host.invalid/org/repo"`, `source slug "host.invalid/org/repo"`},
		loginURL: {`could not parse slug "` + loginURLShown + `"`},
	} {
		_, _, err := runInspect(t, nil, slug)
		if err == nil {
			t.Fatalf("%q is taken", slug)
		}
		showsNoLogin(t, err.Error(), wants...)
	}
	var out strings.Builder
	printInspectText(&out, inspectResult{Slug: loginURL, Host: "made-up-user:made-up-pw@host.invalid", Owner: "org", Repo: "repo"})
	showsNoLogin(t, out.String(), "Source: "+loginURLShown+"\n", "host:    host.invalid\n")
}

func TestStatusShowsURLsWithoutTheirLogin(t *testing.T) {
	root, name, now := t.TempDir(), "test-ws", time.Now()
	state := &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion, ConfigName: &name, InstanceName: name, InstanceNumber: 1,
		Root: root, Created: now, LastApplied: now,
		OverlayURL:   strings.Replace(loginURL, "repo", "overlay", 1),
		ConfigSource: &workspace.ConfigSource{URL: loginURL, ResolvedCommit: "0123456789"},
	}
	if err := workspace.SaveState(root, state); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	statusCmd.SetOut(&out)
	defer statusCmd.SetOut(os.Stdout)
	if err := showDetailView(statusCmd, root); err != nil {
		t.Fatal(err)
	}
	showsNoLogin(t, out.String(), "Source:   "+loginURLShown+" @ (default branch) [01234567]\n", "Overlay:  https://host.invalid/org/overlay.git\n")
}

func TestASourceChangeShowsBothURLsWithoutTheirLogin(t *testing.T) {
	for registered, now := range map[string]string{
		"https://made-up-token@host.invalid/org/new.git": "https://host.invalid/org/new.git\n",
		"https://made-up-token@host.invalid/org/old.git": "https://host.invalid/org/old.git (written another way)\n",
	} {
		tmp := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
		dir := filepath.Join(tmp, "ws", ".niwa")
		writeTestFile(t, filepath.Join(dir, ".niwa-snapshot.toml"), `source_url = "https://made-up-user:made-up-pw@host.invalid/org/old.git"
host = "made-up-user:made-up-pw@host.invalid"
owner = "org"
repo = "old"
resolved_commit = "abc"
fetched_at = 2026-04-23T10:00:00Z
fetch_mechanism = "git-clone-fallback"
`)
		seedGlobalConfig(t, &config.GlobalConfig{Registry: map[string]config.RegistryEntry{
			"ws": {Source: filepath.Join(dir, "workspace.toml"), Root: filepath.Join(tmp, "ws"), SourceURL: registered},
		}})
		err := checkConfigSourceURLChange(dir, nil, false)
		if err == nil {
			t.Fatal("the change was taken")
		}
		showsNoLogin(t, err.Error(), "was:  https://host.invalid/org/old.git\n", "now:  "+now)
	}
}

func TestTheResponseFileVariableIsNamedWithoutItsValue(t *testing.T) {
	for value, want := range map[string]string{
		"made-up-token":  "NIWA_RESPONSE_FILE is set to a path that isn't absolute",
		"/made-up-token": "NIWA_RESPONSE_FILE is set to a path outside temp directory",
	} {
		err := validateResponseFilePath(value)
		if err == nil {
			t.Fatal("the value was taken")
		}
		showsNoLogin(t, err.Error(), want)
	}
}

func TestTheHarnessVariablesAreNamedWithoutTheirValue(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("NIWA_DISPATCH_HARNESS", "")
	t.Setenv("NIWA_AGENT", "made-up-token")
	showsNoLogin(t, renamedHarnessEnvNotice(), "NIWA_AGENT is set", "NIWA_DISPATCH_HARNESS")

	t.Setenv("NIWA_DISPATCH_HARNESS", "made-up-token")
	_, err := resolveSessionAgent("", nil, "", nil)
	if err == nil {
		t.Fatal("the value was taken")
	}
	showsNoLogin(t, err.Error(), "NIWA_DISPATCH_HARNESS: unknown agent", `"claude"`, `"codex"`)

	// A flag's value is quoted, whatever the variable holds.
	_, err = resolveSessionAgent("another", nil, "", nil)
	if err == nil {
		t.Fatal("the flag's value was taken")
	}
	showsNoLogin(t, err.Error(), `--harness: unknown agent "another"`)
}

func TestSourceInspectShowsTheRepositoryWithoutItsQuery(t *testing.T) {
	const slug = "org/repo?token=made-up"
	before := newInspectFetcher
	t.Cleanup(func() { newInspectFetcher = before })
	for _, fetcher := range []*fakeInspectFetcher{{err: errors.New("no route")}, {status: 404}} {
		newInspectFetcher = func() (sourceInspectFetcher, error) { return fetcher, nil }
		r := runCobra(runSourceInspect, slug)
		if r.err == nil {
			t.Fatal("the fetch succeeded")
		}
		showsNoLogin(t, r.err.Error(), "fetching tarball for org/repo: ")
	}
	var out strings.Builder
	printInspectText(&out, inspectResult{Slug: slug, Owner: "made-up-user:made-up-pw@host.invalid/org", Repo: "repo?token=made-up"})
	showsNoLogin(t, out.String(), "Source: org/repo\n", "  repo:    repo\n")
}

func TestTheJobFolderVariableIsNamedWithoutItsValue(t *testing.T) {
	c := callerSession{Marker: "CLAUDECODE", RecordElsewhere: true, RecordDir: "made-up-token", RecordsRoot: "/records", recordName: "CLAUDE_JOB_DIR"}
	showsNoLogin(t, c.strippedReason(), "CLAUDE_JOB_DIR names no session record directory under /records")
}
