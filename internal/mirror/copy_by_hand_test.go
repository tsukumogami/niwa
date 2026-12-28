package mirror

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// byHandSteps is the commands the guide gives for making one clone independent by
// hand, so what the guide says is what these tests run.
func byHandSteps(t *testing.T) string {
	t.Helper()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "reference-clones.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(guide), "\n### Making one clone independent by hand\n")
	if !ok {
		t.Fatal("the guide has no section on making one clone independent by hand")
	}
	_, rest, _ := strings.Cut(section, "\n```sh\n")
	steps, _, ok := strings.Cut(rest, "\n```\n")
	if !ok || !strings.Contains(steps, "repack") {
		t.Fatal("the section holds no commands")
	}
	return steps
}

// runByHand runs steps in clone as a person would in a shell, with before put in
// front of them.
func runByHand(t *testing.T, clone, before, steps string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "-c", before+steps)
	cmd.Dir = clone
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Env = append(cmd.Env, noMaintenanceEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// requireStillBorrows checks that clone has its alternates file under its own name
// and reads its whole history.
func requireStillBorrows(t *testing.T, clone string) {
	t.Helper()
	info := filepath.Join(clone, ".git", "objects", "info")
	if _, err := os.Stat(filepath.Join(info, "alternates")); err != nil {
		t.Errorf("the alternates file isn't there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(info, hostdir.AlternatesAside)); err == nil {
		t.Errorf("%s was left behind", hostdir.AlternatesAside)
	}
	requireReadsAll(t, clone)
}

// A clone made independent by hand reads its history, unpushed work included,
// once it's copied away and the workspace's mirrors are gone.
func TestByHand_ACopiedCloneOutlivesTheMirrors(t *testing.T) {
	f := newDissociateFixture(t)
	clone := f.clones[0]
	requireBorrowsOnly(t, clone)
	writeFile(t, filepath.Join(clone, "mine.txt"), "unpushed\n")
	testGit(t, clone, "add", "mine.txt")
	testGit(t, clone, "commit", "--quiet", "-m", "unpushed")

	if out, err := runByHand(t, clone, "", byHandSteps(t)); err != nil {
		t.Fatalf("the guide's commands: %v\n%s", err, out)
	}
	requireNoAlternatesFiles(t, clone)
	away := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(away, os.DirFS(clone)); err != nil {
		t.Fatal(err)
	}
	f.deleteMirrors(t)
	requireReadsAll(t, away)
	if got := testGit(t, away, "log", "--format=%s"); got != "unpushed\nb.txt\na.txt" {
		t.Errorf("the copy's history is %q", got)
	}
}

// A repack that can't write leaves the clone borrowing and readable.
func TestByHand_AFailedRepackLeavesTheCloneReadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	f := newDissociateFixture(t)
	clone := f.clones[0]
	pack := filepath.Join(clone, ".git", "objects", "pack")
	if err := os.Chmod(pack, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pack, 0o755) })

	if out, err := runByHand(t, clone, "", byHandSteps(t)); err == nil {
		t.Errorf("the commands say they worked:\n%s", out)
	}
	requireStillBorrows(t, clone)
}

// A repack that left something out fails the check, and the alternates file goes
// back.
func TestByHand_AFailedCheckPutsTheFileBack(t *testing.T) {
	f := newDissociateFixture(t)
	clone := f.clones[0]
	// The shell's own git stands in for a repack that copies nothing.
	const noRepack = `git() { [ "$1" = repack ] || command git "$@"; }` + "\n"
	if out, err := runByHand(t, clone, noRepack, byHandSteps(t)); err == nil {
		t.Errorf("the commands say they worked:\n%s", out)
	}
	requireStillBorrows(t, clone)
}
