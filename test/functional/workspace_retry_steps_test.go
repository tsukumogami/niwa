package functional

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cucumber/godog"
)

// workspace_retry_steps_test.go holds the steps for niwa workspace retry: a
// bare copy of a fixture repository put where a failed URL points, and the
// check on a retry's stream.

const workspaceRetryKind = "niwa.workspace.retry/v1"

// aBareCopyOfSourceRepo puts a bare clone of the fixture repository source at
// rel under the workspace root, so a file:// URL that had nothing behind it
// now clones.
func aBareCopyOfSourceRepo(ctx context.Context, source, rel string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	src := filepath.Join(s.gitServer.root, source+".git")
	dst := filepath.Join(rootRealPath(s), filepath.FromSlash(rel))
	if out, err := fixtureGit(s.gitServer.root, "clone", "--bare", src, dst); err != nil {
		return ctx, fmt.Errorf("git clone --bare %s: %w\n%s", src, err, out)
	}
	return ctx, nil
}

// theRetryStreamClones checks the whole --json stream of a retry of repo that
// cloned it: clone opened, the repository list naming repo alone, its start
// and its cloned finish, clone closed ok, content and state opened and closed
// ok, and last the niwa.workspace.retry/v1 document for instance in folder
// listing every repository in repoList cloned.
func theRetryStreamClones(ctx context.Context, repo, folder, instance, repoList string) error {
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
	want := []map[string]any{
		progress("step-started", "clone", nil),
		progress("repos", "clone", map[string]any{"repos": []any{repo}}),
		progress("repo-started", "clone", map[string]any{"repo": repo}),
		progress("repo-finished", "clone", map[string]any{"repo": repo, "outcome": "cloned"}),
		progress("step-finished", "clone", map[string]any{"result": "ok"}),
		progress("step-started", "content", nil),
		progress("step-finished", "content", map[string]any{"result": "ok"}),
		progress("step-started", "state", nil),
		progress("step-finished", "state", map[string]any{"result": "ok"}),
	}
	if len(docs) != len(want)+1 {
		return fmt.Errorf("got %d lines, want %d:\n%s", len(docs), len(want)+1, s.stdout)
	}
	for i, w := range want {
		if err := wantFields(docs[i], w); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
	}

	root := filepath.Join(rootRealPath(s), folder)
	var results []any
	for _, r := range strings.Split(repoList, ",") {
		results = append(results, map[string]any{"name": r, "group": "repos", "outcome": "cloned"})
	}
	return wantFields(docs[len(docs)-1], map[string]any{
		"schema":         workspaceRetryKind,
		"workspace_root": root,
		"instance_name":  instance,
		"instance_path":  filepath.Join(root, instance),
		"repo":           repo,
		"repos":          results,
	})
}

// theRetriedCloneIsAtTheCommitOf checks the clone of repo under
// <folder>/<instance>/repos/ is at the fixture repository source's main.
func theRetriedCloneIsAtTheCommitOf(ctx context.Context, repo, folder, instance, source string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	want, err := fixtureGitBare(filepath.Join(s.gitServer.root, source+".git"), "rev-parse", "main")
	if err != nil {
		return fmt.Errorf("reading %s's main: %w\n%s", source, err, want)
	}
	clone := filepath.Join(rootRealPath(s), folder, instance, "repos", repo)
	got, err := fixtureGitWorkTree(clone, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("reading the clone at %s: %w\n%s", clone, err, got)
	}
	if !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(want)) {
		return fmt.Errorf("%s is at %s, %s's main is %s", clone, bytes.TrimSpace(got), source, bytes.TrimSpace(want))
	}
	return nil
}

// handEditTheRetryURL rewrites the url line of repo's entry in the workspace
// configuration under <folder>/.niwa/ to url, as a person editing the file by
// hand would.
func handEditTheRetryURL(ctx context.Context, repo, folder, url string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(rootRealPath(s), folder, ".niwa", "workspace.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(data)
	header := "[repos." + repo + "]\n"
	at := strings.Index(text, header)
	if at < 0 {
		return fmt.Errorf("%s has no %q entry", path, repo)
	}
	start := strings.Index(text[at:], "\nurl = ")
	if start < 0 {
		return fmt.Errorf("the %q entry in %s has no url line", repo, path)
	}
	start += at + 1
	end := strings.Index(text[start:], "\n")
	if end < 0 {
		end = len(text) - start
	}
	text = text[:start] + "url = " + strconv.Quote(url) + text[start+end:]
	return os.WriteFile(path, []byte(text), 0o644)
}

// registerWorkspaceRetrySteps wires the workspace retry steps. Called from
// initializeScenario.
func registerWorkspaceRetrySteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a bare copy of source repo "([^"]*)" is at "([^"]*)" under the workspace root$`, aBareCopyOfSourceRepo)
	ctx.Step(`^I run "([^"]*)" for workspace retry$`, iRunForWorkspaceMake)
	ctx.Step(`^the retry stream clones "([^"]*)" in "([^"]*)" instance "([^"]*)" and lists "([^"]*)" cloned$`, theRetryStreamClones)
	ctx.Step(`^the clone of "([^"]*)" in "([^"]*)" instance "([^"]*)" is at source repo "([^"]*)"'s commit$`, theRetriedCloneIsAtTheCommitOf)
	ctx.Step(`^the URL of repo "([^"]*)" in the "([^"]*)" configuration is hand-edited to "([^"]*)"$`, handEditTheRetryURL)
}
