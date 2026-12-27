package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/gitquiet"
)

// init puts gitquiet's settings into the environment of the whole test
// program, before TestMain and before any test. Every git that takes its
// environment from there has them: a test helper's, one niwa's own code
// starts, and one a helper process of the suite starts. A git given an
// environment of its own doesn't; internal/testutil/gitquiet's tests look for one.
func init() {
	for _, kv := range gitquiet.Env() {
		name, value, _ := strings.Cut(kv, "=")
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
}

// startsMaintenance matches the lines of a GIT_TRACE file that show git
// starting its housekeeping.
var startsMaintenance = regexp.MustCompile(`run_command: .*\b(maintenance run|gc) .*--auto`)

// TestCommitStartsNoGitMaintenance holds the settings to arriving: a test's git
// reads them back, and a commit starts no housekeeping.
func TestCommitStartsNoGitMaintenance(t *testing.T) {
	dir := t.TempDir()
	// Without gitquiet's template, whose config would hold the settings too:
	// here they can only come from the environment.
	passGit(t, dir, "init", "-q", "--template=", "-b", "main")
	for key, want := range map[string]string{"maintenance.auto": "false", "gc.auto": "0"} {
		cmd := exec.Command("git", "config", "--get", key)
		cmd.Dir = dir
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("git config --get %s = %q (%v), want %q", key, got, err, want)
		}
	}

	traced := func(args ...string) string {
		t.Helper()
		trace := filepath.Join(t.TempDir(), "trace")
		t.Setenv("GIT_TRACE", trace)
		passGit(t, dir, args...)
		body, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	if got := traced("commit", "-q", "--allow-empty", "-m", "quiet"); startsMaintenance.MatchString(got) {
		t.Errorf("a commit started git's maintenance:\n%s", got)
	}
	// Without the settings the same commit does start it, or the check above
	// shows nothing. It stays in the foreground, so it has ended before the
	// test's directory goes.
	t.Setenv("GIT_CONFIG_COUNT", "0")
	if got := traced("-c", "maintenance.autoDetach=false", "-c", "gc.autoDetach=false",
		"commit", "-q", "--allow-empty", "-m", "loud"); !startsMaintenance.MatchString(got) {
		t.Errorf("a commit without the settings started no maintenance, so this test can't see one:\n%s", got)
	}
}
