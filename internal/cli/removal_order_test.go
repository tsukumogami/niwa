package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// unlockTree gives every directory under dir its mode back.
func unlockTree(dir string) {
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}

// lockedDirIn plants a directory holding a file inside parent and takes its
// mode away, so a delete of parent stops there. It is undone at cleanup.
func lockedDirIn(t *testing.T, parent string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a directory's mode doesn't stop root deleting in it")
	}
	sub := filepath.Join(parent, "locked")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
}

func listedAs(t *testing.T, root, name string) string {
	t.Helper()
	recs, err := workspace.EnumerateInstanceRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Name == name {
			if r.State == "" {
				return "ready"
			}
			return r.State
		}
	}
	return ""
}

func destroyAlpha(t *testing.T, root string) error {
	t.Helper()
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	scanFileRemotes(t)
	return runDestroy(destroyCmd, []string{"alpha"})
}

func assertPath(t *testing.T, p string, want bool) {
	t.Helper()
	_, err := os.Lstat(p)
	if (err == nil) != want {
		t.Errorf("%s present = %v, want %v", p, err == nil, want)
	}
}

// --- the flip ---------------------------------------------------------

// The flip comes after the judgment and before the first deletion on destroy:
// at the flip the clone and the worktree are whole and the marker reads
// ready; by the time the worktree is removed it reads removing.
func TestRemovalOrder_DestroyFlipsAfterTheJudgmentAndBeforeTheFirstDeletion(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	flipped := false
	atFlip(t, func() {
		flipped = true
		assertMarkerReads(t, inst, workspace.LifecycleReady)
		assertPath(t, filepath.Join(clone, "README"), true)
		assertPath(t, filepath.Join(wt, "README"), true)
		assertPath(t, filepath.Join(root, ".niwa", "removals"), false)
	})
	var atWalk string
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		st, err := workspace.LoadState(instance)
		if err != nil {
			t.Errorf("reading the marker at the worktree walk: %v", err)
		} else {
			atWalk = st.EffectiveLifecycle()
		}
		return prev.RemoveWorktree(instance, workTree, adminDir)
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	if err := destroyAlpha(t, root); err != nil {
		t.Fatalf("destroy = %v", err)
	}
	if !flipped {
		t.Fatal("the flip never ran")
	}
	if atWalk != workspace.LifecycleRemoving {
		t.Errorf("the marker read %q when the worktree walk began; want removing", atWalk)
	}
	assertPath(t, inst, false)
}

// A failed flip deletes nothing and leaves the marker ready; the answer is a
// check that couldn't run.
func TestRemovalOrder_AFailedFlipDeletesNothingAndIsCouldNotCheck(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	prev := removalpass.MarkRemovingFunc
	removalpass.MarkRemovingFunc = func(string) (string, error) { return "", errors.New("disk is full") }
	t.Cleanup(func() { removalpass.MarkRemovingFunc = prev })
	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy removed an instance whose marker couldn't be written")
	}
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("answer = %q, want %q (%v)", got, clidoc.AnswerCouldNotCheck, err)
	}
	if strings.Contains(err.Error(), "--force") {
		t.Errorf("the refusal names --force: %v", err)
	}
	assertMarkerReads(t, inst, workspace.LifecycleReady)
	assertPath(t, filepath.Join(clone, "README"), true)
	assertPath(t, filepath.Join(wt, "README"), true)
}

// A keep (an unpushed commit) is the judgment's: nothing is flipped, staged
// or deleted, and the marker stays ready.
func TestRemovalOrder_AKeepFlipsNothingAndStagesNothing(t *testing.T) {
	root, clone, _ := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	passGit(t, clone, "checkout", "-q", "-b", "never-pushed")
	writeTestFile(t, filepath.Join(clone, "work.txt"), "only here\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "unpushed")
	called := false
	atFlip(t, func() { called = true })
	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy removed an instance holding an unpushed commit")
	}
	if called {
		t.Error("the flip was reached for a kept instance")
	}
	assertMarkerReads(t, inst, workspace.LifecycleReady)
	assertPath(t, filepath.Join(inst, ".niwa", "removing"), false)
	assertPath(t, filepath.Join(clone, ".git"), true)
}

