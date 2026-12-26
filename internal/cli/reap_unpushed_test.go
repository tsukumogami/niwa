package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// These tests pin, at the level of the two reap passes, that reap never
// removes an instance holding work no remote has (niwa#300). Both passes put
// every candidate through removal.Evaluate before anything is removed; the
// rule's own tests cover its checks one by one, and these cover what a
// person running niwa reap sees: the instance stays on disk and the "niwa:
// kept" line says why. The squash-merge case pins the other side, that a
// finished instance whose branch was squash-merged and deleted on the remote
// is still reclaimed, since this org squash-merges everything and a reap that
// kept those would keep nearly every instance.

// reapUnpushedPass names one of the two passes and how a test gets a
// candidate instance for it, with the clone of the fixture's repository in it
// checked out on main.
type reapUnpushedPass struct {
	name string
	// unit returns the candidate instance, its clone, and runs the pass.
	unit func(t *testing.T, f passFixture) (inst, clone string, run func() (int, error))
}

func reapUnpushedPasses() []reapUnpushedPass {
	return []reapUnpushedPass{
		{
			name: "mapped",
			unit: func(t *testing.T, f passFixture) (string, string, func() (int, error)) {
				passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
				return f.inst, f.clone, func() (int, error) { return reapWorkspace(f.root, f.jobsDir, time.Now()) }
			},
		},
		{
			name: "backstop",
			unit: func(t *testing.T, f passFixture) (string, string, func() (int, error)) {
				lockTestHome(t)
				inst, clone := backstopUnit(t, f, "test-ws+-0000cc01")
				return inst, clone, func() (int, error) { return reapBackstop(f.root, f.jobsDir, time.Now()) }
			},
		},
	}
}

// passRemote is the bare repository the fixture's clone URL names.
func passRemote(t *testing.T, f passFixture) string {
	t.Helper()
	return strings.TrimPrefix(passConfigURL(t, f), "file://")
}

// assertReapKept runs the pass and checks the instance is still on disk,
// nothing was removed, and the pass's output names the instance as kept by
// the repository check with every one of wants in the same output.
func assertReapKept(t *testing.T, f passFixture, inst string, run func() (int, error), wants ...string) {
	t.Helper()
	removed := realRemoval(t)
	n, err := run()
	if err != nil {
		t.Fatal(err)
	}
	out := f.stderr.String()
	for _, r := range *removed {
		if r == inst {
			t.Fatalf("reaped %d, removed %v; want %s kept\nstderr:\n%s", n, *removed, inst, out)
		}
	}
	if !exists(inst) {
		t.Fatalf("instance %s is gone; want it kept\nstderr:\n%s", inst, out)
	}
	// The line starts with the unit's answer: held for work found, could not
	// check when the scan couldn't read the remote.
	word := "held"
	if len(wants) > 0 && wants[0] == "unreachable" {
		word = "could not check"
	}
	wants = append([]string{"niwa: kept " + filepath.Base(inst) + ": " + word + ": repository check: "}, wants...)
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("reap output does not contain %q:\n%s", w, out)
		}
	}
	assertNoTombstone(t, f.root)
}

// A branch committed in a Claude Code worktree under <repo>/.claude/worktrees
// and never pushed keeps the instance, in both passes.
func TestReap_KeepsAnUnpushedBranchInAClaudeWorktree(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, clone, run := p.unit(t, f)
			// Claude Code keeps its worktrees out of the repository's status
			// this way, so the clone itself reads clean and only the
			// worktree's branch holds the work.
			if err := os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte(".claude/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wt := filepath.Join(clone, ".claude", "worktrees", "agent-work")
			passGit(t, clone, "worktree", "add", "-q", "-b", "agent-branch", wt, "main")
			passGit(t, wt, "commit", "-q", "--allow-empty", "-m", "agent work")

			assertReapKept(t, f, inst, run, "branch agent-branch")
		})
	}
}

// A commit on a Claude Code worktree's detached HEAD, which no branch of the
// clone names, keeps the instance. The clone's own refs show nothing, so only
// a walk that reads the worktree's HEAD can find it.
func TestReap_KeepsADetachedCommitInAClaudeWorktree(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, clone, run := p.unit(t, f)
			if err := os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte(".claude/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wt := filepath.Join(clone, ".claude", "worktrees", "agent-work")
			passGit(t, clone, "worktree", "add", "-q", "--detach", wt, "origin/main")
			passGit(t, wt, "commit", "-q", "--allow-empty", "-m", "detached agent work")

			assertReapKept(t, f, inst, run, ".claude/worktrees/agent-work")
		})
	}
}

