package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A removal that keeps its instance takes its removal record back only while
// everything the record lists is still there. A claude rm that ran may have
// deleted some of it, also when it failed.

// claudeRmFails makes every claude rm run and fail with err.
func claudeRmFails(t *testing.T, err error) {
	t.Helper()
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) { return "", err }
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
}

var claudeRmCases = []struct {
	name  string
	err   error
	stays bool
}{
	{"it ran", errors.New("exit status 1"), true},
	{"niwa's check refused to start it", &removal.VetError{}, false},
	{"niwa found the session running", &removalpass.ClaudeRemovalRefusal{Msg: "still running"}, false},
}

func TestPassMarked_TheRecordStaysOnceClaudeRmRan(t *testing.T) {
	for _, c := range claudeRmCases {
		t.Run(c.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			passGit(t, f.clone, "checkout", "-q", "--detach", "origin/main")
			old := pushedAmendLeftover(t, f.clone)
			claudeRmFails(t, c.err)
			if res := f.run(t); res.Reaped != 0 {
				t.Fatalf("reaped though claude rm failed\n%s", f.stderr.String())
			}
			if !c.stays {
				if recs := leftoverRecords(t, f.root); len(recs) != 0 {
					t.Errorf("removal records %+v; want none", recs)
				}
				return
			}
			recs := leftoverRecords(t, f.root)
			if len(recs) != 1 || len(recs[0].LetGo) != 1 || recs[0].LetGo[0].Commit != old {
				t.Errorf("removal records %+v; want one listing %s", recs, old)
			}
		})
	}
}

func TestCleanup_TheRecordStaysOnceClaudeRmRan(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	old := pushedAmendLeftover(t, cloneAt(t, f.root, filepath.Join(f.jobs, tgtAlpha.sessionID[:8]), "tmp"))
	claudeRmFails(t, errors.New("exit status 1"))
	if out, _, err := f.run(t, tgtAlpha.sessionID); err == nil {
		t.Fatalf("cleanup went ahead though claude rm failed\n%s", out)
	}
	assertRecorded(t, f.root, tgtAlpha.instanceName, "job:tmp/app", old)
}

func TestDestroy_TheRecordStaysOnceClaudeRmRan(t *testing.T) {
	root, _, _ := destroyVetSetup(t, false, false, "")
	alpha := filepath.Join(root, "alpha")
	old := pushedAmendLeftover(t, cloneAt(t, root, alpha, "tools"))
	// The instance stops being one, so its removal is refused before it begins.
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if err := os.RemoveAll(filepath.Join(alpha, workspace.StateDir)); err != nil {
			t.Error(err)
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
	if err := runDestroy(destroyCmd, []string{"alpha"}); err == nil {
		t.Fatal("destroy went ahead")
	}
	assertRecorded(t, root, "alpha", "tools/app", old)
}

func TestBranchesStillThere(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	clone := cloneAt(t, root, inst, "tools")
	passGit(t, clone, "branch", "feat")
	at := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "feat"))
	rel := release.Release{Item: release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feat"}, Commit: at}
	if !branchesStillThere(inst, []release.Release{rel}) {
		t.Error("the branch is there and read as gone")
	}
	detached := rel
	detached.Item.Kind = release.KindDetached
	if branchesStillThere(inst, []release.Release{rel, detached}) {
		t.Error("a detached HEAD read as still there")
	}
	commitUnpushed(t, clone)
	passGit(t, clone, "branch", "-f", "feat", "HEAD")
	if branchesStillThere(inst, []release.Release{rel}) {
		t.Error("a branch that moved read as still there")
	}
	passGit(t, clone, "branch", "-D", "feat")
	if branchesStillThere(inst, []release.Release{rel}) {
		t.Error("a branch that is gone read as still there")
	}
}

