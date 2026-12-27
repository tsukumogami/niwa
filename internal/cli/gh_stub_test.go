package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/ghstub"
)

// ghStubDir holds the suite's gh and no other program. A test that builds PATH
// from preStubPath, which has the developer's gh on it, puts this first; only
// the opt-in live tests take preStubPath as it is.
var ghStubDir string

// ghStubChild is set only in the test binaries the two tests below start.
const ghStubChild = "NIWA_TEST_GH_STUB_CHILD"

// TestSuiteNeverSeesTheDevelopersGh: started by a developer who is signed in,
// the suite sees none of their variables, and both ways niwa asks gh for a
// token find the stand-in, which reads as not signed in and doesn't fail the
// run.
func TestSuiteNeverSeesTheDevelopersGh(t *testing.T) {
	if os.Getenv(ghStubChild) != "" {
		for _, name := range ghstub.Variables {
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
	out, reached, err := ghstub.RunAsDeveloper(t, ghStubChild)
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
	out, reached, err := ghstub.RunAsDeveloper(t, ghStubChild)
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