// New work found by the re-read after the flip restores the marker to ready
// and keeps the instance, the worktree still in place.
func TestRemovalOrder_AReReadAfterTheFlipThatFindsWorkRestoresReady(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	atFlip(t, func() {
		if err := os.WriteFile(filepath.Join(wt, "late.txt"), []byte("late\n"), 0o644); err != nil {
			t.Error(err)
		}
	})
	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy removed an instance whose worktree changed after the judgment")
	}
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerHeld && got != clidoc.AnswerCouldNotCheck {
		t.Errorf("answer = %q, want an existing kind (%v)", got, err)
	}
	assertMarkerReads(t, inst, workspace.LifecycleReady)
	assertPath(t, filepath.Join(wt, "late.txt"), true)
	assertPath(t, filepath.Join(clone, "README"), true)
}

// A removal record that can't be written restores the marker to ready.
func TestRemovalOrder_AFailedRemovalRecordRestoresReady(t *testing.T) {
	root, _, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	// The record is written for a released or waived item; with none, nothing
	// is written, so this path is the restore of a worktree walk that stopped
	// with nothing deleted.
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		return &removal.WalkStop{Path: workTree, Reason: "stopped before deleting anything: " + workTree}
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	if err := destroyAlpha(t, root); err == nil {
		t.Fatal("destroy went on past a worktree that couldn't be removed")
	}
	assertMarkerReads(t, inst, workspace.LifecycleReady)
	assertPath(t, filepath.Join(wt, "README"), true)
}

// --- staging, the prelude and the retry ------------------------------

// A clone stopped in the middle of its delete is in staging, the instance
// lists as half-removed with its marker, and the retry finishes it: with the
// staged remains still undeletable the retry stops as a check that couldn't
// run before it judges anything; once they can go, the directory is gone,
// with no report of uncommitted changes for the remains.
func TestRemovalRetry_ACloneStoppedMidDeleteIsFinishedByTheNextDestroy(t *testing.T) {
	root, clone, wt := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	prev := removalpass.WorktreeRemover
	first := true
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		err := prev.RemoveWorktree(instance, workTree, adminDir)
		if first {
			first = false
			lockedDirIn(t, filepath.Join(clone, ".git"))
		}
		return err
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev; unlockTree(inst) })

	err := destroyAlpha(t, root)
	if err == nil {
		t.Fatal("destroy finished a clone it couldn't delete")
	}
	assertMarkerReads(t, inst, workspace.LifecycleRemoving)
	if got := listedAs(t, root, "alpha"); got != workspace.ListStateHalfRemoved {
		t.Errorf("listed as %q, want half-removed", got)
	}
	assertPath(t, clone, false)
	assertPath(t, wt, false)
	if !stagedremove.HasStaging(inst) {
		t.Error("the clone should be in staging")
	}

	// A sweep forced to fail stops the retry before any judgment.
	err = destroyAlpha(t, root)
	if err == nil {
		t.Fatal("the retry went on past staged remains it couldn't delete")
	}
	if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("answer = %q, want %q (%v)", got, clidoc.AnswerCouldNotCheck, err)
	}
	if strings.Contains(err.Error(), "uncommitted") || strings.Contains(err.Error(), "--force") {
		t.Errorf("the retry judged the remains or named --force: %v", err)
	}
	assertPath(t, inst, true)

	unlockTree(inst)
	if err := destroyAlpha(t, root); err != nil {
		t.Fatalf("the retry after the remains could go: %v", err)
	}
	assertPath(t, inst, false)
}

