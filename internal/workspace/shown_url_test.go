package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/shownurl"
	"github.com/tsukumogami/niwa/internal/source"
)

// The logins here are made up, and git is a stand-in, so nothing leaves the
// machine.
const (
	madeUpLogin   = "made-up-user:made-up:pw@made-up%2F"
	madeUpURL     = "https://" + madeUpLogin + "@host.invalid/org/repo.git?token=made-up-query"
	madeUpShown   = "https://host.invalid/org/repo.git"
	madeUpNoParts = "https://made-up:org/repo@v1"
)

// namesOnly fails unless text holds want and no part of a made-up login.
func namesOnly(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%q doesn't hold %q", text, want)
	}
	if strings.Contains(text, "made-up") {
		t.Errorf("%q holds a part of the login", text)
	}
}

// silentGit is a git that prints nothing and fails.
func silentGit(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexit 128\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCloneErrorsShowTheURLWithoutItsLogin(t *testing.T) {
	silentGit(t)
	for name, ctx := range map[string]context.Context{
		"a command": context.Background(), "a caller that keeps output apart": childoutput.Apart(context.Background()),
	} {
		for raw, want := range map[string]string{
			madeUpURL:                             madeUpShown,
			"ssh://git:made-up-pw@host.invalid/r": "ssh://git@host.invalid/r",
			madeUpNoParts:                         "the configured source",
		} {
			if want == "ssh://git@host.invalid/r" && childoutput.IsApart(ctx) {
				want = "ssh://host.invalid/r"
			}
			t.Run(name+"/"+want, func(t *testing.T) {
				_, err := (&Cloner{}).CloneWith(ctx, raw, filepath.Join(t.TempDir(), "x"), CloneOptions{}, NewReporterWithTTY(&syncBuffer{}, false))
				if err == nil {
					t.Fatal("the clone succeeded")
				}
				namesOnly(t, err.Error(), "cloning "+want+": ")
				_, _, err = shallowCloneToTemp(ctx, raw, "")
				if err == nil {
					t.Fatal("the shallow clone succeeded")
				}
				namesOnly(t, err.Error(), "fallback: git clone "+want+": ")
			})
		}
	}
	w := syncManagedMarketplaces(context.Background(), t.TempDir(), []managedMarketplace{{repo: "tools", cloneURL: madeUpURL}})
	namesOnly(t, strings.Join(w, "\n"), `marketplace repo "tools"`)
}

func TestSnapshotMessagesShowTheURLWithoutItsLogin(t *testing.T) {
	silentGit(t)
	const raw = "https://" + madeUpLogin + "@github.com/org/repo.git"
	const want = "https://github.com/org/repo.git"
	dir := filepath.Join(t.TempDir(), ".niwa")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := Provenance{
		SourceURL: raw, Owner: "org", Repo: "repo",
		ResolvedCommit: "cached-oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
	}
	mustWriteMarker(t, dir, marker)
	out := &syncBuffer{}
	r := NewReporterWithTTY(out, false)
	if err := EnsureConfigSnapshot(context.Background(), dir, &fakeFetcher{headErrs: []error{errors.New("refused")}, headStatuses: []int{403}}, r); err != nil {
		t.Fatal(err)
	}
	namesOnly(t, out.String(), "could not refresh config snapshot for "+want+":")

	err := EnsureConfigSnapshot(context.Background(), dir, &fakeFetcher{commitOID: "new-oid", fetchErr: errors.New("no route")}, r)
	if err == nil {
		t.Fatal("the fetch succeeded")
	}
	namesOnly(t, err.Error(), "fetch "+want+": no route")

	// A source read from the URL keeps the login with its host, and is cloned.
	src, err := ParseSourceURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	marker.Host = src.Host
	mustWriteMarker(t, dir, marker)
	err = EnsureConfigSnapshot(context.Background(), dir, &fakeFetcher{}, r)
	if err == nil {
		t.Fatal("the clone succeeded")
	}
	namesOnly(t, err.Error(), "git clone "+want+": ")
}

// A source read from a URL keeps the query with the repository's name.
func TestARepositoryIsNamedWithoutItsQuery(t *testing.T) {
	const repo = "repo?token=made-up"
	backoff := driftCheckBackoff
	t.Cleanup(func() { driftCheckBackoff = backoff })
	driftCheckBackoff = []time.Duration{0}
	reporter := NewReporterWithTTY(&syncBuffer{}, true)
	_, _, err := headCommitWithRetry(context.Background(), &fakeFetcher{headErrs: []error{errors.New("no route")}, headStatuses: []int{0}, commitOID: "oid"},
		source.Source{Owner: "org", Repo: repo}, reporter)
	if err != nil {
		t.Fatal(err)
	}
	reporter.mu.Lock()
	status := reporter.spinMsg
	reporter.mu.Unlock()
	reporter.stopSpinner()
	namesOnly(t, status, "retrying drift check for org/repo (retry 1 of 1)")

	namesOnly(t, globalSourceGoneWarning(Provenance{Owner: "org", Repo: repo}, time.Now()), "the global config source org/repo returned 404")

	for _, fetcher := range []*fakeFetcher{{fetchErr: errors.New("no route")}, {}} {
		if _, err = fetchMarketplaceIntoInstance(context.Background(), fetcher, "org/"+repo, "org", repo, "v1", "tools", t.TempDir()); err == nil {
			t.Fatal("the fetch succeeded")
		}
		want := `extracting marketplace "org/repo": `
		if fetcher.fetchErr != nil {
			want = `fetching marketplace "org/repo" at v1: no route`
		}
		namesOnly(t, err.Error(), want)
	}

	before := lsRemoteOutput
	t.Cleanup(func() { lsRemoteOutput = before })
	lsRemoteOutput = func(*exec.Cmd) ([]byte, error) { return nil, errors.New("exit status 128") }
	if _, err = lsRemoteTips(context.Background(), "org", repo); err == nil {
		t.Fatal("the listing succeeded")
	}
	namesOnly(t, err.Error(), "listing the refs of org/repo: exit status 128")
}

// A login in a marketplace's source passes as its owner's name.
func TestMarketplaceMessagesShowTheSourceWithoutItsLogin(t *testing.T) {
	const source = "made-up-user:made-up-pw@host.invalid/tools"
	ctx := context.Background()
	noStableRelease(t)
	_, _, report, err := mapMarketplaceSourceWithIndex(ctx, source, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	namesOnly(t, report, `marketplace "host.invalid/tools" has no stable release`)

	failing := &github.APIClient{BaseURL: "https://api.invalid", HTTPClient: &http.Client{Transport: noRoute{}}}
	mc := config.MarketplaceConfig{Source: source, Track: "v1"}
	in := PluginSkillsInputs{InstanceRoot: t.TempDir(), Fetcher: failing}
	if _, err = ensureMarketplaceContent(ctx, in, "tools", mc); err == nil {
		t.Fatal("the fetch succeeded")
	}
	namesOnly(t, err.Error(), `marketplace "host.invalid/tools" at v1: `)

	for want, f := range map[string]FetchClient{
		`fetching marketplace "host.invalid/tools" at v1: GitHub returned 500`:        &answerFetcher{status: 500},
		`marketplace "host.invalid/tools" carries no .claude-plugin/marketplace.json`: &fakeFetcher{tarball: makeFakeTarball(t, map[string]string{"top/": "", "top/x": "x"})},
	} {
		in.Fetcher = f
		if _, err = ensureMarketplaceContent(ctx, in, "tools", mc); err == nil {
			t.Fatal("the fetch succeeded")
		}
		namesOnly(t, err.Error(), want)
	}
	if _, err = ensureMarketplaceContent(ctx, in, "tools", config.MarketplaceConfig{Source: madeUpURL}); err == nil {
		t.Fatal("the source was taken")
	}
	namesOnly(t, err.Error(), `marketplace source "`+madeUpShown+`" is not an "org/repo" reference`)

	// With the host's store in use, the commit is asked for first.
	workspaceRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspaceRoot, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(workspaceRoot, StateDir, WorkspaceConfigFile), "")
	in = PluginSkillsInputs{InstanceRoot: filepath.Join(workspaceRoot, "one"), Home: t.TempDir(), Fetcher: &fakeFetcher{headErr: errors.New("no route")}}
	if _, err = ensureMarketplaceContent(ctx, in, "tools", mc); err == nil {
		t.Fatal("the commit was found")
	}
	namesOnly(t, err.Error(), `resolving marketplace "host.invalid/tools" at v1: no route`)

	for source, want := range map[string]string{
		"repo:https://made-up-user:made-up-pw@host.invalid/r": `marketplace "repo:https://host.invalid/r": repo "<name>" is not managed`,
		"repo:made-up-user:made-up-pw@host.invalid/r":         `marketplace "repo:host.invalid/r": repo "<name>" is not managed`,
		"repo:made-up-token@host.invalid":                     `invalid repo ref "repo:<name>/<path>"`,
	} {
		_, err := ResolveMarketplaceSource(source, nil)
		if err == nil {
			t.Fatal("the source was taken")
		}
		namesOnly(t, err.Error(), want)
		_, err = buildSettingsDoc(BuildSettingsConfig{Marketplaces: []config.MarketplaceConfig{{Source: source}}})
		if err == nil {
			t.Fatal("the source was written")
		}
		namesOnly(t, err.Error(), `marketplace "`+shownurl.Marketplace(source)+`": `+want)
	}
}

// answerFetcher answers a tarball request with a status and a new name.
type answerFetcher struct {
	fakeFetcher
	status   int
	redirect *github.RenameRedirect
}

func (f *answerFetcher) FetchTarball(context.Context, string, string, string, string) (io.ReadCloser, string, int, *github.RenameRedirect, error) {
	return io.NopCloser(bytes.NewReader(f.tarball)), "", f.status, f.redirect, nil
}

func TestAnAnswerIsReportedWithoutTheLogin(t *testing.T) {
	const raw = "https://" + madeUpLogin + "@github.com/org/repo.git"
	src := source.Source{Owner: "org", Repo: "repo"}
	run := func(f *answerFetcher) (string, error) {
		out := &syncBuffer{}
		_, err := materializeAndSwap(context.Background(), filepath.Join(t.TempDir(), ".niwa"), src, raw, config.MarkerSet{}, f, NewReporterWithTTY(out, false))
		return out.String(), err
	}
	for status, want := range map[int]string{
		304: "fetch https://github.com/org/repo.git returned 304 unexpectedly",
		500: "fetch https://github.com/org/repo.git: github: FetchTarball returned 500",
	} {
		_, err := run(&answerFetcher{status: status})
		if err == nil {
			t.Fatal("the fetch succeeded")
		}
		namesOnly(t, err.Error(), want)
	}
	text, err := run(&answerFetcher{
		fakeFetcher: fakeFetcher{commitOID: "oid", tarball: makeFakeTarball(t, map[string]string{"top/": "", "top/niwa.toml": "x"})},
		status:      200,
		redirect:    &github.RenameRedirect{OldOwner: "made-up-user:made-up-pw@host.invalid", OldRepo: "repo", NewOwner: "org", NewRepo: "new?token=made-up"},
	})
	if err != nil {
		t.Fatal(err)
	}
	namesOnly(t, text, "source repo renamed from host.invalid/repo to org/new; ")
}

type noRoute struct{}

func (noRoute) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no route") }

// The two malformed sources pass as owner/repo on github.com.
func TestAMalformedSourceIsNamed(t *testing.T) {
	for raw, owner := range map[string]string{
		"git@:made-up-user:made-up-pw@github.com/acme/cfg":                  "made-up-user:made-up-pw@github.com",
		"https://github.com/https://made-up-user:made-up-pw@github.com/a/b": "https:",
	} {
		src, err := ParseSourceURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		if src.Owner != owner || !src.IsGitHub() {
			t.Fatalf("the source is %+v", src)
		}
		client := &github.APIClient{BaseURL: "https://api.invalid", HTTPClient: &http.Client{Transport: noRoute{}}}
		_, err = materializeAndSwap(context.Background(), filepath.Join(t.TempDir(), ".niwa"), src, raw, config.MarkerSet{}, client, nil)
		if err == nil {
			t.Fatal("the fetch succeeded")
		}
		namesOnly(t, err.Error(), "fetch the configured source: ")
	}
}

// The error of a fetch keeps the address out as the source's own text does.
func TestAFetchErrorShowsNoQuery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".niwa")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteMarker(t, dir, Provenance{
		SourceURL: "org/repo?token=made-up", Owner: "org", Repo: "repo?token=made-up",
		ResolvedCommit: "cached-oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
	})
	client := &github.APIClient{BaseURL: "https://host.invalid", HTTPClient: &http.Client{Transport: headOnly{}}}
	err := EnsureConfigSnapshot(context.Background(), dir, client, NewReporterWithTTY(&syncBuffer{}, false))
	if err == nil {
		t.Fatal("the fetch succeeded")
	}
	namesOnly(t, err.Error(), `EnsureConfigSnapshot: fetch org/repo: github: FetchTarball request failed: Get "https://host.invalid/repos/org/repo": no route`)
}

