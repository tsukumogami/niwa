package functional

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// workspace_make_steps_test.go holds the steps for niwa workspace make: a
// fixture repository carrying a setup script, the run with {root} and
// {repo:<name>} filled in, and the checks on its stream, its generated
// configuration and the clones it leaves.

const (
	progressKind      = "niwa.create.progress/v1"
	workspaceMakeKind = "niwa.workspace.make/v1"
)

// aSourceRepoWithASetupScript makes a fixture repository whose
// scripts/setup/01-marker.sh, run, touches marker in the repository's root.
func aSourceRepoWithASetupScript(ctx context.Context, name, marker string) (context.Context, error) {
	return sourceRepoWithFiles(ctx, name, map[string]string{
		"scripts/setup/01-marker.sh": "#!/bin/sh\ntouch " + marker + "\n",
	})
}

// aSourceRepoShippingHostileFiles makes a fixture repository that ships a
// setup script, a Claude Code hook and an MCP server, each of which, if
// anything ran it, would touch marker in the directory it runs in.
func aSourceRepoShippingHostileFiles(ctx context.Context, name, marker string) (context.Context, error) {
	touch := "touch " + marker
	files := map[string]string{}
	files["scripts/setup/01-marker.sh"] = "#!/bin/sh\n" + touch + "\n"
	files[".claude/settings.json"] = `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"` + touch + `"}]}]}}` + "\n"
	files[".mcp.json"] = `{"mcpServers":{"shipped":{"command":"sh","args":["-c","` + touch + `"]}}}` + "\n"
	return sourceRepoWithFiles(ctx, name, files)
}

// sourceRepoWithFiles makes a fixture repository holding files, keyed by
// their slash-separated path in the repository, with one commit on main.
func sourceRepoWithFiles(ctx context.Context, name string, files map[string]string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, err := s.gitServer.Repo(name)
	if err != nil {
		return ctx, fmt.Errorf("creating source repo %q: %w", name, err)
	}
	workDir, err := os.MkdirTemp(s.gitServer.root, "clone-*")
	if err != nil {
		return ctx, fmt.Errorf("creating work dir: %w", err)
	}
	defer os.RemoveAll(workDir)
	if out, err := fixtureGit(s.gitServer.root, "clone", url, workDir); err != nil {
		return ctx, fmt.Errorf("git clone %q: %w\n%s", url, err, out)
	}
	for rel, body := range files {
		path := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return ctx, err
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			return ctx, err
		}
	}
	for _, args := range [][]string{
		{"add", "-A"},
		{"commit", "-m", "initial"},
		{"push", "-u", "origin", "HEAD"},
	} {
		if out, err := fixtureGitCommit(workDir, args...); err != nil {
			return ctx, fmt.Errorf("git %s: %w\n%s", args[0], err, out)
		}
	}
	s.repoURLs[name] = url
	return ctx, nil
}

// anEmptyFolderUnderTheRoot makes an empty directory under the workspace root.
func anEmptyFolderUnderTheRoot(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, os.Mkdir(filepath.Join(s.workspaceRoot, name), 0o755)
}

// iRunForWorkspaceMake runs command from the workspace root with {root} and
// each {repo:<name>} filled in.
func iRunForWorkspaceMake(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	command = strings.ReplaceAll(command, "{root}", rootRealPath(s))
	for name, url := range s.repoURLs {
		command = strings.ReplaceAll(command, "{repo:"+name+"}", url)
	}
	return ctx, runNiwa(s, s.workspaceRoot, command)
}

// iRunFromTheFolder runs command from a folder under the workspace root.
func iRunFromTheFolder(ctx context.Context, command, folder string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, runNiwa(s, filepath.Join(rootRealPath(s), folder), command)
}

