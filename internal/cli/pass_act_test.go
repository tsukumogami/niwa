package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// realRemoval replaces the fixture's destroy stand-in with the pass's real
// removal of the instance in place, recording the instance each removal was for.
func realRemoval(t *testing.T) *[]string {
	t.Helper()
	var removed []string
	prev := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
		removed = append(removed, p.Dir())
		return p.Remove(at)
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prev })
	return &removed
}

// mappingBytes reads a session mapping file as written.
func mappingBytes(t *testing.T, root, sid string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, ".niwa", "sessions", sid+".json"))
	if err != nil {
		t.Fatalf("reading the mapping for %s: %v", sid, err)
	}
	return b
}

// assertMarkerReads fails unless the instance's marker reads lifecycle.
func assertMarkerReads(t *testing.T, dir, lifecycle string) {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Fatalf("reading the marker: %v", err)
	}
	if got := st.EffectiveLifecycle(); got != lifecycle {
		t.Fatalf("the marker reads %q; want %q", got, lifecycle)
	}
}

// atFlip runs fn right before the pass's flip to removing.
func atFlip(t *testing.T, fn func()) {
	t.Helper()
	prev := removalpass.AtFlipFunc
	removalpass.AtFlipFunc = func(string) { fn() }
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
}

func assertNoTombstone(t *testing.T, root string) {
	t.Helper()
	tombs, err := workspace.ListTombstones(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(tombs) != 0 {
		t.Fatalf("tombstones left: %v", tombs)
	}
}

// keptAtActing runs one acting pass and checks the unit was kept with a
// line holding want, nothing was removed, no tombstone is left, and the
// mapping is byte for byte what it was.
func keptAtActing(t *testing.T, f passFixture, want string) {
	t.Helper()
	before := mappingBytes(t, f.root, passSessionID)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*removed) != 0 {
		t.Fatalf("reaped %d, removed %v; want the unit kept\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, want) {
		t.Fatalf("kept %+v; want one unit kept with %q\nstderr:\n%s", res.Kept, want, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: ") || !strings.Contains(f.stderr.String(), want) {
		t.Fatalf("no kept line holding %q:\n%s", want, f.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance isn't at its own path: %v", err)
	}
	assertNoTombstone(t, f.root)
	assertMarkerReads(t, f.inst, workspace.LifecycleReady)
	if after := mappingBytes(t, f.root, passSessionID); !bytes.Equal(after, before) {
		t.Fatalf("the mapping changed:\n%s\n->\n%s", before, after)
	}
}

// A file written between the rule and the re-read (here by the gate) keeps
// the unit at the re-read, with the path named and nothing renamed.
func TestPassAct_ReReadKeepsAFileWrittenAfterTheRule(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	late := filepath.Join(f.clone, "late.txt")
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf(`command = "echo late > '%s'"`, late))
	keptAtActing(t, f, "changed during the pass: tools/app/late.txt")
	// A file found during the pass is an item found: the keep is held.
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: held: changed during the pass") {
		t.Errorf("the keep isn't answered held:\n%s", f.stderr.String())
	}
	if _, err := os.Stat(late); err != nil {
		t.Fatalf("the late file is gone: %v", err)
	}
}

// A file written after the re-read (here right before the flip) is found by
// the check after the flip: the marker goes back to ready, the unit is kept
// with the path named, and the file is still under the instance.
func TestPassAct_PostFlipCheckRestoresTheMarkerOnAFileWrittenAfterTheReRead(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	atFlip(t, func() {
		if err := os.WriteFile(filepath.Join(f.clone, "late.txt"), []byte("late\n"), 0o644); err != nil {
			t.Error(err)
		}
	})
	keptAtActing(t, f, "changed during the pass: tools/app/late.txt")
	if _, err := os.Stat(filepath.Join(f.clone, "late.txt")); err != nil {
		t.Fatalf("the late file isn't under the instance: %v", err)
	}
}

// A commit made after the re-read leaves git status clean; the ref snapshot
// after the flip finds it and names the ref.
func TestPassAct_PostFlipCheckNamesARefMovedAfterTheReRead(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	atFlip(t, func() { passGit(t, f.clone, "commit", "-q", "--allow-empty", "-m", "late") })
	keptAtActing(t, f, "changed during the pass: ref refs/heads/main in tools/app")
}

// A linked worktree inside the instance is read in place by the check after
// the flip and, once every check has passed, removed in place before the
// instance's own removal, with no git call removing it.
func TestPassAct_LinkedWorktreeIsRemovedInPlaceAfterTheCheck(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "worktree", "add", "-q", filepath.Join(f.inst, "wt"), "-b", "wt-branch", "main")
	passGit(t, f.clone, "push", "-q", "origin", "wt-branch")
	log := gitCallLog(t)
	var goneAtFlip, atRemoval []string
	atFlip(t, func() {
		for _, p := range []string{filepath.Join(f.inst, "wt"), filepath.Join(f.clone, ".git", "worktrees", "wt")} {
			if !exists(p) {
				goneAtFlip = append(goneAtFlip, p)
			}
		}
	})
	var removed []string
	prevRemove := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
		if at != f.inst {
			t.Errorf("the removal was at %s; want the instance's own path %s", at, f.inst)
		}
		for _, rel := range []string{"wt", filepath.Join("tools", "app", ".git", "worktrees", "wt")} {
			if exists(filepath.Join(at, rel)) {
				atRemoval = append(atRemoval, rel)
			}
		}
		assertMarkerReads(t, at, workspace.LifecycleRemoving)
		removed = append(removed, p.Dir())
		return p.Remove(at)
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prevRemove })
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(removed) != 1 || removed[0] != f.inst {
		t.Fatalf("reaped %d, removed %v; want the unit reaped\nstderr:\n%s", res.Reaped, removed, f.stderr.String())
	}
	if len(goneAtFlip) != 0 {
		t.Fatalf("gone before the flip: %v; want the worktree removed after every check", goneAtFlip)
	}
	if len(atRemoval) != 0 {
		t.Fatalf("still there when the instance was removed: %v; want the worktree removed first", atRemoval)
	}
	assertNoWorktreeRemoval(t, log, false)
	assertNoTombstone(t, f.root)
	if exists(f.inst) {
		t.Fatalf("the instance is still there")
	}
}

