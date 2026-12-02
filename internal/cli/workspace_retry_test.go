package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// runRetryCapturing runs workspace retry with args and returns its standard
// output, everything written to standard error (the command's own stream and
// the process's, which the applier's reporter writes to), and its error.
func runRetryCapturing(t *testing.T, args ...string) (stdout, stderr string, err error) {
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
	cmd.SetArgs(append([]string{"retry"}, args...))
	err = cmd.Execute()

	os.Stderr = saved
	_ = f.Close()
	process, rerr := os.ReadFile(f.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return out.String(), errOut.String() + string(process), err
}

// madeForRetry makes the workspace acme in a new folder with the fixture
// repository and one repository for each name in missing, whose URL has
// nothing behind it, so the make exits 7 with each of them not cloned. It
// returns the folder, the fixture's bare repository and the path each
// missing URL points at.
func madeForRetry(t *testing.T, missing ...string) (folder, fixture string, absent map[string]string) {
	t.Helper()
	needGit(t)
	makeEnv(t)
	fixture = authFixtureRepo(t)
	dir := canonicalTempDir(t)
	folder = filepath.Join(canonicalTempDir(t), "ws")
	args := []string{"--json", "--repo", "file://" + fixture}
	absent = map[string]string{}
	for _, name := range missing {
		absent[name] = filepath.Join(dir, name+".git")
		args = append(args, "--repo", "file://"+absent[name])
	}
	out, _, err := runMakeCapturing(t, append(args, "acme", folder)...)
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("make exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
	}
	return folder, fixture, absent
}

// bareCloneFor puts a bare clone of src at dst, so a URL that had nothing
// behind it now clones.
func bareCloneFor(t *testing.T, src, dst string) {
	t.Helper()
	if out, err := exec.Command("git", "clone", "--quiet", "--bare", src, dst).CombinedOutput(); err != nil {
		t.Fatalf("git clone --bare: %v\n%s", err, out)
	}
}

// retryResultRepos returns the repos list of the niwa.workspace.retry/v1
// document last in docs, failing unless the last line is one.
func retryResultRepos(t *testing.T, docs []map[string]any) []map[string]any {
	t.Helper()
	last := docs[len(docs)-1]
	if last["schema"] != clidoc.KindWorkspaceRetry {
		t.Fatalf("the last line isn't %s: %v", clidoc.KindWorkspaceRetry, last)
	}
	list, _ := last["repos"].([]any)
	repos := make([]map[string]any, 0, len(list))
	for _, r := range list {
		m, _ := r.(map[string]any)
		repos = append(repos, m)
	}
	return repos
}

// retryLineHolds reports whether one of docs holds every field in want.
func retryLineHolds(docs []map[string]any, want map[string]any) bool {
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

// A retry of a repository whose URL now has a repository behind it clones
// it, reports clone, content and state, lists every repository cloned, and
// exits 0.
func TestWorkspaceRetryClonesTheFailedRepository(t *testing.T) {
	folder, fixture, absent := madeForRetry(t, "missing")
	bareCloneFor(t, fixture, absent["missing"])

	out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	if err != nil {
		t.Fatalf("retry: %v\n%s", err, out)
	}
	docs := schemaLines(t, out)
	for _, want := range []map[string]any{
		{"event": "repos", "step": "clone"},
		{"event": "repo-finished", "repo": "missing", "outcome": clidoc.OutcomeCloned},
		{"event": "step-finished", "step": "clone", "result": "ok"},
		{"event": "step-finished", "step": "content", "result": "ok"},
		{"event": "step-finished", "step": "state", "result": "ok"},
	} {
		if !retryLineHolds(docs, want) {
			t.Errorf("no line holds %v:\n%s", want, out)
		}
	}
	if retryLineHolds(docs, map[string]any{"event": "repo-started", "repo": "fixture"}) {
		t.Errorf("the retry cloned the other repository:\n%s", out)
	}
	last := docs[len(docs)-1]
	instancePath := filepath.Join(folder, "acme")
	if last["workspace_root"] != folder || last["instance_name"] != "acme" || last["instance_path"] != instancePath || last["repo"] != "missing" {
		t.Errorf("result = %v, want the workspace, the instance and the repository", last)
	}
	repos := retryResultRepos(t, docs)
	if len(repos) != 2 || repos[0]["name"] != "fixture" || repos[1]["name"] != "missing" {
		t.Fatalf("the result lists %v, want fixture then missing", repos)
	}
	for _, r := range repos {
		if r["outcome"] != clidoc.OutcomeCloned || r["group"] != "repos" || r["reason"] != nil {
			t.Errorf("repository %v, want cloned in repos", r)
		}
	}
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Repos["missing"].Cloned || !state.Repos["fixture"].Cloned {
		t.Errorf("repos = %+v, want both cloned", state.Repos)
	}
	if _, err := os.Stat(filepath.Join(instancePath, "repos", "missing", "README")); err != nil {
		t.Errorf("the retried clone has no README: %v", err)
	}
}

// A directory the retry didn't create survives a failed retry. The
// repository is recorded not cloned and its directory is there and empty, so
// the occupied refusal doesn't apply, and its URL still has nothing behind
// it. The run exits 7 with the repository failed, the directory is still
// there, and the state still says not cloned.
func TestWorkspaceRetryKeepsADirectoryItDidNotCreate(t *testing.T) {
	folder, _, _ := madeForRetry(t, "missing")
	instancePath := filepath.Join(folder, "acme")
	dir := filepath.Join(instancePath, "repos", "missing")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
	}
	repos := retryResultRepos(t, schemaLines(t, out))
	if len(repos) != 2 || repos[1]["name"] != "missing" || repos[1]["outcome"] != clidoc.OutcomeFailed || repos[1]["reason"] != clidoc.CloneReasonUnreachable {
		t.Errorf("the result lists %v, want missing failed and unreachable", repos)
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		t.Errorf("the directory the retry didn't create is gone: %v", err)
	}
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Repos["missing"].Cloned {
		t.Errorf("missing's state = %+v, want cloned false", state.Repos["missing"])
	}
}

// A repository the retry didn't try and that still isn't cloned is
// not-tried, and the run exits 7 even though the retried one cloned. Without
// --json standard output stays empty and standard error names it.
func TestWorkspaceRetryListsAnUntriedRepository(t *testing.T) {
	folder, fixture, absent := madeForRetry(t, "first", "second")
	bareCloneFor(t, fixture, absent["first"])

	out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "first")
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
	}
	repos := retryResultRepos(t, schemaLines(t, out))
	want := [][2]string{{"fixture", clidoc.OutcomeCloned}, {"first", clidoc.OutcomeCloned}, {"second", clidoc.OutcomeNotTried}}
	if len(repos) != len(want) {
		t.Fatalf("the result lists %v, want %v", repos, want)
	}
	for i, w := range want {
		if repos[i]["name"] != w[0] || repos[i]["outcome"] != w[1] {
			t.Errorf("repository %d = %v, want %s %s", i, repos[i], w[0], w[1])
		}
	}
	if !strings.Contains(err.Error(), "second (not-tried)") {
		t.Errorf("the error doesn't name the untried repository: %v", err)
	}

	// Text mode: the same instance, second retried and failing again.
	stdout, stderr, err := runRetryCapturing(t, "--workspace", folder, "acme", "second")
	if wsExitCode(err) != clidoc.ExitIncomplete {
		t.Fatalf("text exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, stderr)
	}
	if stdout != "" {
		t.Errorf("standard output isn't empty:\n%s", stdout)
	}
	if !strings.Contains(stderr, "could not clone second (unreachable)") {
		t.Errorf("standard error doesn't name the failure:\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "second (unreachable)") {
		t.Errorf("the error line doesn't name the failed repository and its reason: %v", err)
	}
}

// Each refusal is the only line, names its reason and the request, exits 1,
// and leaves the instance's state and the repository's directory as they
// were.
func TestWorkspaceRetryRefusals(t *testing.T) {
	folder, _, _ := madeForRetry(t, "missing")
	instancePath := filepath.Join(folder, "acme")
	statePath := filepath.Join(instancePath, workspace.StateDir, workspace.StateFile)
	outside := canonicalTempDir(t)

	cases := []struct {
		name   string
		args   []string
		setup  func(t *testing.T)
		reason string
	}{
		{name: "no instance of that name", args: []string{"--workspace", folder, "nope", "missing"}, reason: clidoc.ReasonInstanceUnknown},
		{name: "no repository of that name", args: []string{"--workspace", folder, "acme", "nope"}, reason: clidoc.ReasonRepoUnknown},
		{name: "a cloned repository", args: []string{"--workspace", folder, "acme", "fixture"}, reason: clidoc.ReasonRepoCloned},
		{name: "a directory holding a file", args: []string{"--workspace", folder, "acme", "missing"}, reason: clidoc.ReasonRepoPathOccupied, setup: func(t *testing.T) {
			dir := filepath.Join(instancePath, "repos", "missing")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
		}},
		{name: "a held lock", args: []string{"--workspace", folder, "acme", "missing"}, reason: clidoc.ReasonInstanceLocked, setup: func(t *testing.T) {
			orig := tryInstanceLockFunc
			tryInstanceLockFunc = func(string, string) (func(), error) {
				return nil, fmt.Errorf("%w by niwa destroy (pid 1)", workspace.ErrLockHeld)
			}
			t.Cleanup(func() { tryInstanceLockFunc = orig })
		}},
		{name: "an unregistered workspace", args: []string{"--workspace", "nowhere", "acme", "missing"}, reason: clidoc.ReasonWorkspaceUnknown},
		{name: "outside any workspace", args: []string{"acme", "missing"}, reason: clidoc.ReasonNotInWorkspace, setup: func(t *testing.T) {
			t.Chdir(outside)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.setup != nil {
				c.setup(t)
			}
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(instancePath, "repos", "missing")
			entriesBefore := fmt.Sprint(entriesOf(t, dir))

			out, _, err := runRetryCapturing(t, append([]string{"--json"}, c.args...)...)
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != c.reason || doc.Command != verbWorkspaceRetry {
				t.Errorf("refusal = %+v, want %s from workspace retry", doc, c.reason)
			}
			n := len(c.args)
			if doc.Request["instance"] != c.args[n-2] || doc.Request["repo"] != c.args[n-1] {
				t.Errorf("request = %v, want the instance and the repository", doc.Request)
			}
			if !strings.HasSuffix(err.Error(), "("+c.reason+")") {
				t.Errorf("the error line doesn't end with the reason: %v", err)
			}
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("the instance's state changed")
			}
			if got := fmt.Sprint(entriesOf(t, dir)); got != entriesBefore {
				t.Errorf("the repository's directory went from %s to %s", entriesBefore, got)
			}
		})
	}
}

// A wrong command line exits 2 and prints nothing on standard output, with
// or without --json.
func TestWorkspaceRetryUsage(t *testing.T) {
	probeRegistry(t, "")
	for _, args := range [][]string{
		{"retry", "--json"},
		{"retry", "--json", "acme"},
		{"retry", "--json", "acme", "web", "extra"},
		{"retry", "--json", "", "web"},
		{"retry", "--json", "acme", "--", "-web"},
		{"retry", "--json", "--workspace", "", "acme", "web"},
		{"retry", "--json", "--bogus", "acme", "web"},
		{"retry", "--json", "acme", "web", "--workspace"},
		{"retry", "acme"},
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
