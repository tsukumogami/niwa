package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// The order of a reap's last steps: no on-reap command runs until every keep
// check has passed, the reap never removes a Claude session itself, and each
// unforced worktree removal waits on a fresh read of its repository's
// configuration.

// laterKeepFixture is the pass fixture with a claude agents listing that
// doesn't hold its session (the session was deleted, so the session steps
// let the unit through) and an on-reap command that logs each run. It
// returns the fixture, the home, the claude fake and the on-reap log.
func laterKeepFixture(t *testing.T) (passFixture, string, *fakeClaudeSessions, string) {
	t.Helper()
	f := newPassFixture(t)
	home := lockTestHome(t)
	log := filepath.Join(t.TempDir(), "on-reap.log")
	appendOnReapConfig(t, f.root, fmt.Sprintf(`command = "echo ran >> '%s'"`, log))
	fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
	installFakeClaudeSessions(t, fake)
	return f, home, fake, log
}

// assertNoSessionStep checks that removalpass.RemoveClaudeSessionFunc was never called
// and no on-reap command ran.
func assertNoSessionStep(t *testing.T, fake *fakeClaudeSessions, log string) {
	t.Helper()
	if len(fake.removed) != 0 {
		t.Errorf("the reap ran claude rm: %q", fake.removed)
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Errorf("the on-reap command ran for a unit a later check kept: %q", b)
	}
}

// A unit kept at the flip or at the check after it, both after the destroy is
// prepared, has had no session removed and no on-reap run, and its marker
// reads ready again.
func TestPassOrder_ALaterKeepRemovesNoSessionAndRunsNoOnReap(t *testing.T) {
	t.Run("flip refused", func(t *testing.T) {
		f, _, fake, log := laterKeepFixture(t)
		prev := removalpass.MarkRemovingFunc
		removalpass.MarkRemovingFunc = func(string) (string, error) { return "", errors.New("the marker can't be written") }
		t.Cleanup(func() { removalpass.MarkRemovingFunc = prev })
		keptAtActing(t, f, "its marker couldn't be written")
		assertNoSessionStep(t, fake, log)
	})
	t.Run("check after the flip", func(t *testing.T) {
		f, _, fake, log := laterKeepFixture(t)
		// A file written right before the flip, after the re-read and the
		// worktree step: the check after the flip finds it.
		atFlip(t, func() {
			if err := os.WriteFile(filepath.Join(f.clone, "late.txt"), []byte("late\n"), 0o644); err != nil {
				t.Error(err)
			}
		})
		keptAtActing(t, f, "changed during the pass: tools/app/late.txt")
		assertNoSessionStep(t, fake, log)
	})
}

// A clean unit whose session was deleted is removed, with no claude rm,
// and then its on-reap command runs, once the instance is gone, with the
// instance's original path.
func TestPassOrder_OnReapRunsAfterTheRemovalWithTheOriginalPath(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	log := filepath.Join(t.TempDir(), "on-reap.log")
	appendOnReapConfig(t, f.root, fmt.Sprintf(`command = "test ! -e \"$NIWA_INSTANCE_PATH\" && echo \"$NIWA_INSTANCE_PATH\" >> '%s'"`, log))
	fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
	installFakeClaudeSessions(t, fake)
	removed := realRemoval(t)
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*removed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit removed\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
	}
	if len(fake.removed) != 0 {
		t.Fatalf("the reap ran claude rm: %q", fake.removed)
	}
	if b, err := os.ReadFile(log); err != nil || string(b) != f.inst+"\n" {
		t.Fatalf("on-reap log = %q (%v); want one run, after the removal, given %s\nstderr:\n%s", b, err, f.inst, f.stderr.String())
	}
}

// worktreeUnit adds a linked worktree at <instance>/wt on a pushed branch to
// the pass fixture's clone, and returns its path.
func worktreeUnit(t *testing.T, f passFixture) string {
	t.Helper()
	wt := filepath.Join(f.inst, "wt")
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "worktree", "add", "-q", wt, "-b", "wt-branch", "main")
	passGit(t, f.clone, "push", "-q", "origin", "wt-branch")
	return wt
}

// configPlants are the two ways a repository's configuration read keeps a
// worktree: a key that names a program, and a read that fails. Each plants
// its change in the clone the worktree belongs to.
var configPlants = []struct {
	name  string
	plant func(t *testing.T, clone string)
	want  string
}{
	{
		name:  "program key",
		plant: func(t *testing.T, clone string) { passGit(t, clone, "config", "filter.x.clean", "cat") },
		want:  "repository configuration names a program: filter.x.clean",
	},
	{
		name: "failed read",
		plant: func(t *testing.T, clone string) {
			if err := os.Chmod(filepath.Join(clone, ".git", "config"), 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(clone, ".git", "config"), 0o644) })
		},
		want: "config",
	},
}