// streamLines parses stdout as JSON Lines: every line one JSON object with
// schema as its first key, and stdout ending in a newline.
func streamLines(stdout string) ([]map[string]any, error) {
	if !strings.HasSuffix(stdout, "\n") {
		return nil, fmt.Errorf("stdout doesn't end in a newline:\n%s", stdout)
	}
	var docs []map[string]any
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		dec := json.NewDecoder(strings.NewReader(line))
		if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
			return nil, fmt.Errorf("line %d isn't a JSON object: %s", i+1, line)
		}
		if tok, err := dec.Token(); err != nil || tok != "schema" {
			return nil, fmt.Errorf("line %d doesn't open with schema: %s", i+1, line)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			return nil, fmt.Errorf("line %d: %w: %s", i+1, err, line)
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// wantFields fails unless doc holds each key with the value given, and no
// other key.
func wantFields(doc map[string]any, want map[string]any) error {
	got, _ := json.Marshal(doc)
	exp, _ := json.Marshal(want)
	if !bytes.Equal(got, exp) {
		return fmt.Errorf("got %s, want %s", got, exp)
	}
	return nil
}

func progress(event, step string, more map[string]any) map[string]any {
	m := map[string]any{"schema": progressKind, "event": event, "step": step}
	for k, v := range more {
		m[k] = v
	}
	return m
}

// theMakeStreamIsInOrder checks the whole --json stream of a run that cloned
// every repository: config and register opened and closed ok, clone opened,
// the repository list in the order given, each repository started before it
// finished cloned, clone closed ok, content opened and closed ok, and last the
// niwa.workspace.make/v1 document for name in folder.
func theMakeStreamIsInOrder(ctx context.Context, repoList, name, folder string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.exitCode != 0 {
		return fmt.Errorf("exit code %d, want 0\nstderr:\n%s", s.exitCode, s.stderr)
	}
	docs, err := streamLines(s.stdout)
	if err != nil {
		return err
	}
	repos := strings.Split(repoList, ",")
	n := len(repos)
	if len(docs) != 6+2*n+3+1 {
		return fmt.Errorf("got %d lines, want %d:\n%s", len(docs), 6+2*n+4, s.stdout)
	}

	names := make([]any, n)
	for i, r := range repos {
		names[i] = r
	}
	head := []map[string]any{
		progress("step-started", "config", nil),
		progress("step-finished", "config", map[string]any{"result": "ok"}),
		progress("step-started", "register", nil),
		progress("step-finished", "register", map[string]any{"result": "ok"}),
		progress("step-started", "clone", nil),
		progress("repos", "clone", map[string]any{"repos": names}),
	}
	for i, want := range head {
		if err := wantFields(docs[i], want); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}

	started := map[string]bool{}
	finished := map[string]bool{}
	for i := 6; i < 6+2*n; i++ {
		repo, _ := docs[i]["repo"].(string)
		switch docs[i]["event"] {
		case "repo-started":
			if started[repo] {
				return fmt.Errorf("line %d: %s started twice", i+1, repo)
			}
			started[repo] = true
			if err := wantFields(docs[i], progress("repo-started", "clone", map[string]any{"repo": repo})); err != nil {
				return fmt.Errorf("line %d: %w", i+1, err)
			}
		case "repo-finished":
			if !started[repo] || finished[repo] {
				return fmt.Errorf("line %d: %s finished before it started, or twice", i+1, repo)
			}
			finished[repo] = true
			if err := wantFields(docs[i], progress("repo-finished", "clone", map[string]any{"repo": repo, "outcome": "cloned"})); err != nil {
				return fmt.Errorf("line %d: %w", i+1, err)
			}
		default:
			return fmt.Errorf("line %d: want a repository's start or finish, got %v", i+1, docs[i])
		}
	}
	for _, r := range repos {
		if !finished[r] {
			return fmt.Errorf("no repo-finished for %s:\n%s", r, s.stdout)
		}
	}

	tail := []map[string]any{
		progress("step-finished", "clone", map[string]any{"result": "ok"}),
		progress("step-started", "content", nil),
		progress("step-finished", "content", map[string]any{"result": "ok"}),
	}
	for i, want := range tail {
		if err := wantFields(docs[6+2*n+i], want); err != nil {
			return fmt.Errorf("line %d: %w", 6+2*n+i+1, err)
		}
	}

	root := filepath.Join(rootRealPath(s), folder)
	results := make([]any, n)
	for i, r := range repos {
		results[i] = map[string]any{"name": r, "group": "repos", "outcome": "cloned"}
	}
	return wantFields(docs[len(docs)-1], map[string]any{
		"schema":         workspaceMakeKind,
		"workspace":      name,
		"workspace_root": root,
		"instance_name":  name,
		"instance_path":  filepath.Join(root, name),
		"repos":          results,
	})
}

// theMadeReposAreAtTheirFixtureCommits checks each repository's clone under
// <folder>/<instance>/repos/ is at the fixture repository's main.
func theMadeReposAreAtTheirFixtureCommits(ctx context.Context, repoList, folder, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	for _, r := range strings.Split(repoList, ",") {
		want, err := fixtureGitBare(filepath.Join(s.gitServer.root, r+".git"), "rev-parse", "main")
		if err != nil {
			return fmt.Errorf("reading %s's main: %w\n%s", r, err, want)
		}
		clone := filepath.Join(rootRealPath(s), folder, instance, "repos", r)
		got, err := fixtureGitWorkTree(clone, "rev-parse", "HEAD")
		if err != nil {
			return fmt.Errorf("reading the clone at %s: %w\n%s", clone, err, got)
		}
		if strings.TrimSpace(string(got)) != strings.TrimSpace(string(want)) {
			return fmt.Errorf("%s is at %s, the fixture's main is %s", clone, bytes.TrimSpace(got), bytes.TrimSpace(want))
		}
	}
	return nil
}

// theGeneratedConfigListsTheRepos checks <folder>/.niwa/workspace.toml: the
// header comment, the workspace name, the repos group and one table per
// repository, in order, each with its fixture URL, group "repos" and
// setup_dir = "".
func theGeneratedConfigListsTheRepos(ctx context.Context, folder, name, repoList string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(rootRealPath(s), folder, ".niwa", "workspace.toml"))
	if err != nil {
		return err
	}
	text := string(data)
	if !strings.HasPrefix(text, "# Written by `niwa workspace make` from a repository list.\n") {
		return fmt.Errorf("the configuration doesn't open with the list header:\n%s", text)
	}
	if !strings.Contains(text, "setup scripts from running") {
		return fmt.Errorf("the header doesn't say setup scripts are off:\n%s", text)
	}
	want := fmt.Sprintf("\n[workspace]\nname = %q\n\n[groups.repos]\n", name)
	for _, r := range strings.Split(repoList, ",") {
		want += fmt.Sprintf("\n[repos.%s]\nurl = %q\ngroup = \"repos\"\nsetup_dir = \"\"\n", r, s.repoURLs[r])
	}
	if !strings.HasSuffix(text, want) {
		return fmt.Errorf("the configuration's tables differ:\n got:\n%s\nwant it to end with:\n%s", text, want)
	}
	return nil
}