// A clean unit: the instance is removed in place, then the on-reap command runs,
// once the instance is gone, and the mapping is deleted after it.
func TestPassAct_CleanUnitRunsOnReapAfterTheRemovalAndSettlesAfter(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	log := filepath.Join(t.TempDir(), "on-reap.log")
	appendOnReapConfig(t, f.root, fmt.Sprintf(`command = "test ! -e \"$NIWA_INSTANCE_PATH\" && echo absent >> '%s'"`, log))
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 || (*removed)[0] != f.inst {
		t.Fatalf("reaped %d, removed %v; want the instance removed\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if b, err := os.ReadFile(log); err != nil || string(b) != "absent\n" {
		t.Fatalf("on-reap log = %q (%v); want the command run once after the instance was gone", b, err)
	}
	if exists(f.inst) {
		t.Fatal("the instance is still there")
	}
	assertNoTombstone(t, f.root)
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err == nil {
		t.Fatal("the mapping is still there after a successful on-reap run")
	}
}

// A failed on-reap run isn't a refusal: the unit is removed and the mapping
// is rewritten with its failure count raised.
func TestPassAct_FailedOnReapStillRemovesAndCountsTheFailure(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	appendOnReapConfig(t, f.root, `command = "exit 3"`)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the instance removed\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "niwa: warning: on-reap for session "+passSessionID+": exited with status 3") {
		t.Fatalf("no on-reap warning:\n%s", f.stderr.String())
	}
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil || m.OnReapFailures != 1 {
		t.Fatalf("mapping %+v (%v); want it kept with one failure counted", m, err)
	}
}

// The reap no longer takes the tombstone lock: one held by another holder,
// exclusively or shared, doesn't keep the unit, since nothing is renamed.
func TestPassAct_ATombstoneLockHeldElsewhereDoesNotKeepTheUnit(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "exclusive"
		if shared {
			name = "shared"
		}
		t.Run(name, func(t *testing.T) {
			f := newPassFixture(t)
			home := lockTestHome(t)
			path := workspace.TombstoneLockPath(home, f.root)
			var release func()
			var err error
			if shared {
				release, err = workspace.TryFileLockShared(path)
			} else {
				release, err = workspace.TryFileLock(path, lockTestHolder)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
			removed := realRemoval(t)
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if res.Reaped != 1 || len(*removed) != 1 {
				t.Fatalf("reaped %d; want the unit removed\nstderr:\n%s", res.Reaped, f.stderr.String())
			}
		})
	}
}

