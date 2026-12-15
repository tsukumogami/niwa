package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// A watch pass whose Claude Code launch is refused, followed through the
// passes after it. The tests mutate package globals and the working
// directory, so none of them runs in parallel.

// refusedLaunchError is the error the real launcher returns when Claude Code
// refuses the hand-off: the exit status and the refusal's own line.
const refusedLaunchReason = "Workspace not trusted"

var errRefusedLaunch = errors.New("dispatch: launching claude: exit status 1: " + refusedLaunchReason)

// setupRefusedLaunchPass is a workspace with one requested PR, acme/widget#7,
// a GitHub fake serving it at watchCharHeadSHA, and the stage's seams faked so
// the pr-clone holds a commit no remote holds, as a real fetch leaves it.
func setupRefusedLaunchPass(t *testing.T) (root string, gh *keptRestageGitHub) {
	t.Helper()
	root, _ = setupWatchCharEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	installWatchCharFakes(t)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	claudeListingOnPath(t)

	appendWorkspaceConfig(t, root, "\n[[sources]]\norg = \"acme\"\n")
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"off\"\n")
	gh = newKeptRestageGitHub(t, watchCharHeadSHA)
	t.Setenv("NIWA_GITHUB_API_URL", gh.url)
	t.Setenv("GITHUB_TOKEN", "test-token")
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		return nil
	}
	chdir(t, root)
	return root, gh
}

func runRefusedLaunchPass(t *testing.T) (stdout, stderr string, err error) {
	t.Helper()
	cmd, out, errOut := newWatchCharCmd()
	err = runWatchOnce(cmd, nil)
	return out.String(), errOut.String(), err
}

// TestRunWatchOnce_ARefusedLaunchIsRetriedOnTheNextPass pins issue 927: a
// launch Claude Code refuses never produced a session, so the PR's head stays
// unrecorded and the next pass at the same head stages the review.
func TestRunWatchOnce_ARefusedLaunchIsRetriedOnTheNextPass(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	refuse := true
	launches := 0
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		launches++
		if refuse {
			return errRefusedLaunch
		}
		return nil
	}

	_, stderr1, err1 := runRefusedLaunchPass(t)

	refuse = false
	stdout2, stderr2, err2 := runRefusedLaunchPass(t)
	if launches != 2 {
		t.Fatalf("after pass 1's launch was refused (%v), pass 2 at the same head launched nothing: %d launch(es) in all, want 2\npass 1 stderr:\n%s\npass 2 returned %v\npass 2 stdout:\n%s\npass 2 stderr:\n%s",
			err1, launches, stderr1, err2, stdout2, stderr2)
	}
	if err2 != nil {
		t.Fatalf("pass 2: %v\nstderr:\n%s", err2, stderr2)
	}
	assertStdoutLine(t, stdout2, "niwa watch: staged review for acme/widget#7 (handle watch_acme_widget_7)")
	if _, err := watch.LoadStagedRecord(root, "watch_acme_widget_7"); err != nil {
		t.Errorf("pass 2 saved no staged record: %v", err)
	}
}