// An uncommitted change in a Claude Code worktree, on no branch of its own,
// keeps the instance: the walk reaches the worktree, not only the clone.
func TestReap_KeepsAnUncommittedChangeInAClaudeWorktree(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, clone, run := p.unit(t, f)
			if err := os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte(".claude/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			wt := filepath.Join(clone, ".claude", "worktrees", "agent-work")
			passGit(t, clone, "worktree", "add", "-q", "--detach", wt, "origin/main")
			if err := os.WriteFile(filepath.Join(wt, "README"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			assertReapKept(t, f, inst, run, ".claude/worktrees/agent-work")
		})
	}
}

// A clone whose only unique work is a stash keeps the instance.
func TestReap_KeepsAStashOnlyInstance(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, clone, run := p.unit(t, f)
			if err := os.WriteFile(filepath.Join(clone, "README"), []byte("stashed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			passGit(t, clone, "stash", "push", "-q", "-m", "half done")

			assertReapKept(t, f, inst, run, "stashes: stash@{0}")
		})
	}
}

// When the rule can't read whether the work is on the remote, the instance
// is kept: an unreachable remote is a scan that failed, never a pass.
func TestReap_KeepsAnInstanceWhoseRemoteCantBeRead(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, _, run := p.unit(t, f)
			remote := passRemote(t, f)
			if err := os.Rename(remote, remote+".gone"); err != nil {
				t.Fatal(err)
			}

			assertReapKept(t, f, inst, run, "unreachable")
		})
	}
}