// The prelude sweeps stale marker temp files whatever the marker reads, and
// deletes staging only when it reads removing.
func TestRemovalPrelude_SweepsTempsAlwaysAndStagingOnlyUnderRemoving(t *testing.T) {
	t.Setenv("HOME", canonicalTempDir(t))
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	temp := filepath.Join(inst, ".niwa", "instance.json.tmp-424242")
	staged := filepath.Join(inst, ".niwa", "removing", "abc-app", "README")
	plant := func() {
		for _, p := range []string{temp, staged} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	plant()
	if err := removalpass.RemovalPrelude(inst); err != nil {
		t.Fatal(err)
	}
	assertPath(t, temp, false)
	assertPath(t, staged, true) // a ready marker: staging is judged like any unknown entry

	if _, err := workspace.MarkRemoving(inst); err != nil {
		t.Fatal(err)
	}
	plant()
	if err := removalpass.RemovalPrelude(inst); err != nil {
		t.Fatal(err)
	}
	assertPath(t, temp, false)
	assertPath(t, filepath.Join(inst, ".niwa", "removing"), false)
}

// A judgment that runs no prelude keeps an instance whose marker reads
// removing with staged remains present, as a check that couldn't run naming
// niwa destroy: the hand verdict, the reset check and the verdict-only pass.
func TestStagedRemains_EveryJudgmentWithoutAPreludeKeepsTheInstance(t *testing.T) {
	stage := func(t *testing.T, inst string) {
		t.Helper()
		if _, err := workspace.MarkRemoving(inst); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(inst, ".niwa", "removing", "abc-app", "README")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("the hand verdict", func(t *testing.T) {
		t.Setenv("HOME", canonicalTempDir(t))
		root := destroyTestSetup(t, []string{"alpha"})
		inst := filepath.Join(root, "alpha")
		stage(t, inst)
		env := removal.NewEnv(root, os.Getenv("HOME"), "")
		v := handVerdict(context.Background(), env, root, inst, time.Now(), release.Set{}, nil, nil)
		if v.Kind != removal.Keep {
			t.Fatalf("verdict = %v, want a keep", v.Kind)
		}
		found := false
		for _, c := range v.Checks {
			if c.Class == removal.KeepCouldNotCheck && strings.Contains(c.Evidence, "niwa destroy alpha") {
				found = true
			}
		}
		if !found {
			t.Errorf("no could-not-check keep naming niwa destroy alpha: %+v", v.Checks)
		}
	})
	t.Run("the reset check", func(t *testing.T) {
		t.Setenv("HOME", canonicalTempDir(t))
		root := destroyTestSetup(t, []string{"alpha"})
		inst := filepath.Join(root, "alpha")
		stage(t, inst)
		cc := newClaudeCalls(root)
		defer cc.Close()
		err := checkReset(context.Background(), io.Discard, root, inst, cc)
		if err == nil || !strings.Contains(err.Error(), "niwa destroy alpha") {
			t.Fatalf("err %v; want a refusal naming niwa destroy alpha", err)
		}
		var answered interface{ RefusalAnswer() string }
		if !errors.As(err, &answered) || answered.RefusalAnswer() != clidoc.AnswerCouldNotCheck {
			t.Errorf("err %v; want a could-not-check, not work", err)
		}
	})
	t.Run("the verdict-only pass", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		stage(t, f.inst)
		res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, v := range res.Verdicts {
			if strings.Contains(fmt.Sprint(v), "niwa destroy test-ws-pass") {
				found = true
			}
		}
		if !found {
			t.Errorf("verdicts %+v don't keep the staged instance naming niwa destroy", res.Verdicts)
		}
		assertPath(t, filepath.Join(f.inst, ".niwa", "removing", "abc-app", "README"), true)
	})
}

// --- an unreadable marker or a link ------------------------------------

// A directory whose marker can't be read, or whose .niwa/ or instance.json
// is a link, is kept as a check that couldn't run. The refusal says to repair it or
// to move the directory out, names no removal and says nothing about a wake, which
// niwa hasn't asked about. What the link points at is untouched.
func TestRemovalMarker_UnreadableOrLinkedIsCouldNotCheck(t *testing.T) {
	target := canonicalTempDir(t)
	if err := os.WriteFile(filepath.Join(target, "precious"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		plant func(t *testing.T, inst string)
	}{
		{"a marker that isn't JSON", func(t *testing.T, inst string) {
			if err := os.WriteFile(filepath.Join(inst, ".niwa", "instance.json"), []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a linked instance.json", func(t *testing.T, inst string) {
			p := filepath.Join(inst, ".niwa", "instance.json")
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(target, "precious"), p); err != nil {
				t.Fatal(err)
			}
		}},
		{"a linked .niwa", func(t *testing.T, inst string) {
			if err := os.RemoveAll(filepath.Join(inst, ".niwa")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(inst, ".niwa")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", canonicalTempDir(t))
			root := destroyTestSetup(t, []string{"alpha"})
			inst := filepath.Join(root, "alpha")
			tc.plant(t, inst)
			err := markerUnreadableError(inst)
			if err == nil {
				t.Fatal("an unusable marker was accepted")
			}
			if got := removalpass.RefusalAnswerOf(err); got != clidoc.AnswerCouldNotCheck {
				t.Errorf("answer = %q, want %q", got, clidoc.AnswerCouldNotCheck)
			}
			if !strings.Contains(err.Error(), "; repair that and run the same command again, or a person can move alpha "+movesOut) {
				t.Errorf("the way out is wrong: %v", err)
			}
			for _, not := range []string{"--force", "by hand", "owe"} {
				if strings.Contains(err.Error(), not) {
					t.Errorf("the refusal says %q: %v", not, err)
				}
			}
			if err := destroyAlpha(t, root); err == nil {
				t.Error("destroy removed a directory whose marker it couldn't use")
			}
			assertPath(t, inst, true)
			assertPath(t, filepath.Join(target, "precious"), true)
		})
	}
}

// --- the leftover ------------------------------------------------------

// A directory holding nothing but an empty .niwa/ lists as half-removed, and
// niwa destroy by its directory name finishes it; a fully empty directory is
// neither listed nor removed.
func TestRemovalLeftover_ListedAndFinishedByDestroy(t *testing.T) {
	t.Setenv("HOME", canonicalTempDir(t))
	root := destroyTestSetup(t, nil)
	left := filepath.Join(root, "alpha")
	empty := filepath.Join(root, "beta")
	if err := os.MkdirAll(filepath.Join(left, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := listedAs(t, root, "alpha"); got != workspace.ListStateHalfRemoved {
		t.Errorf("leftover listed as %q, want half-removed", got)
	}
	if got := listedAs(t, root, "beta"); got != "" {
		t.Errorf("a fully empty directory listed as %q", got)
	}
	if err := destroyAlpha(t, root); err != nil {
		t.Fatalf("destroy of the leftover = %v", err)
	}
	assertPath(t, left, false)
	assertPath(t, empty, true)
	chdirTo(t, root)
	if err := runDestroy(destroyCmd, []string{"beta"}); err == nil {
		t.Error("destroy removed or resolved a fully empty directory")
	}
	assertPath(t, empty, true)
}

// The listing words half-removed in the list label.
func TestRemovalLeftover_TheListLabelsItHalfRemoved(t *testing.T) {
	if got := listStateLabel(workspace.ListStateHalfRemoved); got != halfRemovedLabel {
		t.Errorf("label = %q, want %q", got, halfRemovedLabel)
	}
}

// The reap pass finishes the empty-.niwa/ leftover and leaves a fully empty
// directory alone, with no tombstone name ever appearing.
func TestRemovalLeftover_TheReapPassFinishesItAndLeavesTheEmptyOneAlone(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	left := filepath.Join(f.root, "leftover")
	empty := filepath.Join(f.root, "emptydir")
	if err := os.MkdirAll(filepath.Join(left, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	realRemoval(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	if _, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	assertPath(t, left, false)
	assertPath(t, empty, true)
	assertNoTombstone(t, f.root)
}

// --- the reap pass on the same order ----------------------------------

// A reap that stops in the middle of a clone leaves the same half-removed
// instance niwa destroy would; the next pass finishes it through the
// prelude, and no tombstone name appears at any point.
func TestRemovalReap_AStopMidCloneIsFinishedByTheNextPass(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	locked := false
	realRemoval(t)
	inner := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
		if !locked {
			locked = true
			lockedDirIn(t, filepath.Join(f.clone, ".git"))
		}
		return inner(p, at)
	}
	t.Cleanup(func() { unlockTree(f.inst) })

	scope := removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, scope)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 {
		t.Fatalf("reaped %d, want the stopped removal not counted", res.Reaped)
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleRemoving)
	if got := listedAs(t, f.root, "test-ws-pass"); got != workspace.ListStateHalfRemoved {
		t.Errorf("listed as %q, want half-removed", got)
	}
	assertNoTombstone(t, f.root)

	unlockTree(f.inst)
	res, err = runPass(context.Background(), f.root, removalpass.PassActAll, scope)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 {
		t.Fatalf("reaped %d on the retry, want 1\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	assertPath(t, f.inst, false)
	assertNoTombstone(t, f.root)
}

// A change under .niwa/ between the re-read and the flip (a helper pid
// record) keeps the unit, restores the marker, writes no removal record and
// leaves the directory at its own name; the flip alone raises no diff.
func TestRemovalReap_AChangeUnderNiwaBetweenTheReReadAndTheFlipKeepsTheUnit(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	realRemoval(t)
	atFlip(t, func() {
		if err := os.WriteFile(filepath.Join(f.inst, ".niwa", "late-record.json"), []byte("{}"), 0o644); err != nil {
			t.Error(err)
		}
	})
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(res.Kept) != 1 {
		t.Fatalf("reaped %d, kept %+v; want the unit kept\nstderr:\n%s", res.Reaped, res.Kept, f.stderr.String())
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleReady)
	assertPath(t, f.inst, true)
	assertNoTombstone(t, f.root)
}

// --- step 5: the on-reap command and the session record, after the directory

// onReapOrderConfig appends an on-reap command that records, in its log,
// whether the instance directory was already gone and the session's mapping
// still there when it ran; flag, when it exists, lets the command succeed.
func onReapOrderConfig(t *testing.T, root, sid, log, flag string) {
	t.Helper()
	mapping := filepath.Join(root, ".niwa", "sessions", sid+".json")
	appendOnReapConfig(t, root, fmt.Sprintf(
		`command = "if [ -e '%s' ]; then if [ ! -e \"$NIWA_INSTANCE_PATH\" ] && [ -e '%s' ]; then echo \"gone-then-command:$NIWA_INSTANCE_PATH\" >> '%s'; fi; else exit 1; fi"`,
		flag, mapping, log))
}

// On destroy the directory goes first, the on-reap command next with the
// instance's original path, the mapping's deletion last. A failing command
// keeps the mapping, and a later reap runs it and deletes the mapping.
func TestRemovalSession_DestroyRunsTheCommandAfterTheDirectoryThenDeletesTheMapping(t *testing.T) {
	t.Setenv("HOME", canonicalTempDir(t))
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, inst, "")
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	onReapOrderConfig(t, root, ownerSID, log, flag)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})

	// First the command fails: the directory is gone, the mapping stays.
	_ = destroyAlpha(t, root)
	assertPath(t, inst, false)
	if !mappingExists(t, root, ownerSID) {
		t.Fatal("a failing on-reap command must keep the mapping")
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("the failing command logged %q", got)
	}

	// A later reap runs the command now that it can succeed, with the
	// directory already gone and the mapping still there, then drops it.
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	captureReapStderr(t)
	if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); got != "gone-then-command:"+inst+"\n" {
		t.Errorf("command log = %q, want the original path after the directory was gone", got)
	}
	if mappingExists(t, root, ownerSID) {
		t.Error("the mapping should be deleted after the command succeeded")
	}
}

// With the command passing from the start, destroy runs it once after the
// directory is gone and the mapping is deleted last.
func TestRemovalSession_ASuccessfulDestroyLeavesNoMapping(t *testing.T) {
	t.Setenv("HOME", canonicalTempDir(t))
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, inst, "")
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	onReapOrderConfig(t, root, ownerSID, log, flag)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	if err := destroyAlpha(t, root); err != nil {
		t.Fatalf("destroy = %v", err)
	}
	if got := readLog(t, log); got != "gone-then-command:"+inst+"\n" {
		t.Errorf("command log = %q, want one run with the original path", got)
	}
	if mappingExists(t, root, ownerSID) {
		t.Error("the mapping should be gone after a finished removal")
	}
}

// A removal that stops before the directory is gone leaves the mapping and
// runs no command; so does a kept instance.
func TestRemovalSession_AStopBeforeTheDirectoryIsGoneKeepsTheMappingAndRunsNothing(t *testing.T) {
	root, clone, _ := destroyWorktreeInstance(t)
	inst := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, inst, "")
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	onReapOrderConfig(t, root, ownerSID, log, flag)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	t.Cleanup(func() { unlockTree(inst) })
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		err := prev.RemoveWorktree(instance, workTree, adminDir)
		lockedDirIn(t, filepath.Join(clone, ".git"))
		return err
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	if err := destroyAlpha(t, root); err == nil {
		t.Fatal("destroy finished a clone it couldn't delete")
	}
	if !mappingExists(t, root, ownerSID) {
		t.Error("a stop before the directory is gone must keep the mapping")
	}
	if got := readLog(t, log); got != "" {
		t.Errorf("the command ran for an instance still on disk: %q", got)
	}

	// A kept instance (an unpushed commit) never loses its mapping either.
	unlockTree(inst)
}

// A running session keeps its mapping and the command doesn't run for it.
func TestRemovalSession_ARunningSessionKeepsItsMapping(t *testing.T) {
	t.Setenv("HOME", canonicalTempDir(t))
	root := destroyTestSetup(t, []string{"alpha"})
	inst := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, inst, "")
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	onReapOrderConfig(t, root, ownerSID, log, flag)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID, PID: 4242, Status: "idle"}}})
	_ = destroyAlpha(t, root)
	if !mappingExists(t, root, ownerSID) {
		t.Error("a running session must keep its mapping")
	}
	if got := readLog(t, log); got != "" {
		t.Errorf("the command ran for a running session: %q", got)
	}
}