// A symlink planted at a lock path makes that lock fail, keeps the unit and
// leaves the link's target unchanged, at the instance lock.
func TestPassAct_SymlinkedLockFilesKeepTheUnit(t *testing.T) {
	plant := func(t *testing.T, lockPath string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Dir(lockPath), 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, lockPath); err != nil {
			t.Fatal(err)
		}
		return target
	}
	check := func(t *testing.T, target string) {
		t.Helper()
		if b, err := os.ReadFile(target); err != nil || string(b) != "keep" {
			t.Fatalf("the link's target = %q (%v); want it unchanged", b, err)
		}
	}
	t.Run("instance lock", func(t *testing.T) {
		f := newPassFixture(t)
		home := lockTestHome(t)
		target := plant(t, workspace.InstanceLockPath(home, f.inst))
		removed := realRemoval(t)
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reaped != 0 || len(*removed) != 0 || !exists(f.inst) {
			t.Fatalf("reaped %d; want the unit kept on its lock\nstderr:\n%s", res.Reaped, f.stderr.String())
		}
		if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: could not check: could not take its instance lock") {
			t.Fatalf("no kept line for the lock:\n%s", f.stderr.String())
		}
		check(t, target)
	})
}

// A tombstone an interrupted pass left, with no holder of the tombstone
// lock, is renamed back and judged as usual; one the lock's shared holder
// owns is left alone; one whose name is taken is kept and listed; a
// symlink at a tombstone's name is skipped and its target untouched.
func TestPassAct_Recovery(t *testing.T) {
	t.Run("renamed back and judged", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		f.commitUnpushed(t, "left-behind")
		tomb, err := workspace.TombstoneInstance(f.root, filepath.Base(f.inst))
		if err != nil {
			t.Fatal(err)
		}
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if exists(tomb) || !exists(f.inst) {
			t.Fatalf("tombstone %v, instance %v; want it renamed back", exists(tomb), exists(f.inst))
		}
		if len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Check.Evidence, "branch left-behind") {
			t.Fatalf("kept %+v; want the renamed-back unit judged and kept on its branch", res.Kept)
		}
	})
	t.Run("a live pass holds it", func(t *testing.T) {
		f := newPassFixture(t)
		home := lockTestHome(t)
		tomb, err := workspace.TombstoneInstance(f.root, filepath.Base(f.inst))
		if err != nil {
			t.Fatal(err)
		}
		release, err := workspace.TryFileLockShared(workspace.TombstoneLockPath(home, f.root))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if !exists(tomb) || exists(f.inst) || res.Reaped != 0 || len(*f.destroyed) != 0 {
			t.Fatalf("tombstone %v, instance %v, reaped %d; want the tombstone left alone", exists(tomb), exists(f.inst), res.Reaped)
		}
	})
	t.Run("its name is taken", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		tomb, err := workspace.TombstoneInstance(f.root, filepath.Base(f.inst))
		if err != nil {
			t.Fatal(err)
		}
		makeReapInstance(t, f.root, filepath.Base(f.inst))
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if !exists(tomb) {
			t.Fatal("the tombstone was moved or removed")
		}
		found := false
		for _, k := range res.Kept {
			if k.Name == filepath.Base(tomb) && strings.Contains(k.Reason, "name is taken") {
				found = true
			}
		}
		if !found || !strings.Contains(f.stderr.String(), "niwa: kept "+filepath.Base(tomb)+": ") {
			t.Fatalf("kept %+v; want the tombstone listed\nstderr:\n%s", res.Kept, f.stderr.String())
		}
	})
	t.Run("a symlink at a tombstone's name", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		target := makeReapInstance(t, t.TempDir(), "elsewhere")
		link := filepath.Join(f.root, workspace.TombstoneName("elsewhere", "0011aabb"))
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("the link moved: %v", err)
		}
		if exists(filepath.Join(f.root, "elsewhere")) {
			t.Fatal("the link was renamed back to an instance name")
		}
		if _, err := os.Stat(filepath.Join(target, ".niwa", "instance.json")); err != nil {
			t.Fatalf("the link's target was touched: %v", err)
		}
		found := false
		for _, k := range res.Kept {
			if strings.Contains(k.Reason, "symlink") {
				found = true
			}
		}
		if !found {
			t.Fatalf("kept %+v; want the symlinked tombstone listed", res.Kept)
		}
	})
	t.Run("the verdict-only mode leaves it", func(t *testing.T) {
		f := newPassFixture(t)
		lockTestHome(t)
		tomb, err := workspace.TombstoneInstance(f.root, filepath.Base(f.inst))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if !exists(tomb) || exists(f.inst) {
			t.Fatal("the verdict-only mode moved the tombstone")
		}
	})
}

