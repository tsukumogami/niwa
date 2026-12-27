package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// authFixtureRepo makes a bare repository with one commit, readable over
// git's dumb HTTP protocol, and returns its path.
func authFixtureRepo(t *testing.T) string {
	t.Helper()
	root := canonicalTempDir(t)
	work := filepath.Join(root, "work")
	bare := filepath.Join(root, "fixture.git")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	run(work, "init", "--quiet", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "README")
	run(work, "commit", "--quiet", "-m", "initial")
	run(root, "clone", "--quiet", "--bare", work, bare)
	run(bare, "update-server-info")
	return bare
}

// basicAuthGitServer serves the directory holding bare over HTTP and answers
// 401, asking for basic auth, to any request without user u and password
// s3cret. It returns the repository's URL.
func basicAuthGitServer(t *testing.T, bare string) string {
	t.Helper()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("u:s3cret"))
	files := http.FileServer(http.Dir(filepath.Dir(bare)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/" + filepath.Base(bare)
}

// makeEnv gives a make run a sandboxed home and configuration, no Claude
// Code binary, and a caller environment that would answer any prompt: an
// askpass program that prints the server's credentials and prompts left on.
// It returns the git configuration file the run reads.
func makeEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", canonicalTempDir(t))
	t.Setenv("XDG_CONFIG_HOME", canonicalTempDir(t))
	t.Setenv("XDG_STATE_HOME", canonicalTempDir(t))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	orig := provision.LookClaude
	provision.LookClaude = func() (string, error) { return "", errors.New("no claude in this test") }
	t.Cleanup(func() { provision.LookClaude = orig })

	answering := filepath.Join(canonicalTempDir(t), "askpass")
	script := "#!/bin/sh\ncase \"$1\" in *sername*) echo u ;; *) echo s3cret ;; esac\n"
	if err := os.WriteFile(answering, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", answering)
	t.Setenv("SSH_ASKPASS", answering)
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GCM_INTERACTIVE", "always")

	gitconfig := filepath.Join(canonicalTempDir(t), "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return gitconfig
}

// runMakeBounded runs workspace make with args and fails the test if it
// hasn't returned within the bound, so a run that waits on a prompt fails
// rather than hangs.
func runMakeBounded(t *testing.T, args ...string) (string, error) {
	t.Helper()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := runWorkspaceCommand(t, append([]string{"make", "--json"}, args...)...)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-time.After(2 * time.Minute):
		t.Fatal("workspace make didn't return in two minutes")
		return "", nil
	}
}

// schemaLines parses out as JSON Lines, failing unless every line is one
// JSON object with a schema field.
func schemaLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var docs []map[string]any
	for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("line %d isn't JSON: %v\n%s", i+1, err, out)
		}
		if _, ok := doc["schema"].(string); !ok {
			t.Fatalf("line %d has no schema: %s", i+1, line)
		}
		docs = append(docs, doc)
	}
	return docs
}

// A make run reaches a repository behind HTTP basic auth through the
// credential helper the user configured. Without the helper the clone fails
// at once, even though the caller's own askpass program would have answered:
// the repository is listed failed and unreachable, the instance is kept with
// it not cloned, and the run exits 7.
func TestWorkspaceMakeCredentialHelperAnswers(t *testing.T) {
	for _, bin := range []string{"git", "sh"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	url := basicAuthGitServer(t, authFixtureRepo(t))

	t.Run("with a helper", func(t *testing.T) {
		gitconfig := makeEnv(t)
		helper := "[credential]\n\thelper = \"!f() { echo username=u; echo password=s3cret; }; f\"\n"
		if err := os.WriteFile(gitconfig, []byte(helper), 0o644); err != nil {
			t.Fatal(err)
		}
		folder := filepath.Join(canonicalTempDir(t), "ws")
		out, err := runMakeBounded(t, "--repo", url, "acme", folder)
		if wsExitCode(err) != 0 {
			t.Fatalf("exit = %d (%v), want 0\n%s", wsExitCode(err), err, out)
		}
		docs := schemaLines(t, out)
		if got := docs[len(docs)-1]["schema"]; got != clidoc.KindWorkspaceMake {
			t.Errorf("last line's schema = %v, want %s", got, clidoc.KindWorkspaceMake)
		}
		if _, err := os.Stat(filepath.Join(folder, "acme", "repos", "fixture", "README")); err != nil {
			t.Errorf("the clone has no README: %v", err)
		}
		if strings.Contains(out, "s3cret") {
			t.Error("the password reached standard output")
		}
	})

	t.Run("without a helper", func(t *testing.T) {
		makeEnv(t)
		folder := filepath.Join(canonicalTempDir(t), "ws")
		out, err := runMakeBounded(t, "--repo", url, "acme", folder)
		if wsExitCode(err) != clidoc.ExitIncomplete {
			t.Fatalf("exit = %d (%v), want %d\n%s", wsExitCode(err), err, clidoc.ExitIncomplete, out)
		}
		docs := schemaLines(t, out)
		last := docs[len(docs)-1]
		if last["schema"] != clidoc.KindWorkspaceMake {
			t.Fatalf("last line = %v, want the made workspace", last)
		}
		repos, _ := last["repos"].([]any)
		if len(repos) != 1 {
			t.Fatalf("the last line lists %d repositories, want 1: %v", len(repos), last)
		}
		repo, _ := repos[0].(map[string]any)
		if repo["name"] != "fixture" || repo["outcome"] != clidoc.OutcomeFailed || repo["reason"] != clidoc.CloneReasonUnreachable {
			t.Errorf("repository = %v, want fixture failed and unreachable", repo)
		}
		state, err := workspace.LoadState(filepath.Join(folder, "acme"))
		if err != nil {
			t.Fatalf("the instance wasn't kept: %v", err)
		}
		if s, ok := state.Repos["fixture"]; !ok || s.Cloned {
			t.Errorf("fixture's state = %+v (listed %v), want listed and not cloned", s, ok)
		}
		if strings.Contains(out, "s3cret") {
			t.Error("the password reached standard output")
		}
	})
}
