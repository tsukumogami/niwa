package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
