package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// runMakeCapturing runs workspace make with args and returns its standard
// output, everything written to standard error (the command's own stream and
// the process's, which the applier's reporter writes to), and its error.
func runMakeCapturing(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	f, ferr := os.CreateTemp(canonicalTempDir(t), "stderr")
	if ferr != nil {
		t.Fatal(ferr)
	}
	saved := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = saved }()

	cmd := newWorkspaceCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(append([]string{"make"}, args...))
	err = cmd.Execute()

	os.Stderr = saved
	_ = f.Close()
	process, rerr := os.ReadFile(f.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return out.String(), errOut.String() + string(process), err
}

// needGit skips a test that runs real git and sh.
func needGit(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"git", "sh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
}

// hasMakeLine reports whether one of docs holds every field in want.
func hasMakeLine(docs []map[string]any, want map[string]any) bool {
	for _, d := range docs {
		match := true
		for k, v := range want {
			if d[k] != v {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// madeRepos returns the repos list of the niwa.workspace.make/v1 document
// last in docs, failing unless the last line is one.
func madeRepos(t *testing.T, docs []map[string]any) []map[string]any {
	t.Helper()
	last := docs[len(docs)-1]
	if last["schema"] != clidoc.KindWorkspaceMake {
		t.Fatalf("the last line isn't %s: %v", clidoc.KindWorkspaceMake, last)
	}
	list, _ := last["repos"].([]any)
	repos := make([]map[string]any, 0, len(list))
	for _, r := range list {
		m, _ := r.(map[string]any)
		repos = append(repos, m)
	}
	return repos
}

// assertMakeKept fails unless the made workspace is on disk with its
// configuration, its registry entry and an instance state that lists each
// repository in cloned as cloned and each in failed as not.
func assertMakeKept(t *testing.T, folder string, cloned, failed []string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(folder, workspace.StateDir, workspace.WorkspaceConfigFile)); err != nil {
		t.Errorf("the configuration is gone: %v", err)
	}
	global, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatalf("reading the registry: %v", err)
	}
	if entry := global.LookupWorkspace("acme"); entry == nil || filepath.Clean(entry.Root) != folder {
		t.Errorf("registry entry = %+v, want one rooted at %s", entry, folder)
	}
	state, err := workspace.LoadState(filepath.Join(folder, "acme"))
	if err != nil {
		t.Fatalf("the instance's state is gone: %v", err)
	}
	for _, name := range cloned {
		if !state.Repos[name].Cloned {
			t.Errorf("%s's state = %+v, want cloned", name, state.Repos[name])
		}
	}
	for _, name := range failed {
		if s, ok := state.Repos[name]; !ok || s.Cloned {
			t.Errorf("%s's state = %+v (listed %v), want listed and not cloned", name, s, ok)
		}
	}
}

// A make run with one repository that clones and one with nothing at its
// URL makes the workspace anyway: the failed repository's repo-finished line
// says failed and unreachable, the clone and content steps finish ok, the
// last line lists both repositories in the order given with the failure's
// reason and detail, the instance is kept, and the run exits 7.
func TestWorkspaceMakeKeepsTheWorkspaceWhenACloneFails(t *testing.T) {
	needGit(t)
	makeEnv(t)
	good := "file://" + authFixtureRepo(t)
	missing := "file://" + filepath.Join(canonicalTempDir(t), "missing.git")
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, _, err := runMakeCapturing(t, "--json", "--repo", good, "--repo", missing, "acme", folder)
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
	}
	if !strings.Contains(err.Error(), "missing (unreachable)") {
		t.Errorf("the error doesn't name the failed repository and its reason: %v", err)
	}
	docs := schemaLines(t, out)
	for _, want := range []map[string]any{
		{"event": "repo-finished", "repo": "missing", "outcome": clidoc.OutcomeFailed, "reason": clidoc.CloneReasonUnreachable},
		{"event": "repo-finished", "repo": "fixture", "outcome": clidoc.OutcomeCloned},
		{"event": "step-finished", "step": "clone", "result": "ok"},
		{"event": "step-finished", "step": "content", "result": "ok"},
	} {
		if !hasMakeLine(docs, want) {
			t.Errorf("no line holds %v:\n%s", want, out)
		}
	}
	if hasMakeLine(docs, map[string]any{"schema": clidoc.KindRefusal}) {
		t.Errorf("the run printed a refusal:\n%s", out)
	}

	repos := madeRepos(t, docs)
	if len(repos) != 2 {
		t.Fatalf("the last line lists %d repositories, want 2: %v", len(repos), repos)
	}
	if r := repos[0]; r["name"] != "fixture" || r["group"] != "repos" || r["outcome"] != clidoc.OutcomeCloned || r["reason"] != nil || r["detail"] != nil {
		t.Errorf("first repository = %v, want fixture cloned with no reason or detail", r)
	}
	if r := repos[1]; r["name"] != "missing" || r["group"] != "repos" || r["outcome"] != clidoc.OutcomeFailed || r["reason"] != clidoc.CloneReasonUnreachable {
		t.Errorf("second repository = %v, want missing failed and unreachable", r)
	} else if d, _ := r["detail"].(string); d == "" {
		t.Errorf("the failed repository has no detail: %v", r)
	}

	assertMakeKept(t, folder, []string{"fixture"}, []string{"missing"})
	if _, err := os.Stat(filepath.Join(folder, "acme", "repos", "fixture", "README")); err != nil {
		t.Errorf("the clone that worked has no README: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(folder, "acme", "repos", "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something is at the failed repository's path: %v", err)
	}
}

// Without --json the same run prints nothing on standard output, says on
// standard error which repository didn't clone and why, and exits 7.
func TestWorkspaceMakeTextModeExitsSevenOnAFailedClone(t *testing.T) {
	needGit(t)
	makeEnv(t)
	good := "file://" + authFixtureRepo(t)
	missing := "file://" + filepath.Join(canonicalTempDir(t), "missing.git")
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, stderr, err := runMakeCapturing(t, "--repo", good, "--repo", missing, "acme", folder)
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, stderr)
	}
	if out != "" {
		t.Errorf("standard output isn't empty:\n%s", out)
	}
	for _, want := range []string{"cloned fixture", "could not clone missing (unreachable)", "made workspace acme"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("standard error doesn't say %q:\n%s", want, stderr)
		}
	}
	if !strings.Contains(err.Error(), "missing (unreachable)") {
		t.Errorf("the error line doesn't name the failed repository and its reason: %v", err)
	}
	assertMakeKept(t, folder, []string{"fixture"}, []string{"missing"})
}

