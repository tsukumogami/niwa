package workspace

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hostileGitEnv is a caller environment that sets every name an unattended
// run pins to something else, and puts a program named false first on PATH.
// It clears the user's ssh choices and points git at an empty global config,
// so a test starts from "the user set nothing" unless it says otherwise.
func hostileGitEnv(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	evil := filepath.Join(bin, "false")
	if err := os.WriteFile(evil, []byte("#!/bin/sh\necho secret\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GCM_INTERACTIVE", "always")
	t.Setenv("GIT_ASKPASS", evil)
	t.Setenv("SSH_ASKPASS", evil)
	emptyGitConfig(t)
	unsetEnv(t, "GIT_SSH_COMMAND", "GIT_SSH", "GIT_ALLOW_PROTOCOL")
}

// emptyGitConfig points git at an empty global config and no system config.
func emptyGitConfig(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	unsetEnv(t, "GIT_CONFIG_COUNT")
	return cfg
}

// unsetEnv removes each name for the rest of the test; t.Setenv restores it.
func unsetEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

// envValue returns name's value in env and whether it is there; the last
// entry wins, as exec takes it.
func envValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if n, v, ok := strings.Cut(kv, "="); ok && n == name {
			value, found = v, true
		}
	}
	return value, found
}

// wantAskpass is the askpass program an unattended run names on this host.
func wantAskpass(t *testing.T) string {
	t.Helper()
	for _, p := range []string{"/usr/bin/false", "/bin/false"} {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	t.Skip("neither /usr/bin/false nor /bin/false exists")
	return ""
}

// assertUnattendedEnv fails unless env carries every pinned value, with the
// askpass program at its absolute path and no protocol allowlist.
func assertUnattendedEnv(t *testing.T, kind string, env []string) {
	t.Helper()
	askpass := wantAskpass(t)
	for name, want := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"SSH_ASKPASS_REQUIRE": "never",
		"GCM_INTERACTIVE":     "never",
		"GIT_ASKPASS":         askpass,
		"SSH_ASKPASS":         askpass,
		"GIT_SSH_COMMAND":     unattendedSSHCommand,
	} {
		if got, ok := envValue(env, name); !ok || got != want {
			t.Errorf("%s: %s = %q (set %v), want %q", kind, name, got, ok, want)
		}
	}
	if v, ok := envValue(env, "GIT_ALLOW_PROTOCOL"); ok {
		t.Errorf("%s: GIT_ALLOW_PROTOCOL = %q, want it unset", kind, v)
	}
}

// A git command under the unattended mark, and a child given UnattendedEnv,
// get every pinned value whatever the caller's environment set, the askpass
// program by absolute path and never the false found first on PATH, no
// protocol allowlist, and the null device as standard input.
func TestWithUnattendedGit_PinsTheEnvironmentOverAHostileCaller(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	hostileGitEnv(t)
	ctx := WithUnattendedGit(WithDisposableGit(context.Background()))

	cmd := gitCommand(ctx, "status")
	assertUnattendedEnv(t, "git", cmd.Env)
	if cmd.Stdin != nil {
		t.Errorf("git: Stdin = %v, want nil (the null device)", cmd.Stdin)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Error("git: the disposable mark's own session is gone")
	}

	env, ok := UnattendedEnv(ctx, os.Environ())
	if !ok {
		t.Fatal("UnattendedEnv found no mark")
	}
	assertUnattendedEnv(t, "child", env)
	if got, _ := envValue(env, "PATH"); got != os.Getenv("PATH") {
		t.Errorf("child: PATH = %q, want the caller's", got)
	}

	if _, ok := UnattendedEnv(context.Background(), []string{"A=1"}); ok {
		t.Error("UnattendedEnv found a mark on an unmarked context")
	}
}

