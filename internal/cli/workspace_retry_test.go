package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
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
	// The retry took the instance lock once and released it: a second take
	// inside it would have been refused as its own holder, and a missed
	// release would leave it held.
	assertLockFree(t, instancePath)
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
			orig := instancelock.TryFunc
			instancelock.TryFunc = func(string, string) (func(), error) {
				return nil, fmt.Errorf("%w by niwa destroy (pid 1)", workspace.ErrLockHeld)
			}
			t.Cleanup(func() { instancelock.TryFunc = orig })
		}},
		{name: "a half-made instance", args: []string{"--workspace", folder, "acme", "missing"}, reason: clidoc.ReasonInstanceLocked, setup: func(t *testing.T) {
			restoreStateAfter(t, instancePath)
			setLifecycle(t, instancePath, workspace.LifecycleProvisioning)
		}},
		{name: "a half-removed instance", args: []string{"--workspace", folder, "acme", "missing"}, reason: clidoc.ReasonInstanceLocked, setup: func(t *testing.T) {
			restoreStateAfter(t, instancePath)
			setLifecycle(t, instancePath, workspace.LifecycleRemoving)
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

// retryFolderTree returns every entry under root, keyed by its path relative
// to root, with its mode and its content or link target, leaving out the
// entries at or below any relative path in skip. Two trees are equal only
// when nothing outside skip was added, removed or changed.
func retryFolderTree(t *testing.T, root string, skip ...string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		for _, s := range skip {
			if rel == s {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			entry += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + string(data)
		}
		tree[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// retryTreeChanges returns one line for each entry added, removed or changed
// between before and after, so an empty result means the trees are equal.
func retryTreeChanges(before, after map[string]string) []string {
	var changes []string
	for rel, entry := range before {
		if got, ok := after[rel]; !ok {
			changes = append(changes, rel+" is gone")
		} else if got != entry {
			changes = append(changes, rel+" changed")
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			changes = append(changes, rel+" was added")
		}
	}
	return changes
}

// retryEditConfig replaces the first old after the first anchor in the
// workspace configuration at folder, failing the test when either isn't
// there.
func retryEditConfig(t *testing.T, folder, anchor, old, replacement string) {
	t.Helper()
	path := filepath.Join(folder, workspace.StateDir, workspace.WorkspaceConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	at := strings.Index(text, anchor)
	if at < 0 {
		t.Fatalf("the configuration has no %q:\n%s", anchor, text)
	}
	rel := strings.Index(text[at:], old)
	if rel < 0 {
		t.Fatalf("the configuration has no %q after %q:\n%s", old, anchor, text)
	}
	i := at + rel
	text = text[:i] + replacement + text[i+len(old):]
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A configuration entry niwa workspace make would never have written is
// refused before any clone with make's reason word, exit 1 and one line,
// the workspace folder byte-identical afterwards. A URL with a password
// never reaches either stream or the error line.
func TestWorkspaceRetryRefusesAHandEditedEntry(t *testing.T) {
	const password = "hand-edited-pw"
	cases := []struct {
		name   string
		repo   string
		edit   func(t *testing.T, folder, missingURL string)
		reason string
	}{
		{name: "a URL with a password", repo: "missing", reason: clidoc.ReasonURLCredentials, edit: func(t *testing.T, folder, missingURL string) {
			retryEditConfig(t, folder, "[repos.missing]", `"`+missingURL+`"`, `"https://u:`+password+`@example.invalid/o/missing.git"`)
		}},
		{name: "a URL with a query", repo: "missing", reason: clidoc.ReasonURLCredentials, edit: func(t *testing.T, folder, missingURL string) {
			retryEditConfig(t, folder, "[repos.missing]", `"`+missingURL+`"`, `"https://example.invalid/o/missing.git?token=`+password+`"`)
		}},
		{name: "a URL that starts with a dash", repo: "missing", reason: clidoc.ReasonURLInvalid, edit: func(t *testing.T, folder, missingURL string) {
			retryEditConfig(t, folder, "[repos.missing]", `"`+missingURL+`"`, `"-uhack"`)
		}},
		{name: "a name that breaks the grammar", repo: "_missing", reason: clidoc.ReasonRepoNameInvalid, edit: func(t *testing.T, folder, _ string) {
			retryEditConfig(t, folder, "[repos.missing]", "[repos.missing]", "[repos._missing]")
		}},
		{name: "a group that leaves the instance", repo: "missing", reason: clidoc.ReasonGroupNameInvalid, edit: func(t *testing.T, folder, _ string) {
			retryEditConfig(t, folder, "[repos.missing]", `group = "repos"`, `group = ".."`)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			folder, _, absent := madeForRetry(t, "missing")
			c.edit(t, folder, "file://"+absent["missing"])
			before := retryFolderTree(t, folder)

			out, stderr, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", c.repo)
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1\n%s\n%s", wsExitCode(err), err, out, stderr)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != c.reason || doc.Command != verbWorkspaceRetry {
				t.Errorf("refusal = %+v, want %s from workspace retry", doc, c.reason)
			}
			if changes := retryTreeChanges(before, retryFolderTree(t, folder)); len(changes) != 0 {
				t.Errorf("the refusal changed the workspace: %v", changes)
			}
			for stream, text := range map[string]string{"standard output": out, "standard error": stderr, "the error line": err.Error()} {
				if strings.Contains(text, password) {
					t.Errorf("%s carries the URL's secret:\n%s", stream, text)
				}
			}

			// Text mode refuses the same way and keeps the secret off both
			// streams too.
			stdout, stderr, err := runRetryCapturing(t, "--workspace", folder, "acme", c.repo)
			if wsExitCode(err) != 1 {
				t.Fatalf("text exit = %d (%v), want 1", wsExitCode(err), err)
			}
			if strings.Contains(stdout+stderr+err.Error(), password) {
				t.Errorf("text mode carries the URL's secret:\n%s\n%s", stdout, stderr)
			}
		})
	}
}

// A group directory that is a symlink is refused before any clone, whether
// its target is a directory outside the instance holding a file or isn't
// there at all: exit 1, repo-path-occupied, the link and what it points at
// unchanged, and nothing cloned through it.
func TestWorkspaceRetryRefusesASymlinkedGroupDirectory(t *testing.T) {
	for _, dangling := range []bool{false, true} {
		name := "pointing at a directory outside the instance"
		if dangling {
			name = "pointing at nothing"
		}
		t.Run(name, func(t *testing.T) {
			folder, fixture, absent := madeForRetry(t, "missing")
			bareCloneFor(t, fixture, absent["missing"])
			instancePath := filepath.Join(folder, "acme")
			groupDir := filepath.Join(instancePath, "repos")
			outside := filepath.Join(canonicalTempDir(t), "elsewhere")
			if err := os.Rename(groupDir, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			target := outside
			if dangling {
				target = filepath.Join(canonicalTempDir(t), "nothing-here")
			}
			if err := os.Symlink(target, groupDir); err != nil {
				t.Fatal(err)
			}
			outsideBefore := retryFolderTree(t, outside)
			before := retryFolderTree(t, folder)

			out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != clidoc.ReasonRepoPathOccupied {
				t.Errorf("refusal = %+v, want %s", doc, clidoc.ReasonRepoPathOccupied)
			}
			if changes := retryTreeChanges(outsideBefore, retryFolderTree(t, outside)); len(changes) != 0 {
				t.Errorf("the directory the link points at changed: %v", changes)
			}
			if changes := retryTreeChanges(before, retryFolderTree(t, folder)); len(changes) != 0 {
				t.Errorf("the workspace changed: %v", changes)
			}
			if got, err := os.Readlink(groupDir); err != nil || got != target {
				t.Errorf("the group link is now %q (%v), want it pointing at %s", got, err, target)
			}
			if dangling {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the retry made the link's target: %v", err)
				}
			}
		})
	}
}

// A content step that fails after the clone ends the run with the content
// step closed as failed and then one failed refusal with the fixed detail,
// exit 1. The instance is back as it was outside the repository
// directories, the retried directory, which the run made, is gone, the other
// repository's files are unchanged, and the state still records the
// repository not cloned.
func TestWorkspaceRetryRestoresTheInstanceWhenAContentStepFails(t *testing.T) {
	folder, fixture, absent := madeForRetry(t, "missing")
	bareCloneFor(t, fixture, absent["missing"])
	instancePath := filepath.Join(folder, "acme")
	statePath := filepath.Join(instancePath, workspace.StateDir, workspace.StateFile)
	if err := os.WriteFile(filepath.Join(instancePath, "notes.md"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A template whose info is a file makes the clone's .git/info a file,
	// so recording the git exclude coverage, a content step, fails.
	templates := canonicalTempDir(t)
	if err := os.WriteFile(filepath.Join(templates, "info"), []byte("not a directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[init]\n\ttemplateDir = "+templates+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fixtureGit := filepath.Join("repos", filepath.Base(strings.TrimSuffix(fixture, ".git")), ".git")
	before := retryFolderTree(t, instancePath, fixtureGit)
	stateBefore, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	out, stderr, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s\n%s", wsExitCode(err), err, out, stderr)
	}
	docs := schemaLines(t, out)
	last := docs[len(docs)-1]
	if last["schema"] != clidoc.KindRefusal || last["reason"] != clidoc.ReasonFailed || last["detail"] != retryFailureDetail {
		t.Errorf("last line = %v, want a failed refusal with the fixed detail", last)
	}
	if len(docs) < 2 {
		t.Fatalf("no line before the refusal:\n%s", out)
	}
	if prev := docs[len(docs)-2]; prev["event"] != "step-finished" || prev["step"] != "content" || prev["result"] != "failed" {
		t.Errorf("line before the refusal = %v, want the content step finished failed", prev)
	}
	if !retryLineHolds(docs, map[string]any{"event": "repo-finished", "repo": "missing", "outcome": clidoc.OutcomeCloned}) {
		t.Errorf("the clone didn't finish before the failure:\n%s", out)
	}

	if changes := retryTreeChanges(before, retryFolderTree(t, instancePath, fixtureGit)); len(changes) != 0 {
		t.Errorf("the instance wasn't restored: %v", changes)
	}
	if _, err := os.Lstat(filepath.Join(instancePath, "repos", "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory the retry made is still there: %v", err)
	}
	stateAfter, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stateBefore, stateAfter) {
		t.Error("the instance's state changed")
	}
}

// An instance whose .niwa/instance.json doesn't parse is instance-unknown,
// exit 1, and the file is byte-identical afterwards.
func TestWorkspaceRetryRefusesAnUnparseableState(t *testing.T) {
	folder, _, _ := madeForRetry(t, "missing")
	statePath := filepath.Join(folder, "acme", workspace.StateDir, workspace.StateFile)
	broken := []byte("{\"instance_name\": \"acme\", not json\n")
	if err := os.WriteFile(statePath, broken, 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonInstanceUnknown {
		t.Errorf("refusal = %+v, want %s", doc, clidoc.ReasonInstanceUnknown)
	}
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, broken) {
		t.Errorf("the state file went from %q to %q", broken, after)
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

// A retry of an instance whose lock another command holds waits for the
// lock, then refuses as busy, and the instance's state is as it was. A retry
// that tried the lock once, or never took it, fails this.
func TestWorkspaceRetryWaitsForAHeldLockThenRefuses(t *testing.T) {
	folder, _, _ := madeForRetry(t, "missing")
	instancePath := filepath.Join(folder, "acme")
	statePath := filepath.Join(instancePath, workspace.StateDir, workspace.StateFile)
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	hold, err := instancelock.Take(instancePath, "apply")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	start := time.Now()
	out, _, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	took := time.Since(start)
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s", wsExitCode(err), err, out)
	}
	doc := decodeRefusal(t, []byte(out))
	if doc.Reason != clidoc.ReasonInstanceLocked {
		t.Errorf("reason = %s, want %s", doc.Reason, clidoc.ReasonInstanceLocked)
	}
	if !strings.Contains(out, "busy") {
		t.Errorf("the refusal doesn't say the instance is busy:\n%s", out)
	}
	if took < instanceLockWait-instanceLockWait/10 {
		t.Errorf("retry refused after %v, before the %v lock wait ran out", took, instanceLockWait)
	}
	after, err := os.ReadFile(statePath)
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("the refused retry changed the instance's state (%v)", err)
	}
}

// A retry doesn't refresh the snapshot, so a marker that can't be read reaches
// its check for plaintext secrets. The retry stops there, before the clone,
// and its message names no flag, since the command takes none. Once the value
// is a vault reference, the same retry runs to its end.
func TestWorkspaceRetryStopsForPlaintextBesideAnUnreadableMarker(t *testing.T) {
	const configValue, markerValue = "config-value-0451", "marker-value-0451"
	folder, fixture, absent := madeForRetry(t, "missing")
	bareCloneFor(t, fixture, absent["missing"])
	withFakeVaultBackendForCLI(t)
	niwaDir := filepath.Join(folder, workspace.StateDir)
	marker := filepath.Join(niwaDir, workspace.ProvenanceFile)
	markerText := "owner = " + markerValue + "\n"
	if err := os.WriteFile(marker, []byte(markerText), 0o644); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(niwaDir, workspace.WorkspaceConfigFile)
	made, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(made) + "\n[vault.provider]\nkind = \"fake\"\n\n[vault.provider.values]\nAPI_KEY = \"vault-value-0451\"\n\n[env.secrets]\nAPI_KEY = \"" + configValue + "\"\n"
	if err := os.WriteFile(configPath, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}

	out, stderr, err := runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing")
	if wsExitCode(err) != 1 {
		t.Fatalf("exit = %d (%v), want 1\n%s\n%s", wsExitCode(err), err, out, stderr)
	}
	for _, want := range []string{marker + ", line 1: not valid TOML", "API_KEY", "vault://"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
	all := out + stderr + err.Error()
	for _, unwanted := range []string{configValue, markerValue, "--allow-plaintext-secrets"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the output holds %q:\n%s", unwanted, all)
		}
	}
	repoDir := filepath.Join(folder, "acme", "repos", "missing")
	if _, err := os.Lstat(repoDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stopped retry left %s: %v", repoDir, err)
	}

	retryEditConfig(t, folder, "[env.secrets]", configValue, "vault://API_KEY")
	if out, stderr, err = runRetryCapturing(t, "--json", "--workspace", folder, "acme", "missing"); err != nil {
		t.Fatalf("the retry with a vault reference: %v\n%s\n%s", err, out, stderr)
	}
	if _, err := os.Lstat(filepath.Join(repoDir, ".git")); err != nil {
		t.Errorf("the repository isn't cloned: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != markerText {
		t.Errorf("the marker changed: %q, %v", got, err)
	}
}
