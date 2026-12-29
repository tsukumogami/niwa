package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/stagedremove"
)

// removalFixture is an instance with a clone (a real .git directory and a
// tracked file), a plain file, a group directory and a file under .niwa/.
func removalFixture(t *testing.T) (root, dir string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root = destroySetupWorkspace(t)
	dir = destroySetupInstance(t, root, "alpha")
	for rel, body := range map[string]string{
		"app/.git/HEAD":       "ref: refs/heads/main\n",
		"app/README":          "hi\n",
		"notes.txt":           "notes\n",
		"group/one/README":    "one\n",
		".niwa/extra/keep.md": "x\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { unlockAll(dir) })
	return root, dir
}

// unlockAll gives every directory under dir its mode back so the test's
// temp directory can be removed.
func unlockAll(dir string) {
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}

// failAt makes a directory a delete can't empty: a subdirectory with a file
// in it, then the subdirectory's mode taken away.
func failAt(t *testing.T, parent string) string {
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
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	return sub
}

// The marker is flipped to removing before the first deletion, by a caller
// that doesn't use the cli helper (a workspace destroy, reset): a failure at
// the first delete leaves it reading removing.
func TestDestroyInstance_FlipsToRemovingBeforeItsFirstDeletion(t *testing.T) {
	root, dir := removalFixture(t)
	failAt(t, filepath.Join(dir, "app"))
	var started *RemovalStartedError
	err := DestroyInstance(root, dir)
	if !errors.As(err, &started) {
		t.Fatalf("DestroyInstance = %v, want a RemovalStartedError", err)
	}
	st, lerr := LoadState(dir)
	if lerr != nil {
		t.Fatalf("the marker should be in place: %v", lerr)
	}
	if st.EffectiveLifecycle() != LifecycleRemoving {
		t.Errorf("lifecycle = %q, want removing", st.EffectiveLifecycle())
	}
	if state, ok := listedState(t, root, "alpha"); !ok || state != ListStateHalfRemoved {
		t.Errorf("listed as %q (%v), want half-removed", state, ok)
	}
}

// A failure at each step names the step and leaves a half-removed leftover
// that a second removal finishes.
func TestRemoveInOrder_AFailureAtEachStepLeavesAHalfRemovedLeftoverThatFinishes(t *testing.T) {
	cases := []struct {
		name     string
		inject   func(t *testing.T, dir string)
		step     string
		leftover string // "marker" or "empty-niwa"
	}{
		{"a clone", func(t *testing.T, dir string) { failAt(t, filepath.Join(dir, "app")) }, "app", "marker"},
		{"a group entry", func(t *testing.T, dir string) { failAt(t, filepath.Join(dir, "group", "one")) }, "group/one", "marker"},
		{"the contents of .niwa", func(t *testing.T, dir string) { failAt(t, filepath.Join(dir, ".niwa", "extra")) }, ".niwa/extra", "marker"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, dir := removalFixture(t)
			tc.inject(t, dir)
			err := DestroyInstance(root, dir)
			var started *RemovalStartedError
			if !errors.As(err, &started) {
				t.Fatalf("DestroyInstance = %v, want a RemovalStartedError", err)
			}
			if !strings.Contains(started.Step, tc.step) {
				t.Errorf("step = %q, want it to name %q", started.Step, tc.step)
			}
			if _, err := os.Stat(filepath.Join(dir, StateDir, StateFile)); err != nil {
				t.Errorf("the marker must still be there: %v", err)
			}
			if state, ok := listedState(t, root, "alpha"); !ok || state != ListStateHalfRemoved {
				t.Errorf("listed as %q (%v), want half-removed", state, ok)
			}
			// Unlock, then a second removal finishes the directory.
			_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
				if err == nil && info.IsDir() {
					_ = os.Chmod(p, 0o755)
				}
				return nil
			})
			// What the first run staged goes before the second removal, as the
			// retry prelude does in the cli.
			if err := stagedremove.RemoveStagingDir(dir); err != nil {
				t.Fatalf("sweeping the staging directory: %v", err)
			}
			if err := DestroyInstance(root, dir); err != nil {
				t.Fatalf("the second removal: %v", err)
			}
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the directory should be gone: %v", err)
			}
		})
	}
}

// A clone is renamed whole into staging before any of it is deleted: stopped
// in the middle of its delete, it is in staging, and its place holds nothing.
func TestRemoveInOrder_ACloneStoppedMidDeleteIsOnlyInStaging(t *testing.T) {
	root, dir := removalFixture(t)
	failAt(t, filepath.Join(dir, "app", ".git"))
	if err := DestroyInstance(root, dir); err == nil {
		t.Fatal("want the removal to stop")
	}
	if _, err := os.Lstat(filepath.Join(dir, "app")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the clone's own place must not hold a half-deleted clone: %v", err)
	}
	if !stagedremove.HasStaging(dir) {
		t.Error("the staged clone should be in .niwa/removing/")
	}
}

