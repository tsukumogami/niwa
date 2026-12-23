package workspace

import (
	"context"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// gitCounter builds the scan's calls as plainGitCommand does and counts the
// content check's calls: each merge-tree and each rev-parse of a tree.
// failStdin makes every `merge-tree --stdin` fail, as a git that can't run
// the batch would.
type gitCounter struct {
	mu        sync.Mutex
	mergeTree int
	treeReads int
	failStdin bool
}

func (g *gitCounter) option() ScanOption {
	return func(c *scanConfig) {
		c.git = func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			g.mu.Lock()
			if len(args) > 0 && args[0] == "merge-tree" {
				g.mergeTree++
			}
			if len(args) > 1 && args[0] == "rev-parse" && strings.HasSuffix(args[1], "^{tree}") {
				g.treeReads++
			}
			fail := g.failStdin && len(args) > 1 && args[0] == "merge-tree" && args[1] == "--stdin"
			g.mu.Unlock()
			if fail {
				return exec.CommandContext(ctx, "git", "-C", dir, "merge-tree", "--no-such-flag"), nil
			}
			return plainGitCommand(ctx, dir, env, args...)
		}
	}
}

// withEachOnly makes the scan ask every content question one candidate at a
// time, the way it did before the batch.
func withEachOnly(t *testing.T) {
	t.Helper()
	contentEachOnly = true
	t.Cleanup(func() { contentEachOnly = false })
}

// contentFixture builds a clone whose branches cover every answer the
// content check gives: a squash-merged branch, one merged before main edited
// the same line again, one merged with a commit added after, a second name
// for that last branch's tip, and an unmerged branch whose file main changed
// forty times since it left, so its check has forty-one candidates.
func contentFixture(t *testing.T) *durableFixture {
	t.Helper()
	f := newDurableFixture(t)

	gitRun(t, f.repo, "checkout", "-q", "-b", "merged")
	f.commit(f.repo, "m.txt", "merged\n", "m1")
	gitRun(t, f.repo, "push", "-q", "-u", "origin", "merged")
	f.squashMerge("merged")
	f.deleteRemoteBranch("merged")

	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "checkout", "-q", "-b", "merged-then-edited")
	f.commit(f.repo, "e.txt", "first\n", "e1")
	gitRun(t, f.repo, "push", "-q", "-u", "origin", "merged-then-edited")
	f.squashMerge("merged-then-edited")
	f.deleteRemoteBranch("merged-then-edited")
	f.pushToMainFromOther("e.txt", "second\n", "main edits e")

	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "checkout", "-q", "-b", "merged-plus-one")
	f.commit(f.repo, "p.txt", "one\n", "p1")
	gitRun(t, f.repo, "push", "-q", "-u", "origin", "merged-plus-one")
	f.squashMerge("merged-plus-one")
	f.deleteRemoteBranch("merged-plus-one")
	f.commit(f.repo, "p.txt", "one\ntwo\n", "p2")
	gitRun(t, f.repo, "branch", "merged-plus-one-copy")

	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "checkout", "-q", "-b", "unmerged")
	f.commit(f.repo, "u.txt", "branch\n", "u1")
	for i := 0; i < 40; i++ {
		f.pushToMainFromOther("u.txt", fmt.Sprintf("main %d\n", i), fmt.Sprintf("main u %d", i))
	}
	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "fetch", "-q", "origin")
	return f
}

// The batch gives every branch the answer asking one candidate at a time
// gives: the same losses, in the same order, with the same details.
func TestDurable_ContentBatchAgreesWithEach(t *testing.T) {
	f := contentFixture(t)
	batched := f.scan()

	withEachOnly(t)
	each := f.scan()

	if !reflect.DeepEqual(allLosses(batched), allLosses(each)) {
		t.Fatalf("the batch and the one-at-a-time check disagree:\nbatch: %+v\neach:  %+v", allLosses(batched), allLosses(each))
	}
	for _, b := range []string{"merged", "merged-then-edited"} {
		if ls := branchLosses(batched, b); len(ls) != 0 {
			t.Errorf("branch %s landed by content but is listed: %+v", b, ls)
		}
	}
	for _, b := range []string{"merged-plus-one", "merged-plus-one-copy", "unmerged"} {
		if len(branchLosses(batched, b)) == 0 {
			t.Errorf("branch %s holds a commit main lacks but isn't listed", b)
		}
	}
}

// The slow case: an unmerged branch whose file main changed forty times
// since. One candidate at a time, its check starts a rev-parse and a
// merge-tree for each of the forty-one candidates; the batch starts one of
// each for the whole check, and a second name for a tip already asked about
// starts none.
func TestDurable_ContentCheckStartsFewProcesses(t *testing.T) {
	f := newDurableFixture(t)
	gitRun(t, f.repo, "checkout", "-q", "-b", "unmerged")
	f.commit(f.repo, "u.txt", "branch\n", "u1")
	gitRun(t, f.repo, "branch", "unmerged-copy")
	for i := 0; i < 40; i++ {
		f.pushToMainFromOther("u.txt", fmt.Sprintf("main %d\n", i), fmt.Sprintf("main u %d", i))
	}
	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "fetch", "-q", "origin")

	var g gitCounter
	s := f.scan(g.option())
	requireBranchLoss(t, s, "unmerged", LossLocalOnlyBranch)
	requireBranchLoss(t, s, "unmerged-copy", LossLocalOnlyBranch)
	if g.mergeTree > 2 || g.treeReads > 2 {
		t.Fatalf("the content check started %d merge-tree and %d tree reads; want at most 2 of each", g.mergeTree, g.treeReads)
	}
}

// A batch git can't run is answered one candidate at a time, with the same
// answer.
func TestDurable_ContentBatchFailureFallsBackToEach(t *testing.T) {
	f := contentFixture(t)
	want := allLosses(f.scan())

	g := gitCounter{failStdin: true}
	got := allLosses(f.scan(g.option()))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a failed batch the answers changed:\ngot:  %+v\nwant: %+v", got, want)
	}
	if g.mergeTree < 41 {
		t.Fatalf("a failed batch should be answered one candidate at a time; saw %d merge-tree calls", g.mergeTree)
	}
}

func TestParseMergeTreeStdin(t *testing.T) {
	tree1 := strings.Repeat("a", 40)
	tree2 := strings.Repeat("b", 40)
	cases := []struct {
		name string
		in   string
		want []mergeTreeResult
		ok   bool
	}{
		{"clean then conflict then clean",
			"1\x00" + tree1 + "\x00\x00" +
				"0\x00" + tree2 + "\x00100644 " + tree1 + " 1\tf\x00100644 " + tree2 + " 2\tf\x00\x00" +
				"1\x00" + tree2 + "\x00\x00",
			[]mergeTreeResult{{true, tree1}, {false, tree2}, {true, tree2}}, true},
		{"empty", "", nil, true},
		{"no closing field", "1\x00" + tree1 + "\x00", nil, false},
		{"bad status", "2\x00" + tree1 + "\x00\x00", nil, false},
		{"bad tree", "1\x00nottree\x00\x00", nil, false},
	}
	for _, c := range cases {
		got, ok := parseMergeTreeStdin(c.in)
		if ok != c.ok || (ok && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%s: got %+v, %v; want %+v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