// A key that names a program, or a configuration read that fails, planted
// after the re-read keeps the unit before its worktree is removed: the
// worktree is still there, and no claude rm ran.
func TestPassOrder_AConfigurationReasonKeepsTheUnitBeforeItsWorktreeGoes(t *testing.T) {
	for _, c := range configPlants {
		t.Run(c.name, func(t *testing.T) {
			f := newPassFixture(t)
			lockTestHome(t)
			wt := worktreeUnit(t, f)
			// A listing that doesn't hold the unit's session: the session was
			// deleted, so the session step lets the unit through.
			fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
			installFakeClaudeSessions(t, fake)
			// The pass's one listing is taken at the session step, after the
			// re-read and before the worktree step.
			list := removalpass.ListClaudeSessionsFunc
			removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
				c.plant(t, f.clone)
				return list(ctx)
			}
			removed := realRemoval(t)
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if res.Reaped != 0 || len(*removed) != 0 {
				t.Fatalf("reaped %d, removed %v; want the unit kept\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
			}
			if len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, c.want) {
				t.Fatalf("kept %+v; want one unit kept with %q\nstderr:\n%s", res.Kept, c.want, f.stderr.String())
			}
			if len(fake.removed) != 0 {
				t.Errorf("the reap ran claude rm: %q", fake.removed)
			}
			if _, err := os.Stat(filepath.Join(wt, "README")); err != nil {
				t.Errorf("the worktree is gone: %v", err)
			}
			if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
				t.Errorf("the instance isn't at its own path: %v", err)
			}
			assertNoTombstone(t, f.root)
		})
	}
}

// destroyWorktreeInstance is a workspace with instance alpha holding a clone
// of a pushed repository at alpha/app and a linked worktree of it at
// alpha/wt on a pushed branch. It returns the root, the clone and the
// worktree.
func destroyWorktreeInstance(t *testing.T) (string, string, string) {
	t.Helper()
	root := destroyTestSetup(t, []string{"alpha"})
	remote := filepath.Join(canonicalTempDir(t), "app.git")
	passGit(t, root, "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(canonicalTempDir(t), "seed")
	passGit(t, root, "init", "-q", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	passGit(t, seed, "add", "README")
	passGit(t, seed, "commit", "-q", "-m", "init")
	passGit(t, seed, "push", "-q", remote, "main")
	clone := filepath.Join(root, "alpha", "app")
	passGit(t, root, "clone", "-q", "file://"+remote, clone)
	wt := filepath.Join(root, "alpha", "wt")
	passGit(t, clone, "worktree", "add", "-q", wt, "-b", "wt-branch", "main")
	passGit(t, clone, "push", "-q", "-u", "origin", "wt-branch")
	declareRepoURL(t, root, "app", "file://"+remote)
	fileRemoteRemovalEnv(t)
	return root, clone, wt
}

// An unforced destroy refuses, with the reason named, when the configuration
// read before a worktree's removal names a program or fails; the instance
// and the worktree are both still there. The scan reads the repositories
// with git of its own before that read, so the failed read here is the
// removal environment's: its filtered PATH holds no git, which fails the
// read and leaves the scan alone.
func TestDestroyOrder_AConfigurationReasonStopsTheDestroyBeforeAWorktreeGoes(t *testing.T) {
	cases := []struct {
		name  string
		plant func(t *testing.T, clone string)
		want  string
	}{
		configPlants[0],
		{
			name: "failed read",
			plant: func(t *testing.T, clone string) {
				prev := removalpass.NewRemovalEnv
				removalpass.NewRemovalEnv = func(r, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
					return removal.NewEnv(r, home, "", append(opts, removal.WithFileRemotes())...)
				}
				t.Cleanup(func() { removalpass.NewRemovalEnv = prev })
			},
			want: "no git on the filtered PATH",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, clone, wt := destroyWorktreeInstance(t)
			c.plant(t, clone)
			chdirTo(t, root)
			quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			err := runDestroy(destroyCmd, []string{"alpha"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("destroy = %v; want it refused with %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(wt, "README")); err != nil {
				t.Errorf("the worktree is gone: %v", err)
			}
			assertInstancesExist(t, root, "alpha")
		})
	}
}