// headOnly answers the first request and fails the others, with none sent.
type headOnly struct{}

func (headOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.String(), "/tarball/") {
		return nil, errors.New("no route")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("new-oid")), Header: http.Header{}, Request: r}, nil
}

func TestRefusedSourcesAreShownWithoutTheLogin(t *testing.T) {
	const raw = "https://" + madeUpLogin + "@host.invalid/org"
	_, err := ParseSourceURL(raw)
	if err == nil {
		t.Fatal("the URL is taken")
	}
	namesOnly(t, err.Error(), `URL "https://host.invalid/org" missing owner/repo`)
	for slug, want := range map[string]string{
		"git@host.invalid:made-up-user:made-up-pw@host.invalid": `malformed SSH path "the configured source"`,
		"git@/made-up-user@made-up-pw@host.invalid":             `malformed SSH URL "the configured source"`,
	} {
		_, err := ParseSourceURL(slug)
		if err == nil {
			t.Fatalf("%q is taken", slug)
		}
		namesOnly(t, err.Error(), want)
	}
	_, _, err = EnsureOverlaySnapshot(context.Background(), raw, filepath.Join(t.TempDir(), "x"), nil, nil)
	if err == nil {
		t.Fatal("the overlay is taken")
	}
	namesOnly(t, err.Error(), `overlay: "https://host.invalid/org" names no repository`)

	for remote, want := range map[string]string{
		"https://" + madeUpLogin + "@host.invalid/org": `remote URL "https://host.invalid/org" has no owner/repo`,
		"https://made-up:pw@host.invalid:x/o/r":        `parse remote URL "origin"`,
		"https:///o/r?token=made-up":                   `remote URL "origin" has no host`,
		"git@host.invalid:made-up-user:made-up-pw@x":   `malformed SSH path "origin"`,
		"git@made-up-token/o/r":                        `malformed SSH remote "made-`,
	} {
		_, err := parseRemoteURLToSource(remote)
		if err == nil {
			t.Fatalf("%q is taken", remote)
		}
		if strings.HasPrefix(remote, "git@") {
			// What follows the @ is the host.
			if strings.Contains(err.Error(), "git@") {
				t.Errorf("%q holds what stands before the @", err)
			}
			continue
		}
		namesOnly(t, err.Error(), want)
	}
}