// A directory holding nothing but an empty .niwa/ lists as half-removed, is
// resolved by its directory name, and a destroy of it finishes it. A fully
// empty directory is not listed, not resolved and not removed; one whose lock
// is held is not touched.
func TestLeftover_ListedResolvedFinishedAndTheEmptyOneLeftAlone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := destroySetupWorkspace(t)
	left := filepath.Join(root, "leftover")
	empty := filepath.Join(root, "emptydir")
	held := filepath.Join(root, "heldone")
	for _, d := range []string{filepath.Join(left, StateDir), empty, filepath.Join(held, StateDir)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home, _ := os.UserHomeDir()
	release, err := TryFileLock(InstanceLockPath(home, held), "a create")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if state, ok := listedState(t, root, "leftover"); !ok || state != ListStateHalfRemoved {
		t.Errorf("leftover listed as %q (%v), want half-removed", state, ok)
	}
	if _, ok := listedState(t, root, "emptydir"); ok {
		t.Error("a fully empty directory must not be listed")
	}
	if _, ok := listedState(t, root, "heldone"); ok {
		t.Error("a directory whose lock is held must not be listed")
	}
	got, err := ResolveInstanceTarget(root, "leftover")
	if err != nil || got != left {
		t.Fatalf("resolving the leftover by its directory name = %q, %v", got, err)
	}
	for _, name := range []string{"emptydir", "heldone"} {
		if _, err := ResolveInstanceTarget(root, name); err == nil {
			t.Errorf("%s must not resolve", name)
		}
	}
	if err := DestroyInstance(root, left); err != nil {
		t.Fatalf("finishing the leftover: %v", err)
	}
	for dir, want := range map[string]bool{left: false, empty: true, held: true} {
		_, err := os.Lstat(dir)
		if (err == nil) != want {
			t.Errorf("%s present = %v, want %v", filepath.Base(dir), err == nil, want)
		}
	}
}

// A failure at the empty .niwa/'s own removal leaves the empty-.niwa/
// leftover, listed as half-removed. A failure at the directory's removal
// leaves a fully empty directory, which is neither listed nor removed.
func TestRemoveInOrder_FailuresAtTheLastTwoSteps(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a directory's mode doesn't stop root deleting in it")
	}
	t.Run("the empty .niwa", func(t *testing.T) {
		root, dir := removalFixture(t)
		if err := os.RemoveAll(filepath.Join(dir, "app")); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(dir, "group"))
		_ = os.RemoveAll(filepath.Join(dir, "notes.txt"))
		_ = os.RemoveAll(filepath.Join(dir, StateDir, "extra"))
		// instance.json goes, then the directory can't give up .niwa/.
		if err := os.Remove(filepath.Join(dir, StateDir, StateFile)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		plan, err := PrepareDestroy(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		var started *RemovalStartedError
		if err := plan.Remove(dir); !errors.As(err, &started) {
			t.Fatalf("Remove = %v, want a RemovalStartedError", err)
		}
		if state, ok := listedState(t, root, "alpha"); !ok || state != ListStateHalfRemoved {
			t.Errorf("listed as %q (%v), want half-removed", state, ok)
		}
	})
	t.Run("the directory", func(t *testing.T) {
		root := destroySetupWorkspace(t)
		t.Setenv("HOME", t.TempDir())
		dir := filepath.Join(root, "alpha")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, ok := listedState(t, root, "alpha"); ok {
			t.Error("a fully empty directory must not be listed")
		}
		if _, err := ResolveInstanceTarget(root, "alpha"); err == nil {
			t.Error("a fully empty directory must not resolve")
		}
		if _, err := os.Lstat(dir); err != nil {
			t.Errorf("the empty directory must not be removed: %v", err)
		}
	})
}

// Whatever arrives in a half-removed directory right before its removal stays:
// the removal takes only empty directories.
func TestRemoveLeftover_KeepsWhatArrived(t *testing.T) {
	for name, arrive := range map[string]func(dir string) (string, error){
		"beside .niwa/": func(dir string) (string, error) {
			p := filepath.Join(dir, "notes.txt")
			return p, os.WriteFile(p, []byte("notes"), 0o644)
		},
		"in .niwa/": func(dir string) (string, error) {
			p := filepath.Join(dir, StateDir, "extra")
			return p, os.WriteFile(p, []byte("x"), 0o644)
		},
		"a link in the place of .niwa/": func(dir string) (string, error) {
			p := filepath.Join(dir, StateDir)
			if err := os.Remove(p); err != nil {
				return p, err
			}
			return p, os.Symlink(dir, p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "half")
			if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			arrived, err := arrive(dir)
			if err != nil {
				t.Fatal(err)
			}
			var started *RemovalStartedError
			if err := removeLeftover(dir); !errors.As(err, &started) {
				t.Errorf("removeLeftover = %v, want a RemovalStartedError", err)
			}
			if _, err := os.Lstat(arrived); err != nil {
				t.Errorf("what arrived is gone: %v", err)
			}
		})
	}
}