// The same order on the reap pass: the directory first, the command with the
// original path next, the mapping last.
func TestRemovalSession_ReapRunsTheCommandAfterTheDirectory(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	onReapOrderConfig(t, f.root, passSessionID, log, flag)
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}})
	realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	if got := readLog(t, log); got != "gone-then-command:"+f.inst+"\n" {
		t.Errorf("command log = %q, want one run with the original path", got)
	}
	if mappingExists(t, f.root, passSessionID) {
		t.Error("the mapping should be gone after the command")
	}
}

// The same order on niwa cleanup.
func TestRemovalSession_CleanupRunsTheCommandAfterTheDirectory(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	log := filepath.Join(t.TempDir(), "runs.log")
	flag := filepath.Join(t.TempDir(), "ok")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	onReapOrderConfig(t, f.root, tgtAlpha.sessionID, log, flag)
	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup = %v", err)
	}
	if got := readLog(t, log); got != "gone-then-command:"+f.inst+"\n" {
		t.Errorf("command log = %q, want one run with the original path", got)
	}
	if mappingExists(t, f.root, tgtAlpha.sessionID) {
		t.Error("the mapping should be gone after the command")
	}
	assertPath(t, f.inst, false)
}

// A cleanup that stops while removing leaves the instance half-removed and
// names the failed step in its incomplete reason.
func TestRemovalCleanup_AStopNamesTheFailedStepAndIsListedHalfRemoved(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	wt := cleanupNiwaWorktree(t, f.inst, "app-1a2b")
	clone := filepath.Join(f.inst, "app")
	t.Cleanup(func() { unlockTree(f.inst) })
	prev := removalpass.WorktreeRemover
	removalpass.WorktreeRemover = removerFunc(func(instance, workTree, adminDir string) error {
		err := prev.RemoveWorktree(instance, workTree, adminDir)
		lockedDirIn(t, filepath.Join(clone, ".git"))
		return err
	})
	t.Cleanup(func() { removalpass.WorktreeRemover = prev })
	_ = wt
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupIncomplete)
	if !strings.Contains(doc.Detail, ", at app") {
		t.Errorf("the incomplete reason doesn't name the step: detail %q, records %+v", doc.Detail, doc.Records)
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleRemoving)
	if got := listedAs(t, f.root, tgtAlpha.instanceName); got != workspace.ListStateHalfRemoved {
		t.Errorf("listed as %q, want half-removed", got)
	}
	unlockTree(f.inst)
	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("the second cleanup = %v", err)
	}
	assertPath(t, f.inst, false)
}