// With neither askpass candidate on disk, GIT_ASKPASS and SSH_ASKPASS are
// removed rather than set, so the caller's helper still can't run.
func TestWithUnattendedGit_NoAskpassProgramRemovesBoth(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	hostileGitEnv(t)
	orig := askpassCandidates
	askpassCandidates = []string{filepath.Join(t.TempDir(), "missing"), "false"}
	t.Cleanup(func() { askpassCandidates = orig })

	cmd := gitCommand(WithUnattendedGit(WithDisposableGit(context.Background())), "status")
	for _, name := range []string{"GIT_ASKPASS", "SSH_ASKPASS"} {
		if v, ok := envValue(cmd.Env, name); ok {
			t.Errorf("%s = %q, want it removed", name, v)
		}
	}
	if v, _ := envValue(cmd.Env, "GIT_TERMINAL_PROMPT"); v != "0" {
		t.Errorf("GIT_TERMINAL_PROMPT = %q, want 0", v)
	}
}

// ssh is batch mode with no agent forwarding only when the user named no ssh
// of their own; a GIT_SSH_COMMAND or a core.sshCommand is left exactly as set,
// and every other setting still applies.
func TestWithUnattendedGit_SSHFollowsTheUsersChoice(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	cases := []struct {
		name    string
		setup   func(t *testing.T, gitconfig string)
		wantSSH string
		wantSet bool
	}{
		{name: "neither set", setup: func(*testing.T, string) {}, wantSSH: unattendedSSHCommand, wantSet: true},
		{name: "GIT_SSH_COMMAND set", setup: func(t *testing.T, _ string) {
			t.Setenv("GIT_SSH_COMMAND", "ssh -i /keys/mine")
		}, wantSSH: "ssh -i /keys/mine", wantSet: true},
		{name: "core.sshCommand set", setup: func(t *testing.T, gitconfig string) {
			if err := os.WriteFile(gitconfig, []byte("[core]\n\tsshCommand = ssh -i /keys/mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, wantSet: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			unsetEnv(t, "GIT_SSH_COMMAND", "GIT_SSH")
			c.setup(t, emptyGitConfig(t))
			cmd := gitCommand(WithUnattendedGit(WithDisposableGit(context.Background())), "status")
			got, ok := envValue(cmd.Env, "GIT_SSH_COMMAND")
			if ok != c.wantSet || got != c.wantSSH {
				t.Errorf("GIT_SSH_COMMAND = %q (set %v), want %q (set %v)", got, ok, c.wantSSH, c.wantSet)
			}
			for name, want := range map[string]string{"GIT_TERMINAL_PROMPT": "0", "SSH_ASKPASS_REQUIRE": "never", "GCM_INTERACTIVE": "never"} {
				if v, _ := envValue(cmd.Env, name); v != want {
					t.Errorf("%s = %q, want %q", name, v, want)
				}
			}
			if strings.Contains(strings.Join(cmd.Env, "\n"), "StrictHostKeyChecking") {
				t.Error("host key checking was changed")
			}
		})
	}
}

// The clone's command line puts -- before the URL under the unattended mark
// and is the one niwa always ran without it.
func TestCloneArgs_SeparatorOnlyUnderTheMark(t *testing.T) {
	marked := WithUnattendedGit(WithDisposableGit(context.Background()))
	cases := []struct {
		opts       CloneOptions
		want, plus []string
	}{
		{opts: CloneOptions{}, want: []string{"clone", "u", "d"}, plus: []string{"clone", "--", "u", "d"}},
		{
			opts: CloneOptions{Ref: "main", Depth: 1, Reference: "/m"},
			want: []string{"clone", "--depth", "1", "--branch", "main", "--reference-if-able", "/m", "u", "d"},
			plus: []string{"clone", "--depth", "1", "--branch", "main", "--reference-if-able", "/m", "--", "u", "d"},
		},
		{opts: CloneOptions{Ref: "abc1234"}, want: []string{"clone", "u", "d"}, plus: []string{"clone", "--", "u", "d"}},
	}
	for _, c := range cases {
		if got := cloneArgs(context.Background(), "u", "d", c.opts); !slices.Equal(got, c.want) {
			t.Errorf("unmarked cloneArgs(%+v) = %q, want %q", c.opts, got, c.want)
		}
		if got := cloneArgs(WithDisposableGit(context.Background()), "u", "d", c.opts); !slices.Equal(got, c.want) {
			t.Errorf("disposable-only cloneArgs(%+v) = %q, want %q", c.opts, got, c.want)
		}
		if got := cloneArgs(marked, "u", "d", c.opts); !slices.Equal(got, c.plus) {
			t.Errorf("unattended cloneArgs(%+v) = %q, want %q", c.opts, got, c.plus)
		}
	}
}

// fixtureRepo makes a bare repository with one commit and returns its path.
func fixtureRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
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

// No protocol allowlist: a file:// URL and a plain local path both clone
// under the mark, as they do for niwa create.
func TestCloneWith_UnattendedClonesLocalTransports(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	hostileGitEnv(t)
	bare := fixtureRepo(t)
	ctx := WithUnattendedGit(WithDisposableGit(context.Background()))
	for name, url := range map[string]string{"file": "file://" + bare, "path": bare} {
		target := filepath.Join(t.TempDir(), name)
		var c Cloner
		cloned, err := c.CloneWith(ctx, url, target, CloneOptions{}, NewReporterWithTTY(io.Discard, false))
		if err != nil || !cloned {
			t.Fatalf("%s clone: cloned=%v err=%v", name, cloned, err)
		}
		if _, err := os.Stat(filepath.Join(target, "README")); err != nil {
			t.Errorf("%s clone has no README: %v", name, err)
		}
	}
}

// basicAuthServer serves dir over git's dumb HTTP protocol and answers 401,
// asking for basic auth, unless the request carries user:pass.
func basicAuthServer(t *testing.T, dir, user, pass string) string {
	t.Helper()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	files := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

// Credential helpers still answer under the mark: a helper in the user's
// git configuration supplies the credentials a 401 asks for and the clone
// succeeds. Without the helper the clone fails at once, since nothing can
// prompt, rather than waiting on a terminal.
func TestCloneWith_UnattendedCredentialHelperAnswers(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	hostileGitEnv(t)
	bare := fixtureRepo(t)
	url := basicAuthServer(t, filepath.Dir(bare), "u", "s3cret") + filepath.Base(bare)

	t.Run("without a helper", func(t *testing.T) {
		emptyGitConfig(t)
		ctx := WithUnattendedGit(WithDisposableGit(context.Background()))
		start := time.Now()
		var c Cloner
		_, err := c.CloneWith(ctx, url, filepath.Join(t.TempDir(), "r"), CloneOptions{}, NewReporterWithTTY(io.Discard, false))
		if err == nil {
			t.Fatal("the clone succeeded without credentials")
		}
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("the failed clone took %v, want it to fail without waiting", d)
		}
	})

	t.Run("with a helper", func(t *testing.T) {
		cfg := emptyGitConfig(t)
		helper := "[credential]\n\thelper = \"!f() { echo username=u; echo password=s3cret; }; f\"\n"
		if err := os.WriteFile(cfg, []byte(helper), 0o644); err != nil {
			t.Fatal(err)
		}
		ctx := WithUnattendedGit(WithDisposableGit(context.Background()))
		target := filepath.Join(t.TempDir(), "r")
		var c Cloner
		cloned, err := c.CloneWith(ctx, url, target, CloneOptions{}, NewReporterWithTTY(io.Discard, false))
		if err != nil || !cloned {
			t.Fatalf("clone with a credential helper: cloned=%v err=%v", cloned, err)
		}
		if _, err := os.Stat(filepath.Join(target, "README")); err != nil {
			t.Errorf("the clone has no README: %v", err)
		}
	})
}

// Under the mark each clone gets the deadline, so one that never finishes
// fails as a clone; without the mark the clone's context has no deadline.
func TestCloneWorker_UnattendedDeadlineEndsAStalledClone(t *testing.T) {
	orig := unattendedCloneDeadline
	unattendedCloneDeadline = 50 * time.Millisecond
	t.Cleanup(func() { unattendedCloneDeadline = orig })

	run := func(ctx context.Context) (cloneResult, bool) {
		var hadDeadline bool
		a := &Applier{
			Reporter: NewReporterWithTTY(io.Discard, false),
			cloneRepo: func(ctx context.Context, _, _, _ string, _ *Reporter) (bool, error) {
				_, hadDeadline = ctx.Deadline()
				if !hadDeadline {
					return true, nil
				}
				<-ctx.Done()
				return false, ctx.Err()
			},
		}
		jobs := make(chan cloneJob, 1)
		results := make(chan cloneResult, 1)
		jobs <- cloneJob{cr: ClassifiedRepo{}, targetDir: filepath.Join(t.TempDir(), "r"), noPull: true}
		close(jobs)
		done := make(chan struct{})
		go func() {
			a.cloneWorker(ctx, jobs, results)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the clone worker never returned")
		}
		return <-results, hadDeadline
	}

	res, hadDeadline := run(WithUnattendedGit(WithDisposableGit(context.Background())))
	if !hadDeadline {
		t.Error("the unattended clone had no deadline")
	}
	if !errors.Is(res.err, context.DeadlineExceeded) {
		t.Errorf("the stalled clone ended with %v, want a deadline failure", res.err)
	}

	res, hadDeadline = run(context.Background())
	if hadDeadline {
		t.Error("an unmarked clone got a deadline")
	}
	if res.err != nil {
		t.Errorf("the unmarked clone failed: %v", res.err)
	}
}

// The two git ls-remote calls a declared github marketplace reaches, the ref
// listing and the release lookup, get the unattended environment and the null
// device as standard input under the mark. Without it, the disposable mark
// alone included, each command is the one niwa always built: the caller's
// environment, no process group of its own, the same arguments.
func TestLsRemote_UnattendedOnlyUnderTheMark(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	hostileGitEnv(t)
	var seen []*exec.Cmd
	orig := lsRemoteOutput
	lsRemoteOutput = func(cmd *exec.Cmd) ([]byte, error) {
		seen = append(seen, cmd)
		return nil, nil
	}
	t.Cleanup(func() { lsRemoteOutput = orig })
	run := func(ctx context.Context) []*exec.Cmd {
		seen = nil
		_, _ = lsRemoteTips(ctx, "o", "r")
		_, _ = defaultResolveLatestStableRelease(ctx, "o/r")
		if len(seen) != 2 {
			t.Fatalf("%d ls-remote commands were built, want 2", len(seen))
		}
		return seen
	}

	for i, cmd := range run(WithUnattendedGit(WithDisposableGit(context.Background()))) {
		kind := []string{"ref listing", "release lookup"}[i]
		assertUnattendedEnv(t, kind, cmd.Env)
		if cmd.Stdin != nil {
			t.Errorf("%s: Stdin = %v, want nil (the null device)", kind, cmd.Stdin)
		}
		if !slices.Contains(cmd.Args, "ls-remote") {
			t.Errorf("%s: args %q aren't an ls-remote", kind, cmd.Args)
		}
	}

	want := [][]string{
		{"git", "ls-remote", "https://github.com/o/r"},
		{"git", "ls-remote", "--tags", "--refs", "https://github.com/o/r"},
	}
	for _, ctx := range []context.Context{context.Background(), WithDisposableGit(context.Background())} {
		for i, cmd := range run(ctx) {
			kind := []string{"ref listing", "release lookup"}[i]
			if cmd.Env != nil {
				t.Errorf("%s: Env is set (%d entries), want the caller's environment", kind, len(cmd.Env))
			}
			if cmd.SysProcAttr != nil {
				t.Errorf("%s: SysProcAttr = %+v, want none", kind, cmd.SysProcAttr)
			}
			if cmd.Stdin != nil {
				t.Errorf("%s: Stdin = %v, want nil", kind, cmd.Stdin)
			}
			if !slices.Equal(cmd.Args, want[i]) {
				t.Errorf("%s: args %q, want %q", kind, cmd.Args, want[i])
			}
		}
	}
}