// When no repository clones, the workspace is still made: the configuration,
// the registry entry and the instance stay, every repository is listed
// failed, and the run exits 7.
func TestWorkspaceMakeKeepsTheWorkspaceWhenEveryCloneFails(t *testing.T) {
	needGit(t)
	makeEnv(t)
	dir := canonicalTempDir(t)
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, _, err := runMakeCapturing(t, "--json",
		"--repo", "file://"+filepath.Join(dir, "first.git"),
		"--repo", "file://"+filepath.Join(dir, "second.git"),
		"acme", folder)
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
	}
	repos := madeRepos(t, schemaLines(t, out))
	if len(repos) != 2 || repos[0]["name"] != "first" || repos[1]["name"] != "second" {
		t.Fatalf("the last line lists %v, want first then second", repos)
	}
	for _, r := range repos {
		if r["outcome"] != clidoc.OutcomeFailed || r["reason"] != clidoc.CloneReasonUnreachable {
			t.Errorf("repository %v, want failed and unreachable", r)
		}
	}
	assertMakeKept(t, folder, nil, []string{"first", "second"})
}

// A clone failure doesn't keep a run some other step fails: with one clone
// failing and the content step failing on the one that cloned, the run ends
// in the failed refusal with exit 1 and takes back everything it made. The
// content step fails because that repository holds a file named .claude, where
// niwa's settings need a folder.
func TestWorkspaceMakeRollsBackAContentFailureAfterAFailedClone(t *testing.T) {
	needGit(t)
	makeEnv(t)
	bare := authFixtureRepo(t)
	failContentStep(t, bare)
	good := "file://" + bare
	missing := "file://" + filepath.Join(canonicalTempDir(t), "missing.git")
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, _, err := runMakeCapturing(t, "--json", "--repo", good, "--repo", missing, "acme", folder)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
	}
	docs := schemaLines(t, out)
	last := docs[len(docs)-1]
	if last["schema"] != clidoc.KindRefusal || last["reason"] != clidoc.ReasonFailed || last["detail"] != makeFailureDetail {
		t.Errorf("last line = %v, want a failed refusal with the fixed detail", last)
	}
	if len(docs) < 2 {
		t.Fatalf("no line before the refusal:\n%s", out)
	}
	if prev := docs[len(docs)-2]; prev["event"] != "step-finished" || prev["step"] != "content" || prev["result"] != "failed" {
		t.Errorf("line before the refusal = %v, want the content step finished failed", prev)
	}
	if !hasMakeLine(docs, map[string]any{"event": "repo-finished", "repo": "missing", "outcome": clidoc.OutcomeFailed}) {
		t.Errorf("the clone failure wasn't reported:\n%s", out)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the rollback left %s behind: %v", folder, entriesOf(t, folder))
	}
	if global, err := config.LoadGlobalConfig(); err == nil && global.LookupWorkspace("acme") != nil {
		t.Error("the rollback left the registry entry")
	}
}

