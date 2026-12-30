package cli

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The question niwa reap --verdict-only asks runs the scan an unforced niwa
// destroy runs, so it must see what destroy sees, and it must write nothing
// into the instance: not a file, a ref, an object, or a modification time.
// merge-tree --write-tree stores the tree it merges, and touches the stored
// file when git already has it, so the question's env runs it on a scratch
// copy of the objects.

// instanceSnapshot is every entry under dir (files and directories) with its
// mode, size and modification time.
func instanceSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		snap[rel] = fmt.Sprintf("%v %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

type countingForge struct {
	calls []string
	inner workspace.Forge
}

func (f *countingForge) HeadPR(ctx context.Context, owner, repo, branch string) (workspace.HeadPR, error) {
	f.calls = append(f.calls, owner+"/"+repo+" "+branch)
	return f.inner.HeadPR(ctx, owner, repo, branch)
}

// scanLike runs the destroy's scan on instanceDir through removalpass.RunDestroyScan with
// env, the git calls of ls-remote and fetch following the fixture's insteadOf
// (its github.com remote is a local bare repository) and every other call
// built by env.ScanCommand.
func scanLike(t *testing.T, env *removal.Env, root, instanceDir string, forge workspace.Forge) removalpass.DestroyScanResult {
	t.Helper()
	prev := removalpass.ExtraScanOptions
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithForge(forge),
		workspace.WithNetworkTimeout(10 * time.Second),
		workspace.WithGitCommand(func(ctx context.Context, dir string, e []string, args ...string) (*exec.Cmd, error) {
			if len(args) > 0 && args[0] == "ls-remote" {
				return plainScanGit(ctx, dir, e, args...)
			}
			// The test's fetch makes stores the env didn't, so the
			// alternates entry is added after the env built the call.
			var keep, alt []string
			for _, kv := range e {
				if strings.HasPrefix(kv, "GIT_ALTERNATE_OBJECT_DIRECTORIES=") {
					alt = append(alt, kv)
				} else {
					keep = append(keep, kv)
				}
			}
			cmd, err := env.ScanCommand(ctx, dir, keep, args...)
			if err == nil {
				cmd.Env = append(cmd.Env, alt...)
			}
			return cmd, err
		}),
		workspace.WithRemoteFetch(plainScanFetch(t)),
	}
	t.Cleanup(func() { removalpass.ExtraScanOptions = prev })
	wt := removalpass.NewDestroyWorktrees(context.Background(), root, instanceDir, false)
	defer wt.Close()
	res := removalpass.RunDestroyScan(context.Background(), env, root, instanceDir, wt, release.Set{}, false)
	if res.Judging != nil && res.Judging != wt {
		defer res.Judging.Close()
	}
	return res
}

func findingsOf(res removalpass.DestroyScanResult) []string {
	var out []string
	for _, r := range res.Scan.Repos {
		for _, l := range r.Losses {
			out = append(out, fmt.Sprintf("%s|%s|%s|%s", r.Name, l.Kind, l.Branch, l.Detail))
		}
	}
	sort.Strings(out)
	return out
}

func TestQuestionScan_WritesNothingAndAnswersAsDestroyDoes(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-token")
	cases := map[string]bool{
		"a branch the content test passes (merge-tree finds its tree already stored)": true,
		"a branch a forge pull request lookup decides":                                false,
	}
	for name, squash := range cases {
		t.Run(name, func(t *testing.T) { questionParity(t, squash, nil) })
	}
}

// borrowObjects makes repo borrow every object it has from a bare clone of
// itself at mirror, through objects/info/alternates, and drops its own copies.
func borrowObjects(t *testing.T, repo, mirror string) {
	t.Helper()
	gitRunForCLITest(t, filepath.Dir(mirror), "clone", "-q", "--mirror", repo, mirror)
	alt := filepath.Join(repo, ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, alt, filepath.Join(mirror, "objects")+"\n")
	dropOwnObjects(t, repo)
	gitRunForCLITest(t, repo, "fsck", "--connectivity-only")
}

