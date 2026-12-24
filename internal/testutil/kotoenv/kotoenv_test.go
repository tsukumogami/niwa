package kotoenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClear(t *testing.T) {
	names := []string{"KOTO_SESSION_BACKEND", "KOTO_SESSION_CLOUD_BUCKET", "KOTO_SESSION_CLOUD_SECRET_KEY"}
	for _, name := range names {
		t.Setenv(name, "callers")
	}
	t.Setenv("KOTO_HOME", "kept")
	if err := Clear(); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is still set", name)
		}
	}
	if os.Getenv("KOTO_HOME") != "kept" {
		t.Error("Clear unset KOTO_HOME, which isn't a session setting")
	}
}

// The wrapper runs the koto it stands before when neither variable is set,
// and refuses and reports the call when either is, an empty one included.
func TestGuard(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "it's koto")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "koto"), []byte("#!/bin/sh\necho \"ran $*\"\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"KOTO_SESSION_BACKEND", "KOTO_SESSION_CLOUD_BUCKET"} {
		t.Setenv(name, "") // restored after the test
		os.Unsetenv(name)
	}
	leaks, err := Guard(filepath.Join(t.TempDir(), "guard"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(env ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("koto", "version", "--json")
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}

	if out, code := run(); out != "ran version --json\n" || code != 3 {
		t.Errorf("with neither variable set, koto printed %q and exited %d", out, code)
	}
	if got := leaks(); got != "" {
		t.Errorf("a clean call was reported: %q", got)
	}
	for _, name := range []string{"KOTO_SESSION_BACKEND", "KOTO_SESSION_CLOUD_BUCKET"} {
		before := leaks()
		if out, code := run(name + "="); out != "" || code != 97 {
			t.Errorf("with %s set, koto printed %q and exited %d", name, out, code)
		}
		if got := strings.TrimPrefix(leaks(), before); !strings.Contains(got, "koto version --json") || !strings.Contains(got, name) {
			t.Errorf("with %s set, the report is %q", name, got)
		}
	}
}

func TestGuardWithoutKoto(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(t.TempDir(), "guard")
	leaks, err := Guard(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := exec.LookPath("koto"); err == nil {
		t.Errorf("Guard put a koto on PATH at %s", p)
	}
	if got := leaks(); got != "" {
		t.Errorf("leaks = %q", got)
	}
}