// Work can go on while the prompt of destroy --workspace is open.
func TestDestroyWorkspace_WorkDoneWhileThePromptIsOpenKeepsEverything(t *testing.T) {
	for _, tc := range []struct {
		name, dir string
		work      func(t *testing.T, root, clone string)
		want      string
	}{
		{"a commit in an instance", "alpha/tools", func(t *testing.T, _, clone string) { commitUnpushed(t, clone) }, "main"},
		{"a commit in an unlisted directory", "loose", func(t *testing.T, _, clone string) { commitUnpushed(t, clone) }, "main"},
		{"a new clone in an instance", "alpha/tools", func(t *testing.T, root, clone string) {
			late := filepath.Join(filepath.Dir(clone), "late")
			passGit(t, root, "clone", "-q", strings.TrimSpace(passGitOut(t, clone, "remote", "get-url", "origin")), late)
			commitUnpushed(t, late)
		}, "late"},
		{"a leftover the record wouldn't list", "alpha/tools", func(t *testing.T, _, clone string) { pushedAmendLeftover(t, clone) }, "a commit was left behind in alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha"})
			cloneAt(t, root, root, tc.dir)
			prev := afterDestroyJudgment
			afterDestroyJudgment = func(string) {
				clone := filepath.Join(root, tc.dir, "app")
				if _, err := os.Stat(clone); err != nil {
					// An unlisted directory is under its holding name by now.
					held, _ := filepath.Glob(filepath.Join(root, workspace.HoldingPrefix+"*", "app"))
					if len(held) != 1 {
						t.Fatalf("held directories %v; want one", held)
					}
					clone = held[0]
				}
				tc.work(t, root, clone)
			}
			t.Cleanup(func() { afterDestroyJudgment = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("destroy --workspace = %v; want a refusal naming %q\n%s", err, tc.want, stderr)
			}
			assertInstancesExist(t, root, "alpha")
			if recs := leftoverRecords(t, root); len(recs) != 0 {
				t.Errorf("removal records %+v; want none", recs)
			}
			assertNoHolding(t, root)
		})
	}
}

// The second judgment takes minutes, and only a comparison of each clone comes
// after the session and worktree checks. A commit made in between must show.
func TestDestroyWorkspace_ACommitAfterTheSecondLookKeepsEverything(t *testing.T) {
	for _, tc := range []struct {
		name, held string
		work       func(t *testing.T, clone string) string
		want       string
	}{
		{"on the branch", "", commitUnpushed, "ref refs/heads/main"},
		{"left on a detached HEAD", "", func(t *testing.T, clone string) string {
			passGit(t, clone, "checkout", "-q", "--detach")
			id := commitUnpushed(t, clone)
			passGit(t, clone, "checkout", "-q", "main")
			return id
		}, "git's logs in"},
		{"amended and pushed", "", pushedAmendLeftover, "git's logs in"},
		{"in an unlisted directory", "loose", commitUnpushed, "ref refs/heads/main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha"})
			dir := filepath.Join("alpha", "tools")
			if tc.held != "" {
				dir = tc.held
			}
			cloneAt(t, root, root, dir)
			prev := afterDestroyLook
			afterDestroyLook = func(string) {
				clone := filepath.Join(root, dir, "app")
				if tc.held != "" {
					found, _ := filepath.Glob(filepath.Join(root, workspace.HoldingPrefix+"*", "app"))
					if len(found) != 1 {
						t.Fatalf("held directories %v; want one", found)
					}
					clone = found[0]
				}
				tc.work(t, clone)
			}
			t.Cleanup(func() { afterDestroyLook = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("destroy --workspace = %v; want a refusal naming %q\n%s", err, tc.want, stderr)
			}
			assertInstancesExist(t, root, "alpha")
			if recs := leftoverRecords(t, root); len(recs) != 0 {
				t.Errorf("removal records %+v; want none", recs)
			}
			assertNoHolding(t, root)
		})
	}
}

// afterWorktrees removes worktrees for real and runs then once the nth is gone.
type afterWorktrees struct {
	left *int
	then func()
}

func (r afterWorktrees) RemoveWorktree(instance, workTree, adminDir string) error {
	err := removal.RemoveWorktree(instance, workTree, adminDir)
	if *r.left--; *r.left == 0 {
		r.then()
	}
	return err
}

