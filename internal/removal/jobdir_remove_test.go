package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal/removaltest"
)

func passJudge(string) error { return nil }

func (f vetFixture) removeJobDir(ctx context.Context, judge func(string) error) (bool, error) {
	return RemoveJobDir(ctx, f.jobs, f.home, f.id, judge)
}

func assertJobDirGone(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there: %v", dir, err)
	}
}

func assertThere(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}

// jobClone is a git fixture whose job directory holds a clean, pushed clone
// under tmp/app, and the rule's judgment of that directory.
type jobClone struct {
	vetFixture
	git   fixture
	clone string
}

func newJobClone(t *testing.T) jobClone {
	t.Helper()
	f := jobClone{vetFixture: newVetFixture(t), git: newFixture(t)}
	f.clone = filepath.Join(f.jobDir, "tmp", "app")
	gitRun(t, f.jobDir, "clone", "-q", "-b", "main", f.git.remoteURL, f.clone)
	return f
}

func (f jobClone) judge(t *testing.T) func(string) error {
	return func(dir string) error {
		empty := t.TempDir()
		v := EvaluateHand(context.Background(), Unit{Name: "ws-1", InstancePath: empty, JobDir: dir}, f.git.policy(t))
		if c, held := v.First(); held {
			return errors.New(c.Evidence)
		}
		return nil
	}
}

func TestRemoveJobDirRemovesATreeWithReadOnlyDirectoriesAndLinks(t *testing.T) {
	f := newVetFixture(t)
	inner := filepath.Join(f.jobDir, "tmp", "gomod", "m@v1")
	readOnlyDir(t, inner)
	if err := os.Chmod(filepath.Dir(inner), 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../scratch/out", filepath.Join(f.jobDir, "tmp", "link")); err != nil {
		t.Fatal(err)
	}
	neighbour := filepath.Join(f.jobs, "12345678")
	writeFile(t, filepath.Join(neighbour, "state.json"), "{}")

	began, err := f.removeJobDir(context.Background(), passJudge)
	if err != nil || !began {
		t.Fatalf("RemoveJobDir: began %v, %v", began, err)
	}
	assertJobDirGone(t, f.jobDir)
	assertThere(t, filepath.Join(neighbour, "state.json"))
}

func TestRemoveJobDirNeedsAJudgment(t *testing.T) {
	f := newVetFixture(t)
	if began, err := f.removeJobDir(context.Background(), nil); err == nil || began {
		t.Fatalf("with no judge: began %v, %v; want a refusal", began, err)
	}
	refused := errors.New("held")
	if began, err := f.removeJobDir(context.Background(), func(string) error { return refused }); !errors.Is(err, refused) || began {
		t.Fatalf("with a judge that refuses: began %v, %v", began, err)
	}
	assertThere(t, filepath.Join(f.jobDir, "state.json"), filepath.Join(f.jobDir, "scratch", "out"))
}

func TestRemoveJobDirWithNoDirectoryIsDone(t *testing.T) {
	f := newVetFixture(t)
	if err := os.RemoveAll(f.jobDir); err != nil {
		t.Fatal(err)
	}
	if began, err := f.removeJobDir(context.Background(), passJudge); err != nil || began {
		t.Fatalf("began %v, %v; want nothing to do", began, err)
	}
}

func TestRemoveJobDirRefusesALinkThatLeavesIt(t *testing.T) {
	f := newVetFixture(t)
	out := removaltest.NewOutside(t)
	if err := os.Symlink(out.Dir, filepath.Join(f.jobDir, "scratch", "elsewhere")); err != nil {
		t.Fatal(err)
	}
	began, err := f.removeJobDir(context.Background(), passJudge)
	if ve := (*VetError)(nil); !errors.As(err, &ve) || began {
		t.Fatalf("began %v, %v; want the vet's refusal", began, err)
	}
	out.AssertUnchanged(t)
	assertThere(t, filepath.Join(f.jobDir, "scratch", "out"))
}

// Anything that changed while the judgment ran keeps the whole directory.
func TestRemoveJobDirKeepsWhatChangedDuringTheJudgment(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, f vetFixture){
		"a new file":     func(t *testing.T, f vetFixture) { writeFile(t, filepath.Join(f.jobDir, "scratch", "new"), "n") },
		"a longer file":  func(t *testing.T, f vetFixture) { writeFile(t, filepath.Join(f.jobDir, "scratch", "out"), "longer") },
		"a removed file": func(t *testing.T, f vetFixture) { _ = os.Remove(filepath.Join(f.jobDir, "scratch", "out")) },
		"another directory at its path": func(t *testing.T, f vetFixture) {
			if err := os.Rename(f.jobDir, f.jobDir+".aside"); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(f.jobDir, "state.json"), "{}")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newVetFixture(t)
			began, err := f.removeJobDir(context.Background(), func(string) error { change(t, f); return nil })
			if !WalkChanged(err) || began {
				t.Fatalf("began %v, %v; want a change during the pass with nothing removed", began, err)
			}
			assertThere(t, filepath.Join(f.jobDir, "state.json"))
		})
	}
}