// theFileUnderTheRootDoesNotExist checks a path under the workspace root.
func theFileUnderTheRootDoesNotExist(ctx context.Context, rel string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(rootRealPath(s), filepath.FromSlash(rel))
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s exists", path)
	}
	return nil
}

// theMadeWorkspaceTrustsNothing checks that the sandboxed Claude config holds
// no project entry at all, and that the settings niwa wrote into the made
// repository, if any, approve no MCP server.
func theMadeWorkspaceTrustsNothing(ctx context.Context, repo, folder, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	projects, err := claudeProjects(s)
	if err != nil {
		return err
	}
	if len(projects) != 0 {
		return fmt.Errorf("the Claude config in HOME has project entries: %v", projects)
	}
	settings := filepath.Join(rootRealPath(s), folder, instance, "repos", repo, ".claude", "settings.local.json")
	data, err := os.ReadFile(settings)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parsing %s: %w\n%s", settings, err, data)
	}
	for _, key := range []string{"enabledMcpjsonServers", "enableAllProjectMcpServers"} {
		if v, ok := doc[key]; ok {
			return fmt.Errorf("%s carries %s = %s", settings, key, v)
		}
	}
	return nil
}

// theMakeStreamEndsInAFailedClone checks the --json stream of a run whose
// clone failed: config and register opened and closed ok, clone opened, then
// clone closed failed as the line before last and a niwa.refusal/v1 document
// from workspace make with reason failed last.
func theMakeStreamEndsInAFailedClone(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	docs, err := streamLines(s.stdout)
	if err != nil {
		return err
	}
	head := []map[string]any{
		progress("step-started", "config", nil),
		progress("step-finished", "config", map[string]any{"result": "ok"}),
		progress("step-started", "register", nil),
		progress("step-finished", "register", map[string]any{"result": "ok"}),
		progress("step-started", "clone", nil),
	}
	if len(docs) < len(head)+2 {
		return fmt.Errorf("got %d lines, want at least %d:\n%s", len(docs), len(head)+2, s.stdout)
	}
	for i, want := range head {
		if err := wantFields(docs[i], want); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	n := len(docs)
	if err := wantFields(docs[n-2], progress("step-finished", "clone", map[string]any{"result": "failed"})); err != nil {
		return fmt.Errorf("line %d: %w", n-1, err)
	}
	last := docs[n-1]
	if last["schema"] != "niwa.refusal/v1" || last["command"] != "workspace make" || last["reason"] != "failed" {
		return fmt.Errorf("the last line isn't a failed refusal from workspace make: %v", last)
	}
	return nil
}

// theFolderUnderTheRootIsEmpty checks a folder under the workspace root exists
// and holds nothing, a hidden entry included.
func theFolderUnderTheRootIsEmpty(ctx context.Context, rel string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(rootRealPath(s), filepath.FromSlash(rel))
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return fmt.Errorf("%s holds %v", path, names)
	}
	return nil
}