// A plan removes a half-removed directory with removeLeftover: what arrives once
// Remove has looked at the directory stays.
func TestDestroyPlan_KeepsWhatArrivesInALeftover(t *testing.T) {
	for name, arrived := range map[string]string{
		"beside .niwa/": "notes.txt",
		"in .niwa/":     filepath.Join(StateDir, "extra"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := mountTestWorkspace(t)
			dir := filepath.Join(root, "half")
			if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
				t.Fatal(err)
			}
			plan, err := PrepareDestroy(root, dir)
			if err != nil {
				t.Fatal(err)
			}
			// Remove lists the mounts after its last look and before it deletes.
			useMounts(t, func() ([]string, error) {
				return []string{"/"}, os.WriteFile(filepath.Join(dir, arrived), []byte("notes"), 0o644)
			})
			var started *RemovalStartedError
			if err := plan.Remove(dir); !errors.As(err, &started) {
				t.Errorf("Remove = %v, want a RemovalStartedError", err)
			}
			assertStillThere(t, filepath.Join(dir, arrived))
		})
	}
}

// A symlink at .niwa/ or at instance.json is never followed: the directory is
// not a valid instance, and what the link points at is untouched. A link
// elsewhere in the instance is removed as a link.
func TestRemoveInOrder_NeverFollowsALinkAtTheMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := destroySetupWorkspace(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "precious"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Run("niwa dir", func(t *testing.T) {
		dir := filepath.Join(root, "linked")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, StateDir)); err != nil {
			t.Fatal(err)
		}
		if err := ValidateInstanceDir(dir); err == nil {
			t.Error("a symlinked .niwa must not validate")
		}
		if _, err := os.Stat(filepath.Join(target, "precious")); err != nil {
			t.Errorf("the link's target was touched: %v", err)
		}
	})
	t.Run("instance.json", func(t *testing.T) {
		dir := filepath.Join(root, "linked2")
		if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(target, "precious"), filepath.Join(dir, StateDir, StateFile)); err != nil {
			t.Fatal(err)
		}
		if err := ValidateInstanceDir(dir); err == nil {
			t.Error("a symlinked instance.json must not validate")
		}
	})
	t.Run("elsewhere", func(t *testing.T) {
		r, dir := removalFixture(t)
		if err := os.Symlink(target, filepath.Join(dir, "outside")); err != nil {
			t.Fatal(err)
		}
		if err := DestroyInstance(r, dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(target, "precious")); err != nil {
			t.Errorf("the link was followed: %v", err)
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory should be gone: %v", err)
		}
	})
}

// SaveState sweeps the stale temp files of killed marker writes before it
// writes; a fresh temp file of a write under way is not swept.
func TestSaveState_LockedSweepRemovesEveryTemp(t *testing.T) {
	root := destroySetupWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	dir := destroySetupInstance(t, root, "alpha")
	stale := filepath.Join(dir, StateDir, stateTempPrefix+"111")
	fresh := filepath.Join(dir, StateDir, stateTempPrefix+"222")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stale temp file survived a save: %v", err)
	}
	if _, err := os.Lstat(fresh); err != nil {
		t.Errorf("a fresh temp file must not be swept: %v", err)
	}
	SweepStateTempsLocked(dir)
	if _, err := os.Lstat(fresh); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the locked sweep removes every temp file: %v", err)
	}
}

// MarkRemoving returns the earlier lifecycle and RestoreLifecycle puts it
// back, and neither changes an instance's other fields.
func TestMarkRemoving_AndRestore(t *testing.T) {
	root := destroySetupWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	dir := destroySetupInstance(t, root, "alpha")
	prev, err := MarkRemoving(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := LoadState(dir)
	if st.EffectiveLifecycle() != LifecycleRemoving {
		t.Fatalf("lifecycle = %q after the flip", st.EffectiveLifecycle())
	}
	if err := RestoreLifecycle(dir, prev); err != nil {
		t.Fatal(err)
	}
	st, _ = LoadState(dir)
	if st.EffectiveLifecycle() != LifecycleReady || st.InstanceName != "alpha" {
		t.Errorf("after the restore: lifecycle %q, name %q", st.EffectiveLifecycle(), st.InstanceName)
	}
}