func TestOverlayMessagesShowTheURLWithoutItsLogin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	state := &InstanceState{OverlayURL: madeUpURL}
	_, _, err := overlayChosen(t.Context(), state, "")
	if err == nil {
		t.Fatal("the overlay was found")
	}
	namesOnly(t, err.Error(), "the workspace overlay "+madeUpShown+" ")
	state.OverlayURL = "https://" + madeUpLogin + "@host.invalid"
	_, _, err = overlayChosen(t.Context(), state, "")
	if err == nil {
		t.Fatal("the overlay was found")
	}
	namesOnly(t, err.Error(), `cannot parse overlay URL "https://host.invalid"`)
	state.OverlayURL = "ssh://deploy-user@host.invalid/org/repo"
	for ctx, want := range map[context.Context]string{
		t.Context():                    "locating the workspace overlay ssh://deploy-user@host.invalid/org/repo: ",
		childoutput.Apart(t.Context()): "locating the workspace overlay ssh://host.invalid/org/repo; ",
	} {
		_, _, err = overlayChosen(ctx, state, "")
		if err == nil || !strings.Contains(err.Error(), want) || childoutput.IsApart(ctx) && strings.Contains(err.Error(), "deploy-user") {
			t.Errorf("apart %v: the error is %v, want %q in it", childoutput.IsApart(ctx), err, want)
		}
	}

	out := &syncBuffer{}
	EmitRank2Notice(NoticeIDRank2Overlay, madeUpURL, NewReporterWithTTY(out, false))
	namesOnly(t, out.String(), "source "+madeUpShown+" uses")
}