// backstopUnit makes an unmapped dispatch-named instance under the fixture's
// root, aged past the backstop's TTL by its pending marker, holding a clone
// of the fixture's remote on main.
func backstopUnit(t *testing.T, f passFixture, name string) (inst, clone string) {
	t.Helper()
	inst = makeReapInstance(t, f.root, name)
	clone = filepath.Join(inst, "tools", "app")
	remote := strings.TrimPrefix(passConfigURL(t, f), "file://")
	passGit(t, f.root, "clone", "-q", "file://"+remote, clone)
	passGit(t, clone, "checkout", "-q", "-B", "main", "origin/main")
	writeDispatchMarkerAt(t, inst, time.Now().Add(-2*removalpass.DispatchBackstopTTL))
	return inst, clone
}

// passConfigURL reads the clone URL of the fixture's repository.
func passConfigURL(t *testing.T, f passFixture) string {
	t.Helper()
	cfg, err := sessionlist.LoadWorkspaceConfig(f.root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Repos["app"].URL
}

// The backstop's candidates go through the rule: one holding an unpushed
// commit is kept with its first keeping check, one carrying the retain
// marker is kept by the hold check with the recorded reason, and a clean
// one is removed through the tombstone.
func TestPassAct_BackstopGoesThroughTheRule(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	unpushed, unpushedClone := backstopUnit(t, f, "test-ws+-0000bb01")
	passGit(t, unpushedClone, "checkout", "-q", "-b", "never-pushed")
	passGit(t, unpushedClone, "commit", "-q", "--allow-empty", "-m", "work")
	held, _ := backstopUnit(t, f, "test-ws+-0000bb02")
	const reason = "a codex turn finished here but no session record was found"
	if err := writeDispatchRetainMarker(held, reason); err != nil {
		t.Fatal(err)
	}
	clean, _ := backstopUnit(t, f, "test-ws+-0000bb03")
	removed := realRemoval(t)

	n, err := reapBackstop(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out := f.stderr.String()
	if n != 1 || len(*removed) != 1 || (*removed)[0] != clean || exists(clean) {
		t.Fatalf("reaped %d, removed %v; want only the clean candidate removed\nstderr:\n%s", n, *removed, out)
	}
	if !exists(unpushed) || !strings.Contains(out, "niwa: kept test-ws+-0000bb01: held: repository check: ") || !strings.Contains(out, "branch never-pushed") {
		t.Fatalf("want the unpushed candidate kept with its repository check:\n%s", out)
	}
	if !exists(held) || !strings.Contains(out, "niwa: kept test-ws+-0000bb02: held: hold check: held by .niwa/dispatch-retain: "+reason) {
		t.Fatalf("want the retained candidate kept by the hold check with its reason:\n%s", out)
	}
	assertNoTombstone(t, f.root)
}

// The backstop's age read goes through the shared reader: a pending marker
// that is a link isn't followed, and the age falls back to the directory's
// own mtime. An instance whose directory is a link is never a candidate.
func TestPassAct_BackstopAgeRead(t *testing.T) {
	f := newPassFixture(t)
	now := time.Now()

	young := makeReapInstance(t, f.root, "test-ws+-0000cc01")
	oldMarker := filepath.Join(t.TempDir(), "old-marker")
	if err := os.WriteFile(oldMarker, []byte(now.Add(-2*removalpass.DispatchBackstopTTL).UTC().Format(time.RFC3339)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldMarker, filepath.Join(young, dispatchPendingMarker)); err != nil {
		t.Fatal(err)
	}
	// The directory is young, so only a followed link could make it old.
	touchInstanceMtime(t, young, now)
	if ts, ok := removalpass.DispatchInstanceAge(young); !ok || now.Sub(ts) >= removalpass.DispatchBackstopTTL {
		t.Fatalf("age %v, %v; want the directory's own young mtime", ts, ok)
	}

	elsewhere := makeReapInstance(t, t.TempDir(), "test-ws+-0000cc02")
	writeDispatchMarkerAt(t, elsewhere, now.Add(-2*removalpass.DispatchBackstopTTL))
	link := filepath.Join(f.root, "test-ws+-0000cc03")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := removalpass.DispatchInstanceAge(link); ok {
		t.Fatal("an instance whose directory is a link has an age")
	}
	targets, _, err := removalpass.SelectBackstopTargets(f.root, f.jobsDir, now, idleGraceWarning)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range targets {
		if tg.InstancePath == young || tg.InstancePath == link {
			t.Fatalf("candidate %s; want neither the young nor the linked instance", tg.InstancePath)
		}
	}
	if removalMarker := removal.DispatchPendingMarker; removalMarker != dispatchPendingMarker {
		t.Fatalf("removal reads %s but dispatch writes %s", removalMarker, dispatchPendingMarker)
	}
}

// The environment and the process listing are taken once per pass, but each
// call to setup attributes the listing to its own instances too: the
// backstop's candidates, set up after the mapped units, are attributed as
// well as the mapped ones.
func TestPassAct_SetupAttributesEveryCallsInstances(t *testing.T) {
	lockTestHome(t)
	root := t.TempDir()
	mapped := filepath.Join(root, "test-ws-mapped")
	backstop := filepath.Join(root, "test-ws+-0000dd01")
	listings := 0
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		listings++
		return &removal.Listing{Procs: []removal.Process{
			{PID: 101, Cwd: mapped},
			{PID: 102, Cwd: filepath.Join(backstop, "sub")},
		}}
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })

	a := &removalpass.PassActor{Ctx: context.Background(), Root: root}
	defer a.Close()
	a.Setup(context.Background(), []string{mapped})
	a.Setup(context.Background(), []string{backstop})

	if listings != 1 {
		t.Fatalf("took %d process listings, want one per pass", listings)
	}
	got := map[int]string{}
	for _, p := range a.Policy.Processes.Procs {
		got[p.PID] = p.Instance
	}
	if got[101] != mapped || got[102] != backstop {
		t.Fatalf("attribution %v; want pid 101 in %s and pid 102 in %s", got, mapped, backstop)
	}
}

// syncWriter serializes writes from passes running at once.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// Two passes started together over the same workspace remove each clean
// unit once, neither reports an error, and no tombstone is left.
func TestPassAct_OverlappingPassesRemoveEachUnitOnce(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	second := makeReapInstance(t, f.root, "test-ws-second")
	mapEphemeral(t, f.root, reapDeadSessionID, second, true)
	var out syncWriter
	prevStderr := reapStderr
	reapStderr = &out
	t.Cleanup(func() { reapStderr = prevStderr })
	var mu sync.Mutex
	var removed []string
	prev := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, tomb string) error {
		mu.Lock()
		removed = append(removed, p.Dir())
		mu.Unlock()
		return p.Remove(tomb)
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prev })

	var wg sync.WaitGroup
	var errs [2]error
	var reaped [2]int
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			errs[i], reaped[i] = err, res.Reaped
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("pass %d: %v", i+1, err)
		}
	}
	if reaped[0]+reaped[1] != 2 || len(removed) != 2 || removed[0] == removed[1] {
		t.Fatalf("reaped %v, removed %v; want each unit removed once\nstderr:\n%s", reaped, removed, out.String())
	}
	if exists(f.inst) || exists(second) {
		t.Fatal("a unit is still there")
	}
	assertNoTombstone(t, f.root)
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.Contains(line, "warning") || strings.Contains(line, "changed during the pass") || strings.Contains(line, "tombstone") {
			t.Fatalf("a pass reported %q", line)
		}
	}
}

