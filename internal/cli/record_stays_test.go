package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A removal that keeps its instance takes its removal record back only while
// everything the record lists is still there. A claude rm that ran may have
// deleted some of it, also when it failed.

// claudeRmFails makes every claude rm run and fail with err.
func claudeRmFails(t *testing.T, err error) {
	t.Helper()
	prev := removeClaudeSessionFunc
	removeClaudeSessionFunc = func(context.Context, string) (string, error) { return "", err }
	t.Cleanup(func() { removeClaudeSessionFunc = prev })
}

var claudeRmCases = []struct {
	name  string
	err   error
	stays bool
}{
	{"it ran", errors.New("exit status 1"), true},
	{"niwa's check refused to start it", &removal.VetError{}, false},
	{"niwa found the session running", &claudeRemovalRefusal{msg: "still running"}, false},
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
	prev := removeClaudeSessionFunc
	removeClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if err := os.RemoveAll(filepath.Join(alpha, workspace.StateDir)); err != nil {
			t.Error(err)
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removeClaudeSessionFunc = prev })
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
	if recs, err := release.Removals(userHomeDir(), f.root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}