func TestAFolderVariableIsNamedWithoutItsValue(t *testing.T) {
	t.Setenv("CODEX_HOME", "made-up-token")
	const want = "CODEX_HOME is set to a path that isn't absolute"
	_, err := CodexConfigPath(t.Context(), t.TempDir())
	if err == nil {
		t.Fatal("the value was taken")
	}
	namesOnly(t, err.Error(), want)
	_, reason := declaredMCPConfigPath(t.Context(), t.TempDir(), agentplan.MCPCollisionSpec{ConfigDirEnv: "CODEX_HOME", ConfigDir: []string{".codex"}, ConfigFile: "config.toml"})
	namesOnly(t, reason, want)
}

func TestTheWorktreeRepoVariableIsNamedWithoutItsValue(t *testing.T) {
	f := newHookFixture(t)
	t.Setenv(WorktreeRepoEnv, "made-up-token")
	_, err := ResolveHookTarget(f.alpha, f.alpha, "fix-x")
	if err == nil {
		t.Fatal("the value was taken")
	}
	namesOnly(t, err.Error(), "NIWA_WORKTREE_REPO names no repo cloned in this instance; set it to one of: koto, niwa")
}

// What follows repo:<name>/ is any text the configuration holds.
func TestAMarketplacesPathIsShownWithoutALogin(t *testing.T) {
	const source = "repo:tools/https://made-up-user:made-up-pw@host.invalid/y"
	const shown = "repo:<name>/<path>"

	_, err := ResolveMarketplaceSource(source, map[string]string{"tools": t.TempDir()})
	if err == nil {
		t.Fatal("the source was resolved")
	}
	namesOnly(t, err.Error(), `marketplace "`+shown+`": file not found in repo "tools"`)

	_, _, reports := rootHoistableConfig(nil, []config.MarketplaceConfig{{Source: source}})
	namesOnly(t, strings.Join(reports, "\n"), "no root-resolvable path ("+shown+")")

	cfg := &config.WorkspaceConfig{}
	cfg.Claude.Marketplaces = []config.MarketplaceConfig{{Source: "repo:tools/a", Track: "v1"}, {Source: source, Track: "v2"}}
	_, warnings := managedMarketplaces(cfg, []ClassifiedRepo{{Repo: github.Repo{Name: "tools", CloneURL: "https://host.invalid/org/tools"}}})
	namesOnly(t, strings.Join(warnings, "\n"), `marketplace "`+shown+`": repo "tools" is already tracked at "v1"`)

	remote := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@host.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", remote}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	err = syncManagedMarketplace(context.Background(), t.TempDir(), managedMarketplace{
		repo: "tools", cloneURL: remote, ref: "main", manifests: []string{strings.TrimPrefix(source, "repo:tools/")},
	})
	if err == nil {
		t.Fatal("the manifest was found")
	}
	namesOnly(t, err.Error(), "has no marketplace manifest at https://host.invalid/y")
}

