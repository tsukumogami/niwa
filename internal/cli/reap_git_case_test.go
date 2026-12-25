package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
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

// plantWorktreeInAnotherCase puts a linked worktree of a repository outside
// the instance at late/wt in clone, its .git file stored as .GIT and an
// uncommitted file beside it, and returns that file. The clone ignores late/,
// and an ignored file doesn't keep an instance, so only the entry does.
func plantWorktreeInAnotherCase(t *testing.T, clone string) string {
	t.Helper()
	outside := filepath.Join(canonicalTempDir(t), "app")
	url := strings.TrimSpace(passGitOut(t, clone, "config", "remote.origin.url"))
	passGit(t, filepath.Dir(outside), "clone", "-q", url, outside)
	writeTestFile(t, filepath.Join(clone, ".git", "info", "exclude"), "late/\n")
	wt := filepath.Join(clone, "late", "wt")
	passGit(t, outside, "worktree", "add", "-q", "--detach", wt, "origin/main")
	work := filepath.Join(wt, "notes.txt")
	writeTestFile(t, work, "uncommitted\n")
	removaltest.RespellGit(t, wt)
	return work
}

// A valid mark no longer lets a stopped unit go once a .GIT entry appears in
// it. A mark that names a branch is voided: the branches can't all be told any
// more. One that names none has nothing to compare and stays valid, so there
// the repository check alone keeps the unit.
func TestPassMarked_AGitEntryInAnotherCaseAfterTheMarkKeepsTheUnit(t *testing.T) {
	const variant = "git entry not spelled .git: tools/app/late/wt/.GIT"
	for _, tc := range []struct {
		name string
		// branch gives the clone a local branch for the mark to name.
		branch bool
		// mark is how the second pass reads the mark.
		mark removal.MarkKind
	}{
		{"a mark naming a branch", true, removal.MarkVoided},
		{"a mark naming no branch", false, removal.MarkValid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			if tc.branch {
				passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
			}
			// The gate refuses the first pass, which leaves the unit there
			// with a valid mark, and allows the second.
			gate := filepath.Join(t.TempDir(), "status")
			writeTestFile(t, gate, "1")
			f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n", fmt.Sprintf(`exit "$(cat '%s')"`, gate)))
			f.kept(t, f.run(t), "before_remove refused the reap on its mark")
			if st := f.mark(); st.Kind != removal.MarkValid || (len(st.Mark.Basis.Branches) > 0) != tc.branch {
				t.Fatalf("mark = %s %q %+v; want it valid, naming a branch: %v", st.Kind, st.Reason, st.Mark, tc.branch)
			}
			writeTestFile(t, gate, "0")

			work := plantWorktreeInAnotherCase(t, f.clone)
			res := f.run(t)
			if _, err := os.Lstat(work); err != nil {
				t.Fatalf("Judged removable: %s is deleted (%v)", work, err)
			}
			if res.Reaped != 0 || len(*f.removed) != 0 || len(f.fake.removed) != 0 {
				t.Fatalf("reaped %d, removed %v, claude rm %v; want the unit kept", res.Reaped, *f.removed, f.fake.removed)
			}
			o := f.outcome(t, res)
			if o.Over == nil || o.Over.Mark != tc.mark {
				t.Fatalf("over %+v; want the mark read as %s", o.Over, tc.mark)
			}
			if tc.mark == removal.MarkVoided && !strings.Contains(o.Over.VoidedReason, variant) {
				t.Errorf("the mark was voided for %q; want %q", o.Over.VoidedReason, variant)
			}
			if !slices.ContainsFunc(o.Checks, func(c removal.Check) bool {
				return c.Name == removal.CheckRepository && strings.Contains(c.Evidence, variant)
			}) {
				t.Errorf("checks %+v; want the repository check to keep the unit on %q", o.Checks, variant)
			}
		})
	}
}
