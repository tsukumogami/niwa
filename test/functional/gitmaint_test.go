package functional

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestFixtureGitsTurnOffAutoMaintenance pins niwa#1213: a git the suite runs
// itself must not start automatic maintenance, whose background run changes
// a clone's object store after the step returns.
//
// A repo made and queried through the fixture helpers reports gc.auto=0 and
// maintenance.auto=false. And every other file in the suite that starts git
// itself, outside the helpers, adds fixtureGitNoAutoMaintenance to that git's
// environment.
func TestFixtureGitsTurnOffAutoMaintenance(t *testing.T) {
	dir, err := os.MkdirTemp(processSandboxRoot, "gitmaint-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if out, err := fixtureGit(dir, "init", "-q", dir); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for key, want := range map[string]string{"gc.auto": "0", "maintenance.auto": "false"} {
		out, err := fixtureGitWorkTree(dir, "config", "--get", key)
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("git config --get %s in a fixture repo = %q (%v), want %q", key, got, err, want)
		}
	}

	startsGit := regexp.MustCompile(`exec\.Command(Context)?\((ctx, )?"git"|"http-backend"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == "gitfixture_test.go" || f == "gitmaint_test.go" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if startsGit.Match(data) && !strings.Contains(string(data), "fixtureGitNoAutoMaintenance") {
			t.Errorf("%s starts git without fixtureGitNoAutoMaintenance in its environment; "+
				"add it, or run git through the helpers in gitfixture_test.go", f)
		}
	}
}