// A directory swapped for a link right before the removal opens it stops the
// removal, and nothing the link points to is touched.
func TestRemoveJobDirNeverFollowsADirectorySwappedForALink(t *testing.T) {
	f := newVetFixture(t)
	out := removaltest.NewOutside(t)
	swap := removaltest.NewSwap(filepath.Join(f.jobDir, "scratch"), out.Dir)
	judged := false
	defer SetBeforeOpenHook(func(p string) {
		if judged {
			swap.Hook(p)
		}
	})()
	_, err := f.removeJobDir(context.Background(), func(string) error { judged = true; return nil })
	swap.AssertFired(t)
	if !WalkChanged(err) {
		t.Fatalf("got %v; want a change during the pass", err)
	}
	out.AssertUnchanged(t)
}

func TestRemoveJobDirGoesThroughAJudgedRepository(t *testing.T) {
	f := newJobClone(t)
	if began, err := f.removeJobDir(context.Background(), f.judge(t)); err != nil || !began {
		t.Fatalf("began %v, %v; want the clean, pushed clone removed", began, err)
	}
	assertJobDirGone(t, f.jobDir)
}

func TestRemoveJobDirKeepsAnUnpushedCommit(t *testing.T) {
	f := newJobClone(t)
	gitRun(t, f.clone, "commit", "-q", "--allow-empty", "-m", "only here")
	head := gitRun(t, f.clone, "rev-parse", "HEAD")
	if began, err := f.removeJobDir(context.Background(), f.judge(t)); err == nil || began {
		t.Fatalf("began %v, %v; want it kept", began, err)
	}
	if got := gitRun(t, f.clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD is %s, want %s", got, head)
	}
}

// Time that runs out inside a repository leaves something the rule still lets
// go, so the next run finishes instead of finding half a repository.
func TestRemoveJobDirThatRunsOutOfTimeIsFinishedByTheNext(t *testing.T) {
	for _, stopAt := range []string{"tmp/app/" + removingGitName, "tmp/app/" + removingGitName + "/objects", "tmp/wt"} {
		t.Run(stopAt, func(t *testing.T) {
			f := newJobClone(t)
			gitRun(t, f.clone, "worktree", "add", "-q", "--detach", filepath.Join(f.jobDir, "tmp", "wt"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			seen, unmarked := 0, false
			restore := SetBeforeOpenHook(func(p string) {
				if _, err := os.Lstat(filepath.Join(f.clone, ".git")); err != nil {
					unmarked = true
				}
				if unmarked && p == filepath.Join(f.jobDir, filepath.FromSlash(stopAt)) {
					seen++
					cancel()
				}
			})
			began, err := f.removeJobDir(ctx, f.judge(t))
			restore()
			if seen == 0 || !began || !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped %d times, began %v, %v; want a removal cut off half-way", seen, began, err)
			}
			assertThere(t, f.jobDir)

			if _, err := f.removeJobDir(context.Background(), f.judge(t)); err != nil {
				t.Fatalf("the second run: %v", err)
			}
			assertJobDirGone(t, f.jobDir)
		})
	}
}

// A linked worktree whose repository is outside the job directory is judged
// as before; once let go, its repository keeps every commit and ref.
func TestRemoveJobDirWithAWorktreeOfAnOutsideRepository(t *testing.T) {
	f := newJobClone(t)
	wt := filepath.Join(f.jobDir, "tmp", "wt")
	gitRun(t, f.git.clone, "worktree", "add", "-q", "-b", "side", wt)
	gitRun(t, wt, "commit", "-q", "--allow-empty", "-m", "on side")
	refs := gitRun(t, f.git.clone, "for-each-ref")

	before := f.judge(t)(f.jobDir)
	began, err := f.removeJobDir(context.Background(), f.judge(t))
	if (before == nil) != (err == nil) || began != (err == nil) {
		t.Fatalf("the rule said %v, the removal began %v, %v", before, began, err)
	}
	t.Logf("the rule: %v", before)
	if got := gitRun(t, f.git.clone, "for-each-ref"); got != refs {
		t.Errorf("the outside repository's refs changed:\n%s\nwant\n%s", got, refs)
	}
	if err == nil {
		assertJobDirGone(t, f.jobDir)
	} else {
		assertThere(t, filepath.Join(wt, ".git"))
	}
}

// A repository in the job directory with a linked worktree outside it stays:
// removing it would break the worktree.
func TestRemoveJobDirKeepsARepositoryWithAWorktreeOutside(t *testing.T) {
	f := newJobClone(t)
	wt := filepath.Join(f.base, "outside-wt")
	gitRun(t, f.clone, "worktree", "add", "-q", "-b", "side", wt)
	began, err := f.removeJobDir(context.Background(), f.judge(t))
	if err == nil || began {
		t.Fatalf("began %v, %v; want it kept for the worktree outside", began, err)
	}
	t.Logf("the rule: %v", err)
	if s := gitRun(t, wt, "status", "--porcelain"); strings.TrimSpace(s) != "" {
		t.Errorf("the outside worktree reads %q", s)
	}
}
