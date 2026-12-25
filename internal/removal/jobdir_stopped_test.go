package removal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/mounts"
)

// stopAtNewFile runs a removal of f's job directory during which plant puts
// something new in the clone, once its repository is taken apart.
func (f jobClone) stopAtNewFile(t *testing.T, plant func()) error {
	t.Helper()
	unmarked, planted := false, false
	restore := SetBeforeOpenHook(func(p string) {
		if _, err := os.Lstat(filepath.Join(f.clone, ".git")); err != nil {
			unmarked = true
		}
		if unmarked && !planted && p == f.clone {
			planted = true
			plant()
		}
	})
	defer restore()
	began, err := f.removeJobDir(context.Background(), f.judge(t))
	if !planted || !began || !WalkChanged(err) {
		t.Fatalf("planted %v, began %v, %v; want a removal stopped by something new", planted, began, err)
	}
	return err
}

func (f jobClone) note() string { return filepath.Join(f.jobDir, stoppedName) }

func (f jobClone) assertHeld(t *testing.T, when string) {
	t.Helper()
	began, err := f.removeJobDir(context.Background(), f.judge(t))
	if began || err == nil || !strings.Contains(err.Error(), "an earlier removal stopped") {
		t.Fatalf("%s: began %v, %v; want it held for the earlier stop", when, began, err)
	}
	assertThere(t, filepath.Join(f.clone, "late"))
}

// Only a state.json written after the stop, which means the session was taken
// up again, ends the hold. Anything that leaves the order open doesn't.
func TestRemoveJobDirHoldsWhatAnEarlierRemovalStoppedAt(t *testing.T) {
	f := newJobClone(t)
	late := filepath.Join(f.clone, "late")
	state := filepath.Join(f.jobDir, "state.json")
	// The state.json that turns up during the removal is older than its stop.
	_ = f.stopAtNewFile(t, func() {
		writeFile(t, late, "late\n")
		if err := os.Remove(state); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		writeFile(t, state, "{}")
	})
	if text, err := os.ReadFile(f.note()); err != nil || !strings.Contains(string(text), `"tmp/app/late"`) {
		t.Errorf("the note says %q, %v; want the place it stopped at", text, err)
	}
	f.assertHeld(t, "a state.json that turned up during the removal")

	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, p := range []string{f.note(), state} {
		writeFile(t, p, "{}")
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	f.assertHeld(t, "equal times")

	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	f.assertHeld(t, "no state.json")

	writeFile(t, state, "{}")
	if _, err := f.removeJobDir(context.Background(), f.judge(t)); err != nil {
		t.Fatalf("a state.json newer than the note: %v; want the directory judged as any other", err)
	}
	assertJobDirGone(t, f.jobDir)
}

func TestStoppedHereCountsATimeItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a directory's mode doesn't stop root reading it")
	}
	dir := filepath.Join(t.TempDir(), "job")
	writeFile(t, filepath.Join(dir, "state.json"), "{}")
	if stoppedHere(dir) {
		t.Fatal("a directory with no note counts as stopped")
	}
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if !stoppedHere(dir) {
		t.Error("a note that can't be looked for doesn't count")
	}
}

// Without its note the next run can't tell the new file from scratch, so the
// message has to say so.
func TestRemoveJobDirSaysWhenItCantNoteItsStop(t *testing.T) {
	f := newJobClone(t)
	err := f.stopAtNewFile(t, func() {
		writeFile(t, filepath.Join(f.clone, "late"), "late\n")
		// A directory of the note's name can't be replaced by it.
		writeFile(t, filepath.Join(f.note(), "x"), "x")
	})
	if !strings.Contains(err.Error(), "the next run may not know about it") {
		t.Errorf("the stop doesn't say that it left no note: %v", err)
	}
	assertThere(t, filepath.Join(f.clone, "late"))
}

// A removal that runs out of time may not have reached the new file yet, and the
// next run would take it for scratch all the same.
func TestRemoveJobDirNotesANewFileItRanOutOfTimeFor(t *testing.T) {
	f := newJobClone(t)
	late := filepath.Join(f.jobDir, "tmp", "late")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	restore := SetBeforeOpenHook(func(p string) {
		if _, err := os.Lstat(filepath.Join(f.clone, ".git")); err != nil && p == f.clone && ctx.Err() == nil {
			writeFile(t, late, "late\n")
			cancel()
		}
	})
	began, err := f.removeJobDir(ctx, f.judge(t))
	restore()
	if !began || !errors.Is(err, context.Canceled) || !WalkChanged(err) || !strings.Contains(err.Error(), "tmp/late") {
		t.Fatalf("began %v, %v; want a removal that ran out of time and names the new file", began, err)
	}
	began, err = f.removeJobDir(context.Background(), f.judge(t))
	if began || err == nil || !strings.Contains(err.Error(), "an earlier removal stopped") {
		t.Fatalf("the second run: began %v, %v; want it held for the earlier stop", began, err)
	}
	assertThere(t, late)
}

// A folder that disappears leaves nothing new behind, so the next run finishes.
func TestRemoveJobDirLeavesNoNoteForAFolderThatWentAway(t *testing.T) {
	f := newJobClone(t)
	_ = f.stopAtNewFile(t, func() {
		if err := os.RemoveAll(f.clone); err != nil {
			t.Error(err)
		}
	})
	assertGone(t, f.note())
	if _, err := f.removeJobDir(context.Background(), f.judge(t)); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	assertJobDirGone(t, f.jobDir)
}

// A worktree and a build tree are kept too when the mounts can't be read.
func TestWalksKeepATreeWhenMountsCantBeRead(t *testing.T) {
	f := newWorktreeFixture(t)
	built := filepath.Join(f.clone, "target", "app.o")
	writeFile(t, built, "object")
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return nil, errors.New("no such list") }))
	for name, err := range map[string]error{
		"worktree":   RemoveWorktree(f.instance, f.wt, f.admin),
		"build tree": TrimTree(f.instance, "app/target/"),
	} {
		if err == nil || VetClass(err) != KeepCouldNotCheck || !strings.Contains(err.Error(), "no such list") {
			t.Errorf("%s: %v; want a keep that couldn't check", name, err)
		}
	}
	f.assertKept(t)
	assertThere(t, built)
}

// A worktree an earlier removal began is finished by another walk, with its
// tree or with only its admin directory left.
func TestFinishMarkedWorktreesStopsAtAMount(t *testing.T) {
	for _, treeGone := range []bool{false, true} {
		f := newWorktreeFixture(t)
		f.plantMark(t, markBegun)
		point := filepath.Join(f.wt, "deep")
		if treeGone {
			if err := os.RemoveAll(f.wt); err != nil {
				t.Fatal(err)
			}
			point = filepath.Join(f.admin, "logs")
		}
		writeFile(t, filepath.Join(point, "theirs"), "theirs\n")
		useMountInfo(t, rootMount+mountLine(point))
		if _, err := FinishMarkedWorktrees(f.instance); err == nil || !strings.Contains(err.Error(), "unmount "+point+" first") {
			t.Errorf("tree gone %v: %v; want a stop at %s", treeGone, err, point)
		}
		assertThere(t, filepath.Join(point, "theirs"), filepath.Join(f.admin, WorktreeMarkName))
	}
}
