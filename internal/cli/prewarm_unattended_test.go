package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// recordingClaude points provision.LookClaude at a script that writes its environment,
// one entry per line, to the returned file, and reads its standard input
// into a second file beside it.
func recordingClaude(t *testing.T) (envFile, stdinFile string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	dir := t.TempDir()
	envFile = filepath.Join(dir, "env")
	stdinFile = filepath.Join(dir, "stdin")
	script := filepath.Join(dir, "claude")
	body := "#!/bin/sh\nenv > '" + envFile + "'\ncat > '" + stdinFile + "'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := provision.LookClaude
	provision.LookClaude = func() (string, error) { return script, nil }
	t.Cleanup(func() { provision.LookClaude = orig })
	return envFile, stdinFile
}

// recordedEnv reads the environment the fake claude wrote.
func recordedEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			env[name] = value
		}
	}
	return env
}

// The plugin commands workspace make runs get the run's git settings over
// whatever the caller's environment held, and nothing on standard input; a
// command run without the mark gets the caller's environment as before.
func TestRunClaudePluginCmd_UnattendedEnvironment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GCM_INTERACTIVE", "always")
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GIT_ASKPASS", "/evil")
	for _, name := range []string{"GIT_SSH_COMMAND", "GIT_SSH"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	envFile, stdinFile := recordingClaude(t)

	ctx := workspace.WithUnattendedGit(workspace.WithDisposableGit(context.Background()))
	if err := provision.RunClaudePluginCmd(ctx, t.TempDir(), "marketplace", "add", "x"); err != nil {
		t.Fatal(err)
	}
	env := recordedEnv(t, envFile)
	for name, want := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "never",
		"SSH_ASKPASS_REQUIRE": "never",
		"GIT_SSH_COMMAND":     "ssh -o BatchMode=yes -o ForwardAgent=no",
	} {
		if got := env[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := env["GIT_ASKPASS"]; got == "/evil" || (got != "" && !filepath.IsAbs(got)) {
		t.Errorf("GIT_ASKPASS = %q, want the absolute false or none", got)
	}
	if data, err := os.ReadFile(stdinFile); err != nil || len(data) != 0 {
		t.Errorf("standard input = %q (%v), want empty", data, err)
	}

	if err := provision.RunClaudePluginCmd(context.Background(), t.TempDir(), "marketplace", "add", "x"); err != nil {
		t.Fatal(err)
	}
	env = recordedEnv(t, envFile)
	if env["GIT_TERMINAL_PROMPT"] != "1" || env["GIT_ASKPASS"] != "/evil" {
		t.Errorf("unmarked run: GIT_TERMINAL_PROMPT = %q, GIT_ASKPASS = %q, want the caller's", env["GIT_TERMINAL_PROMPT"], env["GIT_ASKPASS"])
	}
}