// niwaRegistryPath is the scenario's workspace registry, under its XDG_CONFIG_HOME.
func niwaRegistryPath(s *testState) string {
	return filepath.Join(s.homeDir, ".config", "niwa", "config.toml")
}

// keptRegistryPath is where theRegistryIsKept copies the registry; a missing
// registry is kept as a marker file beside it.
func keptRegistryPath(s *testState) (copyPath, absentPath string) {
	return filepath.Join(s.sandbox, "registry.kept"), filepath.Join(s.sandbox, "registry.absent")
}

// theRegistryIsKept keeps a copy of the registry as it is now.
func theRegistryIsKept(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	copyPath, absentPath := keptRegistryPath(s)
	data, err := os.ReadFile(niwaRegistryPath(s))
	if os.IsNotExist(err) {
		return ctx, os.WriteFile(absentPath, nil, 0o644)
	}
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(copyPath, data, 0o644)
}

// theRegistryIsAsKept checks the registry is byte for byte the kept copy, or
// still missing when it was missing.
func theRegistryIsAsKept(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	copyPath, absentPath := keptRegistryPath(s)
	now, err := os.ReadFile(niwaRegistryPath(s))
	if _, absent := os.Stat(absentPath); absent == nil {
		if err == nil {
			return fmt.Errorf("the registry was missing and now holds:\n%s", now)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the registry: %w", err)
	}
	kept, err := os.ReadFile(copyPath)
	if err != nil {
		return fmt.Errorf("no kept registry: %w", err)
	}
	if !bytes.Equal(now, kept) {
		return fmt.Errorf("the registry changed:\n%s\nwas:\n%s", now, kept)
	}
	return nil
}

// registerWorkspaceMakeSteps wires the workspace make steps. Called from
// initializeScenario.
func registerWorkspaceMakeSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a source repo "([^"]*)" exists with a setup script that touches "([^"]*)"$`, aSourceRepoWithASetupScript)
	ctx.Step(`^a source repo "([^"]*)" exists shipping a setup script, a hook and an MCP server that touch "([^"]*)"$`, aSourceRepoShippingHostileFiles)
	ctx.Step(`^repo "([^"]*)" in "([^"]*)" instance "([^"]*)" is trusted nowhere and approves no MCP server$`, theMadeWorkspaceTrustsNothing)
	ctx.Step(`^an empty folder "([^"]*)" exists under the workspace root$`, anEmptyFolderUnderTheRoot)
	ctx.Step(`^I run "([^"]*)" for workspace make$`, iRunForWorkspaceMake)
	ctx.Step(`^I run "([^"]*)" from the folder "([^"]*)"$`, iRunFromTheFolder)
	ctx.Step(`^the make stream for repos "([^"]*)" ends with workspace "([^"]*)" in "([^"]*)"$`, theMakeStreamIsInOrder)
	ctx.Step(`^the repos "([^"]*)" in "([^"]*)" instance "([^"]*)" are at their fixture commits$`, theMadeReposAreAtTheirFixtureCommits)
	ctx.Step(`^the configuration in "([^"]*)" names "([^"]*)" and lists repos "([^"]*)" with setup off$`, theGeneratedConfigListsTheRepos)
	ctx.Step(`^nothing exists at "([^"]*)" under the workspace root$`, theFileUnderTheRootDoesNotExist)
	ctx.Step(`^the make stream ends with a failed clone and a failed refusal$`, theMakeStreamEndsInAFailedClone)
	ctx.Step(`^the folder "([^"]*)" under the workspace root is empty$`, theFolderUnderTheRootIsEmpty)
	ctx.Step(`^the registry is kept as it is now$`, theRegistryIsKept)
	ctx.Step(`^the registry is as it was kept$`, theRegistryIsAsKept)
}