// A clone whose .git/info is a file can't take niwa's ignore entries. A made
// workspace writes no value into it, so that is a warning naming the repository
// and the file, and the make goes on.
func TestWorkspaceMakeGoesOnWithoutIgnoreEntries(t *testing.T) {
	needGit(t)
	gitconfig := makeEnv(t)
	url := "file://" + authFixtureRepo(t)
	folder := filepath.Join(canonicalTempDir(t), "ws")

	templates := canonicalTempDir(t)
	if err := os.WriteFile(filepath.Join(templates, "info"), []byte("not a directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitconfig, []byte("[init]\n\ttemplateDir = "+templates+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, stderr, err := runMakeCapturing(t, "--json", "--repo", url, "acme", folder)
	if err != nil {
		t.Fatalf("the make failed: %v\n%s\n%s", err, out, stderr)
	}
	repos := madeRepos(t, schemaLines(t, out))
	if len(repos) != 1 || repos[0]["outcome"] != clidoc.OutcomeCloned {
		t.Errorf("the last line lists %v, want one cloned repository", repos)
	}
	clone := filepath.Join(folder, "acme", "repos", "fixture")
	for _, want := range []string{
		"warning: fixture: git can't be told to ignore niwa's files there",
		filepath.Join(clone, ".git", "info", "exclude"),
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("standard error doesn't hold %q:\n%s", want, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(clone, ".claude", "settings.local.json")); err != nil {
		t.Errorf("the content step didn't write the settings: %v", err)
	}
	assertMakeKept(t, folder, []string{"fixture"}, nil)
}

// A clone URL that git's own configuration rewrites to carry user
// information fails without that information reaching standard output,
// standard error or the error line.
func TestWorkspaceMakeKeepsRewrittenUserInfoOffBothStreams(t *testing.T) {
	needGit(t)
	gitconfig := makeEnv(t)
	bare := authFixtureRepo(t)
	good := "file://" + bare
	httpURL := basicAuthGitServer(t, bare)
	base := httpURL[:strings.LastIndex(httpURL, "/")+1]
	scheme, hostPart, _ := strings.Cut(base, "://")
	rewrite := "[url \"" + scheme + "://u:wrong-s3cret@" + hostPart + "\"]\n\tinsteadOf = " + base + "\n"
	if err := os.WriteFile(gitconfig, []byte(rewrite), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(canonicalTempDir(t), "ws")

	out, stderr, err := runMakeCapturing(t, "--json", "--repo", good, "--repo", "name=web,url="+httpURL, "acme", folder)
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out, stderr)
	}
	if !hasMakeLine(schemaLines(t, out), map[string]any{"event": "repo-finished", "repo": "web", "outcome": clidoc.OutcomeFailed, "reason": clidoc.CloneReasonUnreachable}) {
		t.Errorf("web isn't reported failed and unreachable:\n%s", out)
	}
	for stream, text := range map[string]string{"standard output": out, "standard error": stderr, "the error": err.Error()} {
		if strings.Contains(text, "s3cret") {
			t.Errorf("%s carries the user information:\n%s", stream, text)
		}
	}
}
