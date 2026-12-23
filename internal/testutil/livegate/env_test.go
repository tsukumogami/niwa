package livegate

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestBuildEnvIsClosedAllowlist(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := []string{
		"ANTHROPIC_API_KEY=sk-developer", "CLAUDE_CONFIG_DIR=/home/dev/.claude", "HOME=/home/dev",
		"GH_TOKEN=gh-secret", "GITHUB_TOKEN=gh-secret", "PATH=/home/dev/bin:/usr/bin",
		"LANG=C.UTF-8", "USER=dev", "SOME_OTHER=x",
	}
	env, err := BuildEnv(root, snapshot, EnvOptions{BaseURL: "http://127.0.0.1:1", Token: "lgfake-x", Proxy: "http://127.0.0.1:2"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_TMPDIR",
		"CLAUDE_CONFIG_DIR", "HOME", "HTTPS_PROXY", "HTTP_PROXY", "LANG", "NO_PROXY", "PATH", "TMPDIR", "USER",
		"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME",
	}
	var got []string
	for k := range env {
		got = append(got, k)
	}
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("env names = %v\nwant %v", got, want)
	}
	for _, k := range []string{"HOME", "TMPDIR", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_TMPDIR", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME"} {
		if !root.Contains(env[k]) {
			t.Errorf("%s=%s isn't inside the root", k, env[k])
		}
	}
	if !strings.HasPrefix(env["PATH"], root.Bin()+":") || strings.Contains(env["PATH"], "/home/dev") {
		t.Errorf("PATH = %s", env["PATH"])
	}
	if env["ANTHROPIC_AUTH_TOKEN"] != "lgfake-x" || env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:1" {
		t.Errorf("gateway variables = %q, %q", env["ANTHROPIC_BASE_URL"], env["ANTHROPIC_AUTH_TOKEN"])
	}
	if _, err := BuildEnv(root, nil, EnvOptions{Live: map[string]string{"GH_TOKEN": "x"}}); err == nil {
		t.Error("BuildEnv accepted a non NIWA_WATCH_LIVE_* extra")
	}
}

// TestReducedProcessEnvReachesChildren swaps the process onto a run's
// environment with developer variables set in the parent, then starts a child
// the way production launch paths do, from the process's own environment, and
// checks the child sees exactly the allowlist.
func TestReducedProcessEnvReachesChildren(t *testing.T) {
	envBin, err := exec.LookPath("env")
	if err != nil {
		t.Skip("no env binary")
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-developer")
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/dev/.claude")
	t.Setenv("GH_TOKEN", "gh-secret")
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := Snapshot()
	env, err := BuildEnv(root, snapshot, EnvOptions{BaseURL: "http://127.0.0.1:1", Token: "lgfake-y"})
	if err != nil {
		t.Fatal(err)
	}
	restore, err := ReduceProcessEnv(env, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(envBin)
	cmd.Env = Snapshot() // what a production path copying the process environment passes
	out, runErr := cmd.Output()
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	child := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			child[k] = v
		}
	}
	if len(child) != len(env) {
		t.Errorf("child got %d variables, the run's environment has %d: %v", len(child), len(env), child)
	}
	for k, v := range env {
		if child[k] != v {
			t.Errorf("child %s = %q, want %q", k, child[k], v)
		}
	}
	for _, k := range []string{"HOME", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_TMPDIR", "TMPDIR"} {
		if !strings.HasPrefix(child[k], root.Path+string(filepath.Separator)) {
			t.Errorf("child %s = %q is outside the root", k, child[k])
		}
	}
	for k := range child {
		if strings.HasPrefix(k, "ANTHROPIC_") && k != "ANTHROPIC_BASE_URL" && k != "ANTHROPIC_AUTH_TOKEN" {
			t.Errorf("child got %s", k)
		}
	}
	if _, ok := child["GH_TOKEN"]; ok {
		t.Error("child got GH_TOKEN")
	}
	if os.Getenv("ANTHROPIC_API_KEY") != "sk-developer" || os.Getenv("CLAUDE_CONFIG_DIR") != "/home/dev/.claude" {
		t.Error("restore didn't put the parent's environment back")
	}
}

func TestBuildPathLinksOnlyNamedBinaries(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	// A PATH holding only sh, so no sandbox binary on the developer's PATH
	// joins the named one.
	shDir := t.TempDir()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	if err := os.Symlink(sh, filepath.Join(shDir, "sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shDir)
	if err := BuildPath(root, "sh"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root.Bin())
	if err != nil || len(entries) != 1 || entries[0].Name() != "sh" {
		t.Fatalf("bin holds %v (%v), want only sh", entries, err)
	}
	if err := BuildPath(root, "no-such-binary-livegate"); err == nil {
		t.Error("BuildPath accepted a binary that isn't on PATH")
	}
}

// TestBuildPathReachesTheSandboxBwrap is the host with tsuku's bubblewrap and
// socat first on the developer's PATH and a distro bwrap in /usr/bin: the run's
// PATH must reach the tsuku binaries, the ones `niwa setup-sandbox` resolves
// and covers, ahead of the system directories that follow the bin directory.
func TestBuildPathReachesTheSandboxBwrap(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(t.TempDir(), "tools")
	want := map[string]string{}
	for _, name := range []string{"bwrap", "socat"} {
		bin := filepath.Join(tools, name+"-1.0", "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		want[name] = resolved
		// tsuku's current/ directory links each tool's binary.
		current := filepath.Join(tools, "current")
		if err := os.MkdirAll(current, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(current, name)); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	t.Setenv("PATH", filepath.Join(tools, "current")+string(os.PathListSeparator)+filepath.Dir(sh))
	if err := BuildPath(root, "sh"); err != nil {
		t.Fatal(err)
	}

	// Look each one up on the PATH a started process gets.
	t.Setenv("PATH", root.Bin()+string(os.PathListSeparator)+systemPath)
	for _, name := range []string{"bwrap", "socat"} {
		got, err := exec.LookPath(name)
		if err == nil {
			got, err = filepath.EvalSymlinks(got)
		}
		if err != nil || got != want[name] {
			t.Errorf("the run's PATH finds the distro %s or none (%q, %v), not the one on the developer's PATH (%s)", name, got, err, want[name])
		}
	}
}