// dropOwnObjects deletes the repository's own objects, so what it borrows is
// the only place they are.
func dropOwnObjects(t *testing.T, repo string) {
	t.Helper()
	objects := filepath.Join(repo, ".git", "objects")
	entries, err := os.ReadDir(objects)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "info" {
			if err := os.RemoveAll(filepath.Join(objects, e.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// chainObjects makes repo borrow through a chain of n stores: store 1 inside
// the instance, the rest outside it, each listing the next as its alternate
// (store 1 also lists a file that is no directory, which git skips). The
// repository's objects sit in store holdAt only. Git follows seven levels
// below the repository at most, counted from 1, so a store at 7 is ignored.
// It returns the directory of the last store, outside the instance.
func chainObjects(t *testing.T, instanceDir, repo string, n, holdAt int) string {
	t.Helper()
	outside := canonicalTempDir(t)
	stores := make([]string, n+1)
	for k := 1; k <= n; k++ {
		dir := filepath.Join(outside, fmt.Sprintf("store-%d.git", k))
		if k == 1 {
			dir = filepath.Join(instanceDir, "chain-1.git")
		}
		if k == holdAt {
			gitRunForCLITest(t, filepath.Dir(dir), "clone", "-q", "--mirror", repo, dir)
		} else {
			gitRunForCLITest(t, filepath.Dir(dir), "init", "-q", "--bare", dir)
		}
		stores[k] = dir
	}
	for k := 1; k < n; k++ {
		alt := filepath.Join(stores[k], "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
			t.Fatal(err)
		}
		line := filepath.Join(stores[k+1], "objects") + "\n"
		if k == 1 {
			notDir := filepath.Join(outside, "a-file")
			writeTestFile(t, notDir, "not a directory\n")
			line = notDir + "\n" + line
		}
		writeTestFile(t, alt, line)
	}
	alt := filepath.Join(repo, ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, alt, filepath.Join(stores[1], "objects")+"\n")
	dropOwnObjects(t, repo)
	return stores[n]
}

// A repository that borrows objects, as niwa's reference clones do, is
// judged as destroy judges it and written no more than any other. An
// alternate outside the instance (a host mirror) stays an alternate of the
// scratch copy; one inside the instance is copied, and left as it was.
func TestQuestionScan_AlternatesAnswerAsDestroyDoesAndWriteNothing(t *testing.T) {
	t.Run("outside the instance", func(t *testing.T) {
		questionParity(t, true, func(t *testing.T, instanceDir, repo string) string {
			mirror := filepath.Join(canonicalTempDir(t), "mirror.git")
			if strings.HasPrefix(mirror, instanceDir) {
				t.Fatalf("the mirror %s is inside the instance", mirror)
			}
			borrowObjects(t, repo, mirror)
			return mirror
		})
	})
	// Git warns about an alternate that doesn't exist, a line it can't
	// unquote, and goes on with the repository's own objects. So does the copy.
	t.Run("dangling alternates the repository doesn't need", func(t *testing.T) {
		questionParity(t, true, func(t *testing.T, instanceDir, repo string) string {
			gone := filepath.Join(canonicalTempDir(t), "gone", "objects")
			alt := filepath.Join(repo, ".git", "objects", "info", "alternates")
			if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, alt, "# a comment\n"+gone+"\n\"unterminated\n../relative-gone\n")
			return ""
		})
	})
	// An inside store chained to stores outside the instance. With the
	// objects at the last of five, git follows the whole chain. With seven
	// stores and the objects at the seventh, git ignores that store, and the
	// copy must not follow it either, which it would if it borrowed the
	// outside stores and let git count the chain again from the copy.
	t.Run("a chain git follows to its end", func(t *testing.T) {
		questionParity(t, true, func(t *testing.T, instanceDir, repo string) string {
			return chainObjects(t, instanceDir, repo, 5, 5)
		})
	})
	t.Run("a chain of seven, the seventh store ignored", func(t *testing.T) {
		questionParityWith(t, true, false, func(t *testing.T, instanceDir, repo string) string {
			return chainObjects(t, instanceDir, repo, 7, 7)
		})
	})
	t.Run("inside the instance", func(t *testing.T) {
		questionParity(t, true, func(t *testing.T, instanceDir, repo string) string {
			borrowObjects(t, repo, filepath.Join(instanceDir, "refs-mirror.git"))
			return ""
		})
	})
}

func worktreeFindingsOf(res removalpass.DestroyScanResult) []string {
	var out []string
	for _, r := range res.Findings {
		if r.Skipped != "" {
			out = append(out, r.Name+"|skipped|"+r.Skipped)
		}
		for _, l := range r.Losses {
			out = append(out, fmt.Sprintf("%s|%s|%s|%s", r.Name, l.Kind, l.Branch, l.Detail))
		}
	}
	sort.Strings(out)
	return out
}

func questionParity(t *testing.T, squash bool, borrow func(t *testing.T, instanceDir, repo string) (watched string)) {
	questionParityWith(t, squash, true, borrow)
}

// questionParityWith is questionParity; destroyWrites false is for a fixture
// whose objects git can't see, where destroy's scan reads nothing it could
// write to.
func questionParityWith(t *testing.T, squash, destroyWrites bool, borrow func(t *testing.T, instanceDir, repo string) (watched string)) {
	srv, _ := forkForgeServer(t)
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
	instanceDir, repo, other := forkFixture(t)
	root := filepath.Dir(instanceDir)
	if squash {
		gitRunForCLITest(t, other, "merge", "-q", "--squash", "origin/feat")
		gitRunForCLITest(t, other, "commit", "-q", "-m", "squash feat")
		gitRunForCLITest(t, other, "push", "-q", "origin", "main")
	}
	// A commit only the clone holds, so the scan reads more than one branch.
	gitRunForCLITest(t, repo, "checkout", "-q", "-b", "local-only")
	writeTestFile(t, filepath.Join(repo, "l.txt"), "local\n")
	gitRunForCLITest(t, repo, "add", "l.txt")
	gitRunForCLITest(t, repo, "commit", "-q", "-m", "local")
	gitRunForCLITest(t, repo, "checkout", "-q", "main")
	// A linked worktree holding an unpushed commit and an uncommitted file: its findings are what
	// the question turns into scan items beside the repositories'.
	wt := filepath.Join(instanceDir, "linked-wt")
	gitRunForCLITest(t, repo, "worktree", "add", "-q", "-b", "wt-work", wt)
	writeTestFile(t, filepath.Join(wt, "w.txt"), "worktree work\n")
	gitRunForCLITest(t, wt, "add", "w.txt")
	gitRunForCLITest(t, wt, "commit", "-q", "-m", "worktree work")
	writeTestFile(t, filepath.Join(wt, "dirty.txt"), "not committed\n")
	watched := instanceDir
	if borrow != nil {
		// A first scan stores the trees its merges make, so that
		// once the objects are borrowed the later merges find
		// them in the alternate, which git freshens.
		warm := removal.NewEnv(root, canonicalTempDir(t), os.Getenv("PATH"))
		scanLike(t, warm, root, instanceDir, &countingForge{inner: removalpass.NewDestroyForge(provision.GitHubToken)})
		warm.Close()
		if w := borrow(t, instanceDir, repo); w != "" {
			watched = w
		}
	}

	home := canonicalTempDir(t)
	destroyEnv := removal.NewEnv(root, home, os.Getenv("PATH"))
	defer destroyEnv.Close()
	destroyForge := &countingForge{inner: removalpass.NewDestroyForge(provision.GitHubToken)}
	time.Sleep(1100 * time.Millisecond)
	beforeDestroy := [2]map[string]string{instanceSnapshot(t, instanceDir), instanceSnapshot(t, watched)}
	want := scanLike(t, destroyEnv, root, instanceDir, destroyForge)
	afterDestroy := [2]map[string]string{instanceSnapshot(t, instanceDir), instanceSnapshot(t, watched)}
	if destroyWrites && reflect.DeepEqual(beforeDestroy, afterDestroy) {
		t.Errorf("destroy's own scan wrote nothing here, so the fixture proves nothing about the question")
	}

	questionEnv := removal.NewEnv(root, canonicalTempDir(t), os.Getenv("PATH"))
	defer questionEnv.Close()
	questionEnv.EnableReadOnlyScan()
	questionForge := &countingForge{inner: removalpass.NewDestroyForge(provision.GitHubToken)}
	// Let a modification time tick over, so a touched file shows.
	time.Sleep(1100 * time.Millisecond)
	before := instanceSnapshot(t, instanceDir)
	got := scanLike(t, questionEnv, root, instanceDir, questionForge)
	after := instanceSnapshot(t, instanceDir)

	if !reflect.DeepEqual(before, after) {
		for k, v := range after {
			if before[k] != v {
				t.Errorf("the question changed %s: %q -> %q", k, before[k], v)
			}
		}
		for k := range before {
			if _, ok := after[k]; !ok {
				t.Errorf("the question removed %s", k)
			}
		}
	}
	if !reflect.DeepEqual(findingsOf(want), findingsOf(got)) {
		t.Errorf("the question's findings differ from destroy's:\n destroy:  %q\n question: %q", findingsOf(want), findingsOf(got))
	}
	if len(findingsOf(want)) == 0 {
		t.Errorf("the fixture produced no finding; the parity check proves nothing")
	}
	if !reflect.DeepEqual(destroyForge.calls, questionForge.calls) {
		t.Errorf("forge lookups differ: destroy %q, question %q", destroyForge.calls, questionForge.calls)
	}
	if !squash && len(destroyForge.calls) == 0 {
		t.Errorf("the forge was never consulted")
	}
	if !reflect.DeepEqual(worktreeFindingsOf(want), worktreeFindingsOf(got)) {
		t.Errorf("the question's worktree findings differ from destroy's:\n destroy:  %q\n question: %q", worktreeFindingsOf(want), worktreeFindingsOf(got))
	}
	if len(worktreeFindingsOf(want)) == 0 {
		t.Errorf("the linked worktree gave no finding; the worktree parity check proves nothing")
	}
	for _, f := range append(findingsOf(got), worktreeFindingsOf(got)...) {
		if scratchCopyFailure(f) {
			t.Errorf("the question's scan failed on its scratch copy: %q", f)
		}
	}
}

// scratchCopyFailure matches diagnostics emitted when the read-only scan
// cannot make its scratch copy, not the name of a path quoted by git.
func scratchCopyFailure(detail string) bool {
	for _, diagnostic := range []string{
		"scratch directory check:",
		"scratch directory unusable:",
		"no scratch directory",
		"creating the scratch copy of the objects:",
		"copying the repository's objects:",
		"the repository's objects are too large to copy for a read-only scan",
	} {
		if strings.Contains(detail, diagnostic) {
			return true
		}
	}
	return false
}

func TestScratchCopyFailure(t *testing.T) {
	for _, tc := range []struct {
		detail string
		want   bool
	}{
		{"error: object directory /tmp/scratch-demo/gone does not exist; check .git/objects/info/alternates", false},
		{"error: object directory /tmp/gone does not exist", false},
		{"checking whether the commits landed on origin failed: scratch directory check: stat /tmp/missing: no such file or directory", true},
		{"creating the scratch copy of the objects: permission denied", true},
		{"copying the repository's objects: permission denied", true},
		{"no scratch directory", true},
	} {
		if got := scratchCopyFailure(tc.detail); got != tc.want {
			t.Errorf("scratchCopyFailure(%q) = %v, want %v", tc.detail, got, tc.want)
		}
	}
}

// A copy the question can't make is a check that couldn't run: the unit is
// kept with a could-not-check item naming why, never answered removed. Here
// the scratch directory is gone, which only the copy needs.
func TestQuestionScan_AFailedScratchCopyKeepsAsCouldNotCheck(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-token")
	srv, _ := forkForgeServer(t)
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
	instanceDir, _, other := forkFixture(t)
	root := filepath.Dir(instanceDir)
	// A squash merge, so the scan's content test runs merge-tree.
	gitRunForCLITest(t, other, "merge", "-q", "--squash", "origin/feat")
	gitRunForCLITest(t, other, "commit", "-q", "-m", "squash feat")
	gitRunForCLITest(t, other, "push", "-q", "origin", "main")

	env := removal.NewEnv(root, canonicalTempDir(t), os.Getenv("PATH"))
	defer env.Close()
	env.EnableReadOnlyScan()
	if env.Scratch == nil {
		t.Fatal("the env has no scratch directory")
	}
	if err := os.RemoveAll(env.Scratch.Dir); err != nil {
		t.Fatal(err)
	}
	res := scanLike(t, env, root, instanceDir, &countingForge{inner: removalpass.NewDestroyForge(provision.GitHubToken)})
	if res.Err != nil {
		t.Fatalf("the scan failed as a whole: %v", res.Err)
	}
	items := removalpass.QuestionItems(res.Scan, res.Findings)
	found := false
	for _, c := range items {
		if c.Class == removal.KeepCouldNotCheck && strings.Contains(c.Evidence, "scratch directory check:") {
			found = true
		}
	}
	if !found {
		t.Errorf("no could-not-check item names the scratch failure: %+v", items)
	}
}