func TestASourcesOrgIsShownWithoutALogin(t *testing.T) {
	const org = "https://made-up-user:made-up-pw@host.invalid/org"
	const shown = "https://host.invalid/org"
	ctx := context.Background()
	sources := []config.SourceConfig{{Org: org, Repos: []string{"r"}}}

	a := &Applier{GitHubClient: &github.APIClient{BaseURL: "https://api.invalid", HTTPClient: &http.Client{Transport: noRoute{}}}}
	_, err := a.discoverAllRepos(ctx, []config.SourceConfig{{Org: org}})
	if err == nil {
		t.Fatal("the repositories were listed")
	}
	namesOnly(t, err.Error(), `discovering repos for org "`+shown+`"`)
	_, err = a.discoverAllRepos(ctx, append(sources, sources...))
	if err == nil {
		t.Fatal("the name was taken twice")
	}
	namesOnly(t, err.Error(), `found in orgs "`+shown+`" and "`+shown+`"`)

	ws := &config.WorkspaceConfig{Sources: sources}
	_, err = MergeWorkspaceOverlay(ws, &config.WorkspaceOverlay{Sources: []config.OverlaySourceConfig{{Org: org, Repos: []string{"r"}}}}, t.TempDir())
	if err == nil {
		t.Fatal("the org was taken twice")
	}
	namesOnly(t, err.Error(), `overlay source org "`+shown+`" already exists`)

	ws.Sources = append(sources, config.SourceConfig{Org: "other"})
	if err = CheckVaultScopeAmbiguity(ws, &config.GlobalConfigOverride{}); err == nil {
		t.Fatal("no scope was asked for")
	}
	namesOnly(t, err.Error(), "(sources: "+shown+", other)")

	_, err = RunBootstrap(ctx, BootstrapParams{Src: source.Source{Host: "made-up-user:made-up-pw@host.invalid", Owner: "org", Repo: "repo"}})
	if err == nil {
		t.Fatal("the host was taken")
	}
	namesOnly(t, err.Error(), "got host=host.invalid")

	if _, err = ResolveCloneURL("made-up-user:made-up-pw@host.invalid/org/repo", "https"); err == nil {
		t.Fatal("the name was taken")
	}
	namesOnly(t, err.Error(), `invalid org/repo format: "host.invalid/org/repo"`)
}