// A flip that can't be written keeps the unit as could-not-check with nothing
// removed and the marker as it was: nothing in the instance was found, and the
// next pass tries again.
func TestPassAct_AFlipThatCannotBeWrittenIsCouldNotCheck(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	prev := removalpass.MarkRemovingFunc
	removalpass.MarkRemovingFunc = func(string) (string, error) { return "", errors.New("the marker can't be written") }
	t.Cleanup(func() { removalpass.MarkRemovingFunc = prev })
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(*removed) != 0 {
		t.Fatalf("reaped %d, removed %v; want nothing removed", res.Reaped, *removed)
	}
	if len(res.Kept) != 1 || res.Kept[0].Class != clidoc.AnswerCouldNotCheck {
		t.Fatalf("kept %+v; want one unit kept as could-not-check\nstderr:\n%s", res.Kept, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: could not check: ") {
		t.Errorf("no could-not-check kept line:\n%s", f.stderr.String())
	}
	assertMarkerReads(t, f.inst, workspace.LifecycleReady)
}

// A configuration key that names a program, set on a linked worktree's
// repository after the re-read, is found: the unit keeps as held, the same
// answer destroy gives it.
func TestPassAct_AProgramKeySetDuringThePassIsHeld(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "worktree", "add", "-q", filepath.Join(f.inst, "wt"), "-b", "wt-branch", "main")
	passGit(t, f.clone, "push", "-q", "origin", "wt-branch")
	atFlip(t, func() { passGit(t, f.clone, "config", "core.fsmonitor", "/usr/bin/false") })
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 0 || len(res.Kept) != 1 || res.Kept[0].Class != clidoc.AnswerHeld {
		t.Fatalf("reaped %d, kept %+v; want one unit kept as held\nstderr:\n%s", res.Reaped, res.Kept, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: held: ") {
		t.Errorf("no held kept line:\n%s", f.stderr.String())
	}
}
