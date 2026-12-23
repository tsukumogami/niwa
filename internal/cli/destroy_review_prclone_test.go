package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// writePRClone builds a checkout shaped like the one watch.FetchPRHead
// leaves: a git repository with a commit and no remote.
func writePRClone(t *testing.T, instDir string) {
	t.Helper()
	dir := filepath.Join(instDir, watch.DefaultCloneRelDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, dir, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "pr.txt"), []byte("pr head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, dir, "add", "pr.txt")
	gitRunForCLITest(t, dir, "commit", "-m", "pr head")
}

// recordPRCloneHead records the pr-clone's HEAD as the pull-request head
// niwa watch fetched into it, as the watch stage does before its fetch, so
// the removal rule's hand judgment counts the clone's commits as the pull
// request's.
func recordPRCloneHead(t *testing.T, root, instDir string) {
	t.Helper()
	sha := gitOutForCLITest(t, filepath.Join(instDir, watch.DefaultCloneRelDir), "rev-parse", "HEAD")
	if err := recordReviewHead(root, instDir, sha); err != nil {
		t.Fatal(err)
	}
}

func runDestroyQuiet(t *testing.T, args []string) (error, string) {
	t.Helper()
	cmd := destroyCmd
	cmd.SetOut(&bytes.Buffer{})
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	return runDestroy(cmd, args), stderr.String()
}

// TestRunDestroy_ReviewInstancePRCloneIsNotUnpushedWork: a review instance's
// pr-clone is niwa's own checkout of someone else's pull request, so an
// unforced destroy removes the instance when nothing else holds unpushed
// work.
func TestRunDestroy_ReviewInstancePRCloneIsNotUnpushedWork(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst := filepath.Join(root, "alpha")
	if err := markReviewInstance(io.Discard, inst); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, inst)
	recordPRCloneHead(t, root, inst)

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused a review instance holding only its pr-clone: %v\nstderr: %s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

// TestRunDestroy_ReviewInstanceStillRefusesOtherUnpushedWork: dropping the
// pr-clone from the scan leaves every other repository in the instance
// scanned.
func TestRunDestroy_ReviewInstanceStillRefusesOtherUnpushedWork(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst := filepath.Join(root, "alpha")
	if err := markReviewInstance(io.Discard, inst); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, inst)
	recordPRCloneHead(t, root, inst)

	repoDir := filepath.Join(inst, "myrepo")
	scanInitGitRepoForCLITest(t, repoDir)
	if err := os.WriteFile(filepath.Join(repoDir, "second.txt"), []byte("ahead\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, repoDir, "add", "second.txt")
	gitRunForCLITest(t, repoDir, "commit", "-m", "ahead")

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "myrepo: branch main") {
		t.Fatalf("want an unpushed-work refusal for myrepo; got %v", err)
	}
	if strings.Contains(err.Error(), watch.DefaultCloneRelDir) {
		t.Errorf("refusal should not name the pr-clone; got: %v", err)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_OrdinaryInstancePRCloneDirIsScanned: only a review instance
// gets the exception; in any other instance a repository named pr-clone is
// the user's and is scanned like the rest.
func TestRunDestroy_OrdinaryInstancePRCloneDirIsScanned(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst := filepath.Join(root, "alpha")
	writePRClone(t, inst)

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "pr-clone: branch main") {
		t.Fatalf("want an unpushed-work refusal for pr-clone in an ordinary instance; got %v", err)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}

// TestRunDestroy_ReviewInstanceFlaggedPRCloneStillRefuses: the exception
// covers only a pr-clone the scan can read. One the walk or the
// configuration check flags (here a repository with no work tree) keeps its
// reason, so the destroy still refuses.
func TestRunDestroy_ReviewInstanceFlaggedPRCloneStillRefuses(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst := filepath.Join(root, "alpha")
	if err := markReviewInstance(io.Discard, inst); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, inst, "init", "--bare", "--initial-branch=main", watch.DefaultCloneRelDir)

	err, _ := runDestroyQuiet(t, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy removed a review instance whose pr-clone the scan flagged")
	}
	if !strings.Contains(err.Error(), watch.DefaultCloneRelDir) {
		t.Errorf("refusal should name the pr-clone; got: %v", err)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Errorf("instance should still exist; Stat err = %v", err)
	}
}