// Removing the first instances can take long, and work can go on in a later
// one, which is compared again right before it goes. Its own worktree is gone
// by then, and that alone is no difference.
func TestDestroyWorkspace_WorkInALaterInstanceKeepsIt(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		loose      bool
		work       func(t *testing.T, clone string)
	}{
		{name: "nothing done"},
		{name: "a commit", want: "ref refs/heads/main", work: func(t *testing.T, clone string) { commitUnpushed(t, clone) }},
		{name: "a commit left on a detached HEAD", want: "git's log logs/HEAD", work: func(t *testing.T, clone string) {
			passGit(t, clone, "checkout", "-q", "--detach")
			commitUnpushed(t, clone)
			passGit(t, clone, "checkout", "-q", "main")
		}},
		{name: "a stash", want: "stash", work: func(t *testing.T, clone string) {
			writeTestFile(t, filepath.Join(clone, "README"), "changed\n")
			passGit(t, clone, "stash", "-q")
		}},
		{name: "an untracked file", want: "notes.txt", work: func(t *testing.T, clone string) {
			writeTestFile(t, filepath.Join(clone, "notes.txt"), "mine\n")
		}},
		{name: "a commit in an unlisted directory", want: "ref refs/heads/main", loose: true,
			work: func(t *testing.T, clone string) { commitUnpushed(t, clone) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lockTestHome(t)
			root := destroyTestSetup(t, []string{"alpha", "beta"})
			workspaceRuledWorktreeInstance(t, root, "alpha", "wt")
			clone, _ := workspaceRuledWorktreeInstance(t, root, "beta", "wtb")
			if tc.loose {
				passGit(t, root, "clone", "-q", "file://"+root+"-app.git", filepath.Join(root, "loose", "app"))
			}
			left := 2
			prev := removalpass.WorktreeRemover
			removalpass.WorktreeRemover = afterWorktrees{left: &left, then: func() {
				if tc.loose {
					found, _ := filepath.Glob(filepath.Join(root, workspace.HoldingPrefix+"*", "app"))
					if len(found) != 1 {
						t.Fatalf("held directories %v; want one", found)
					}
					clone = found[0]
				}
				if tc.work != nil {
					tc.work(t, clone)
				}
			}}
			t.Cleanup(func() { removalpass.WorktreeRemover = prev })

			err, stderr := runWorkspaceDestroy(t, root)
			if left != 0 {
				t.Fatalf("%d worktrees weren't removed: %v\n%s", left, err, stderr)
			}
			if tc.work == nil {
				if _, statErr := os.Lstat(root); err != nil || !os.IsNotExist(statErr) {
					t.Fatalf("destroy --workspace = %v; want the workspace gone\n%s", err, stderr)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "was kept") {
				t.Fatalf("destroy --workspace = %v; want a refusal naming %q\n%s", err, tc.want, stderr)
			}
			if _, err := os.Lstat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
				t.Errorf("alpha is still there: %v", err)
			}
			if tc.loose {
				if _, err := os.Lstat(filepath.Join(root, "loose", "app", "work.txt")); err != nil {
					t.Errorf("the unlisted directory lost its work: %v", err)
				}
			} else {
				assertInstancesExist(t, root, "beta")
			}
			assertNoHolding(t, root)
		})
	}
}

// A root with no instance left still records what its directories let go.
func TestDestroyEmptyRoot_AnUnlistedDirectorysLeftoverIsRecorded(t *testing.T) {
	lockTestHome(t)
	root := destroyTestSetup(t, nil)
	old := pushedAmendLeftover(t, unlistedClone(t, root, "loose"))
	chdirTo(t, root)
	t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
	setDestroyFlags(t, false, false, "")
	stderr := quietDestroyCmd()
	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy: %v\n%s", err, stderr.String())
	}
	assertRecorded(t, root, "loose", "app", old)
}

// A leftover put in a session's job directory after the judgment isn't in the
// removal record, so it keeps the unit.
func TestPassJobDirs_ALeftoverAddedWhileTheGateRunsKeepsTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	staged := filepath.Join(t.TempDir(), "app")
	remote := filepath.Join(filepath.Dir(f.root), "remote", "app.git")
	passGit(t, filepath.Dir(staged), "clone", "-q", "file://"+remote, staged)
	passGit(t, staged, "checkout", "-q", "--detach", "origin/main")
	pushedAmendLeftover(t, staged)
	f.moveInTheGate(t, staged, filepath.Join(f.jobsDir, passSessionID[:8], "app"))

	res := f.run(t)
	f.kept(t, res, "a commit was left behind in it")
	if recs, err := release.Removals(enginebase.HomeDir(), f.root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}
