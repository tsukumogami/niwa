package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal/removaltest"
)

// A repository's .git entry stored in another letter case (.GIT) is never
// judged as a repository: on a disk that ignores letter case git still uses
// it, so it keeps the unit, naming the entry. These run the pass through to
// the real removal, in the test's temporary directories, and check the work
// next to the entry is still on disk.

// A submodule whose .git file is stored as .GIT, every commit pushed and an
// uncommitted file beside the entry, keeps the instance.
func TestReap_KeepsASubmoduleWhoseGitFileIsInAnotherCase(t *testing.T) {
	f := newPassFixture(t)
	inst, clone, run := reapUnpushedPasses()[0].unit(t, f)

	base := canonicalTempDir(t)
	subRemote := filepath.Join(base, "sub.git")
	subSeed := filepath.Join(base, "sub-seed")
	passGit(t, base, "init", "-q", "--bare", "-b", "main", subRemote)
	passGit(t, base, "init", "-q", "-b", "main", subSeed)
	writeTestFile(t, filepath.Join(subSeed, "lib.txt"), "v1\n")
	passGit(t, subSeed, "add", "lib.txt")
	passGit(t, subSeed, "commit", "-q", "-m", "lib")
	passGit(t, subSeed, "push", "-q", subRemote, "main")
	// Declared, so the submodule's remote is one niwa recognizes and only
	// the entry's spelling can keep the instance.
	f.appendConfig(t, "\n[repos.sub]\nurl = \"file://"+subRemote+"\"\ngroup = \"tools\"\n")
	passGit(t, clone, "-c", "protocol.file.allow=always", "submodule", "add", "-q", "file://"+subRemote, "sub")
	passGit(t, clone, "commit", "-q", "-m", "add sub")
	passGit(t, clone, "push", "-q", "origin", "HEAD:main")

	sub := filepath.Join(clone, "sub")
	work := filepath.Join(sub, "notes.txt")
	writeTestFile(t, work, "uncommitted\n")
	removaltest.RespellGit(t, sub)

	assertReapKept(t, f, inst, workKept(t, work, run), "git entry not spelled .git: tools/app/sub/.GIT")
}

// workKept wraps a pass so that, once it has run, a missing work file fails
// the test before anything else is checked.
func workKept(t *testing.T, work string, run func() (int, error)) func() (int, error) {
	t.Helper()
	return func() (int, error) {
		n, err := run()
		if _, serr := os.Lstat(work); serr != nil {
			t.Fatalf("Judged removable: %s is deleted (%v)", work, serr)
		}
		return n, err
	}
}

// A worktree in the session's job directory, its repository outside the
// unit, whose .git file is stored as .GIT and with an uncommitted file
// beside it, keeps the unit, and the job directory isn't removed.
func TestPassJobDirs_KeepsAWorktreeWhoseGitFileIsInAnotherCase(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	outside := filepath.Join(canonicalTempDir(t), "app")
	passGit(t, filepath.Dir(outside), "clone", "-q", "file://"+strings.TrimPrefix(passConfigURL(t, f.passFixture), "file://"), outside)
	wt := filepath.Join(f.jobsDir, passSessionID[:8], "wt")
	passGit(t, outside, "worktree", "add", "-q", "--detach", wt, "origin/main")
	work := filepath.Join(wt, "notes.txt")
	writeTestFile(t, work, "uncommitted\n")
	removaltest.RespellGit(t, wt)

	res := f.run(t)
	if _, err := os.Lstat(work); err != nil {
		t.Fatalf("Judged removable: %s is deleted (%v)", work, err)
	}
	f.kept(t, res, "git entry not spelled .git: ")
	if !strings.Contains(f.stderr.String(), "wt/.GIT") {
		t.Fatalf("the kept line doesn't name wt/.GIT:\n%s", f.stderr.String())
	}
}
