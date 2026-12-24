package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// ghStubScript stands in for gh. `gh auth token`, which niwa runs whenever no
// token variable is set, gets what a gh nobody signed in to gives: nothing on
// standard output and exit code 1. Any other command is appended to a log
// beside the script, for TestMain to fail the run on, and fails too. The
// script locates the log through $0, so no path needs quoting.
const ghStubScript = `#!/bin/sh
if [ "$*" = "auth token" ]; then
	echo "gh: not signed in (stubbed by internal/cli TestMain)" >&2
	exit 1
fi
printf 'gh %s (cwd %s, HOME %s)\n' "$*" "$PWD" "$HOME" >> "$(dirname "$0")/invocations.log"
echo "gh: stubbed by internal/cli TestMain; unit tests must not run the real gh" >&2
exit 1
`

// ghStubDir holds the suite's gh and no other program. A test that builds PATH
// from preStubPath, which has the developer's gh on it, puts this first; only
// the opt-in live tests take preStubPath as it is.
var ghStubDir string

// stubGh keeps the developer's gh and their GitHub sign-in away from the
// tests: it puts the stand-in first on PATH, in dir, and unsets the variables
// that carry a token or name gh's own configuration. A test that needs one of
// them, or a gh that answers, sets it itself. calls returns the commands the
// stand-in logged, one a line: every one but `gh auth token`.
//
// A test that replaces PATH isn't covered.
func stubGh(dir string) (calls func() string, err error) {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN", "GH_CONFIG_DIR"} {
		if err := os.Unsetenv(name); err != nil {
			return nil, fmt.Errorf("unsetting %s: %w", name, err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(ghStubScript), 0o755); err != nil {
		return nil, err
	}
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	ghStubDir = dir
	return func() string {
		b, err := os.ReadFile(filepath.Join(dir, "invocations.log"))
		if err != nil && !os.IsNotExist(err) {
			return fmt.Sprintf("reading the gh stand-in's log: %v\n", err)
		}
		return string(b)
	}, nil
}

// ghStubChild is set only in the test binaries the two tests below start.
const ghStubChild = "NIWA_TEST_GH_STUB_CHILD"

// runAsDeveloper starts this test binary again for the calling test alone,
// from the environment of a developer who is signed in: a gh on PATH that
// prints a token, and the three variables set. It returns the run's output, the
// calls that reached the developer's gh, and the run's error.
func runAsDeveloper(t *testing.T) (out, reached string, err error) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "gh.log")
	script := "#!/bin/sh\necho \"gh $*\" >> '" + log + "'\necho developers-token\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), ghStubChild+"=1",
		"GITHUB_TOKEN=developers-token", "GH_TOKEN=developers-token", "GH_CONFIG_DIR="+dir,
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	b, err := cmd.CombinedOutput()
	calls, readErr := os.ReadFile(log)
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	return string(b), string(calls), err
}

// TestSuiteNeverSeesTheDevelopersGh: started by a developer who is signed in,
// the suite sees none of their variables, and both ways niwa asks gh for a
// token find the stand-in, which reads as not signed in and doesn't fail the
// run.
func TestSuiteNeverSeesTheDevelopersGh(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN", "GH_CONFIG_DIR"} {
			if _, ok := os.LookupEnv(name); ok {
				t.Errorf("the suite sees the calling shell's %s", name)
			}
			// Empty for the calls below, which would take a token from them.
			t.Setenv(name, "")
		}
		want := filepath.Join(ghStubDir, "gh")
		if got, err := exec.LookPath("gh"); err != nil || got != want {
			t.Errorf("gh on PATH is %q, %v, want the stand-in %q", got, err, want)
		}
		if got := provision.GitHubToken(); got != "" {
			t.Errorf("provision.GitHubToken = %q, want none", got)
		}
		env := removalpass.NewRemovalEnv(canonicalTempDir(t), canonicalTempDir(t), os.Getenv("PATH"))
		defer env.Close()
		if got := env.GitHubToken(context.Background()); got != "" {
			t.Errorf("the removal environment's token = %q, want none", got)
		}
		return
	}
	out, reached, err := runAsDeveloper(t)
	if reached != "" {
		t.Errorf("the suite started the developer's gh:\n%s", reached)
	}
	if err != nil {
		t.Errorf("the suite, started again: %v\n%s", err, out)
	}
}

// TestUnexpectedGhCommandFailsTheRun: a test that runs any gh command but
// `gh auth token` and ignores the result passes, and TestMain fails the run
// for it, naming the command.
func TestUnexpectedGhCommandFailsTheRun(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		_ = exec.Command("gh", "pr", "list").Run()
		return
	}
	out, reached, err := runAsDeveloper(t)
	if reached != "" {
		t.Errorf("the suite started the developer's gh:\n%s", reached)
	}
	if err == nil {
		t.Fatalf("the run passed:\n%s", out)
	}
	for _, want := range []string{"--- PASS: " + t.Name(), "FAIL: a test in this package ran gh", "gh pr list (cwd "} {
		if !strings.Contains(out, want) {
			t.Errorf("the run's output has no %q:\n%s", want, out)
		}
	}
}