// A branch that was squash-merged into main and then deleted on the remote
// holds nothing main doesn't, so the instance is reclaimed even though no
// remote ref is an ancestor of the branch's commit. main moving on after the
// merge doesn't change that.
func TestReap_ReclaimsAnInstanceWhoseBranchWasSquashMerged(t *testing.T) {
	for _, p := range reapUnpushedPasses() {
		t.Run(p.name, func(t *testing.T) {
			f := newPassFixture(t)
			inst, clone, run := p.unit(t, f)
			remote := passRemote(t, f)
			// The remote's default branch, as a forge reports it.
			passGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")

			// The worker's branch: two commits, pushed.
			passGit(t, clone, "checkout", "-q", "-b", "feature")
			for i, body := range []string{"one\n", "one\ntwo\n"} {
				if err := os.WriteFile(filepath.Join(clone, "feature.txt"), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				passGit(t, clone, "add", "feature.txt")
				passGit(t, clone, "commit", "-q", "-m", "feature "+string(rune('a'+i)))
			}
			passGit(t, clone, "push", "-q", "origin", "feature")

			// The forge squash-merges it into main, deletes the branch, and
			// main moves on with someone else's change.
			merger := filepath.Join(t.TempDir(), "merger")
			passGit(t, f.root, "clone", "-q", "file://"+remote, merger)
			passGit(t, merger, "checkout", "-q", "-B", "main", "origin/main")
			passGit(t, merger, "merge", "-q", "--squash", "origin/feature")
			passGit(t, merger, "commit", "-q", "-m", "feature (#1)")
			if err := os.WriteFile(filepath.Join(merger, "other.txt"), []byte("other\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			passGit(t, merger, "add", "other.txt")
			passGit(t, merger, "commit", "-q", "-m", "other (#2)")
			passGit(t, merger, "push", "-q", "origin", "main", ":feature")

			removed := realRemoval(t)
			n, err := run()
			if err != nil {
				t.Fatal(err)
			}
			out := f.stderr.String()
			found := false
			for _, r := range *removed {
				found = found || r == inst
			}
			if n < 1 || !found || exists(inst) {
				t.Fatalf("reaped %d, removed %v; want %s reclaimed\nstderr:\n%s", n, *removed, inst, out)
			}
			if strings.Contains(out, "niwa: kept "+filepath.Base(inst)) {
				t.Fatalf("the squash-merged instance was reported kept:\n%s", out)
			}
			assertNoTombstone(t, f.root)
		})
	}
}

// proposeFeature leaves the fixture's clone with a branch "feature" whose one
// commit the remote holds only as pull request 1's head, over a remote whose
// default branch is known. The commit's file is on no other ref, so content
// can't hold it.
func proposeFeature(t *testing.T, f passFixture) {
	t.Helper()
	passGit(t, passRemote(t, f), "symbolic-ref", "HEAD", "refs/heads/main")
	passGit(t, f.clone, "checkout", "-q", "-B", "main", "origin/main")
	passGit(t, f.clone, "checkout", "-q", "-b", "feature")
	writeTestFile(t, filepath.Join(f.clone, "feature.txt"), "one\n")
	passGit(t, f.clone, "add", "feature.txt")
	passGit(t, f.clone, "commit", "-q", "-m", "the work")
	passGit(t, f.clone, "push", "-q", "origin", "HEAD:refs/pull/1/head")
}

// forcePushPull gives pull request 1 another head on the remote, with none of
// the old one's history.
func forcePushPull(t *testing.T, f passFixture) {
	t.Helper()
	seed := filepath.Join(filepath.Dir(f.root), "seed")
	passGit(t, seed, "checkout", "-q", "-b", "again", "main")
	writeTestFile(t, filepath.Join(seed, "feature.txt"), "another\n")
	passGit(t, seed, "add", "feature.txt")
	passGit(t, seed, "commit", "-q", "-m", "the work, done again")
	passGit(t, seed, "push", "-q", "-f", passRemote(t, f), "HEAD:refs/pull/1/head")
}

// The pass that removes runs the removal rule and not the scan destroy,
// cleanup and `niwa reap --verdict-only` run beside it. The rule holds a
// commit any ref of the clone URL reaches, a pull request's own ref included,
// and asks nobody whether that pull request merged. So the same instance is
// kept by the scan in the verdict-only answer and removed by the pass.
func TestReap_ThePassRunsTheRuleAloneAndTheVerdictTheScanToo(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	proposeFeature(t, f)

	text, errOut, err := runReapCommand(t, f.root, "--verdict-only", filepath.Base(f.inst))
	if err != nil {
		t.Fatalf("niwa reap --verdict-only: %v\n%s", err, errOut)
	}
	if !strings.Contains(text, "scan check: ") || strings.Contains(text, "repository check: ") {
		t.Errorf("the verdict-only answer isn't kept by the scan alone:\n%s", text)
	}

	removed := realRemoval(t)
	if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(*removed) != 1 || (*removed)[0] != f.inst || exists(f.inst) {
		t.Errorf("removed %v; want %s removed by the pass\nstderr:\n%s", *removed, f.inst, f.stderr.String())
	}
}

// A pull request whose branch was force-pushed no longer holds the commit the
// clone has. What the clone or the workspace's mirror still has of the old
// head proves nothing, so the instance stays.
func TestReap_KeepsACommitItsPullRequestNoLongerHolds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store func(t *testing.T, f passFixture)
	}{
		{"nothing stored", func(*testing.T, passFixture) {}},
		{"as the remote-tracking branch", func(t *testing.T, f passFixture) {
			passGit(t, f.clone, "push", "-q", "-u", "origin", "feature")
			passGit(t, passRemote(t, f), "update-ref", "-d", "refs/heads/feature")
		}},
		{"as a stored pull ref", func(t *testing.T, f passFixture) {
			passGit(t, f.clone, "fetch", "-q", "origin", "refs/pull/1/head:refs/pull/1/head",
				"refs/pull/1/head:refs/remotes/origin/pr/1")
		}},
		{"in the workspace's mirror", func(t *testing.T, f passFixture) {
			home := os.Getenv("HOME")
			link := mirror.StablePath(home, f.root, "app")
			target := filepath.Join(".store", "app-20260101T000000Z-0123abcd")
			store := filepath.Join(filepath.Dir(link), target)
			if err := os.MkdirAll(filepath.Dir(store), 0o700); err != nil {
				t.Fatal(err)
			}
			passGit(t, f.root, "clone", "-q", "--mirror", "file://"+passRemote(t, f), store)
			// The mirror's default branch is copied into the scratch store
			// when the mirror lacks an id the remote lists, so the old head
			// is in the store the pass judges by.
			passGit(t, store, "update-ref", "refs/heads/old", "refs/pull/1/head")
			passGit(t, store, "symbolic-ref", "HEAD", "refs/heads/old")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if got, err := mirror.LinkedStore(home, f.root, "app"); err != nil || got != target {
				t.Fatalf("the workspace's mirror is %q, %v; want %q", got, err, target)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			proposeFeature(t, f)
			tc.store(t, f)
			forcePushPull(t, f)
			assertReapKept(t, f, f.inst, func() (int, error) { return reapWorkspace(f.root, f.jobsDir, time.Now()) }, "branch feature")
		})
	}
}