// A reset refused while the session records can't be read doesn't offer
// --force: a forced reset reads them first and refuses for the same reason.
func TestResetRefused_NoForceLineWhileTheRecordsCantBeRead(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "ws+a")
	refusal := errors.New("nothing was reset")
	if got := resetRefused(context.Background(), root, inst, refusal).Error(); !strings.Contains(got, "--force") {
		t.Fatalf("with every record readable the refusal doesn't name --force: %s", got)
	}

	// A file where the folder of records goes can't be listed, for root either.
	if err := os.WriteFile(filepath.Join(root, ".niwa", "sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := forcedResetRecords(root, inst); err == nil {
		t.Fatal("a forced reset went on with the session records unread")
	}
	if got := resetRefused(context.Background(), root, inst, refusal).Error(); strings.Contains(got, "--force") {
		t.Errorf("the refusal offers a forced reset that would refuse too: %s", got)
	}
}

// Nor does one refused while a session record names an instance niwa can't
// place: endResetSessions refuses a forced reset for that too.
func TestResetRefused_NoForceLineWhileARecordCantBePlaced(t *testing.T) {
	root := t.TempDir()
	inst := filepath.Join(root, "ws+a")
	// Two links that name each other resolve to nothing.
	a, b := filepath.Join(root, "loop-a"), filepath.Join(root, "loop-b")
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: "11111111-2222-4333-8444-555555555555", InstancePath: filepath.Join(a, "ws+a"),
	}); err != nil {
		t.Fatal(err)
	}
	if got := resetRefused(context.Background(), root, inst, errors.New("nothing was reset")).Error(); strings.Contains(got, "--force") {
		t.Errorf("the refusal offers a forced reset that would refuse too: %s", got)
	}
}

// A refusal for the workspace's command names --force once. With a damaged record
// that may name the instance the refusal is for that record, and it offers no
// forced reset, which would refuse too.
func TestReset_HeldByTheCommandOffersForceOnlyWhereItWorks(t *testing.T) {
	root := resetPair(t)
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "held"), "one")
	installListingFake(t, &listingFake{})
	declareLoggingGate(t, root, "held")

	refuse := func(why string) string {
		t.Helper()
		err, stderr := runResetCheckNamed(t, "held")
		if err == nil || errors.Is(err, errResetSeam) {
			t.Fatalf("reset went ahead though the command holds the instance (%v)\n%s", err, stderr)
		}
		assertInstancesExist(t, root, "held")
		out := err.Error() + "\n" + stderr
		if !strings.Contains(out, why) {
			t.Errorf("the refusal doesn't say %q:\n%s", why, out)
		}
		return out
	}
	if out := refuse("kept by test"); strings.Count(out, "niwa reset --force held") != 1 || strings.Contains(out, "or use --force") {
		t.Errorf("the refusal doesn't name --force once:\n%s", out)
	}

	record := filepath.Join(workspace.SessionsDir(root), ownerSID+".json")
	if err := os.WriteFile(record, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The command isn't asked about an instance whose sessions niwa can't tell.
	out := refuse(ownerSID + ".json is damaged")
	if strings.Contains(out, "kept by test") {
		t.Errorf("the command was asked:\n%s", out)
	}
	if strings.Contains(out, "--force") {
		t.Errorf("the refusal offers a forced reset that would refuse too:\n%s", out)
	}
}
