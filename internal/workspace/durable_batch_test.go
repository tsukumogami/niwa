package workspace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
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
// merge-tree for each of the forty-one candidates; the batch starts one
// rev-parse for the whole check and six merge-trees, and a second name for a
// tip already asked about starts none, unless both names are asked at once.
// The limits are plain numbers, so a mergeChunk of six or less fails here.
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
	if g.mergeTree > 12 || g.treeReads > 2 {
		t.Fatalf("the content check started %d merge-tree and %d tree reads; want at most 12 and 2", g.mergeTree, g.treeReads)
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

// mergesOf is the merges the unmerged branch of contentFixture's check makes,
// in order, and the results one process gives them all.
func mergesOf(t *testing.T, f *durableFixture) (merges []string, want []mergeTreeResult) {
	t.Helper()
	cfg := scanConfig{git: plainGitCommand}
	tip := gitRevParse(t, f.repo, "unmerged")
	cands, done := contentCandidates(cfg, f.repo, tip, "refs/remotes/origin/main")
	if done != nil || len(cands) != 41 {
		t.Fatalf("%d candidates (answered %v); the test needs the forty-one", len(cands), done)
	}
	// The branch squash-merged first is among main's commits, so the runs
	// hold clean and conflicting merges.
	for _, c := range cands {
		merges = append(merges, c+" "+tip+"\n")
	}
	merges = append(merges, "refs/remotes/origin/main merged\n")
	out, err := gitOutputInput(cfg, f.repo, strings.Join(merges, ""), "merge-tree", "--stdin", "--no-messages")
	if err != nil {
		t.Fatal(err)
	}
	want, ok := parseMergeTreeStdin(out)
	if !ok || len(want) != len(merges) {
		t.Fatalf("one process gave %d results for %d merges", len(want), len(merges))
	}
	return merges, want
}

// Merges spread over the instance's idle slots come back as one process
// gives them, in the same order, from more than one process at a time and
// never more than the slots allow.
func TestRunMergesAgreesWithOneProcess(t *testing.T) {
	f := contentFixture(t)
	merges, want := mergesOf(t, f)
	for _, held := range []int{0, 2, repoScanWorkers - 1} {
		var g gitCounter
		var cfg scanConfig
		g.option()(&cfg)
		var peak atomic.Int32
		built := cfg.git
		cfg.slots = make(chan struct{}, repoScanWorkers)
		cfg.git = func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			// Each chunk's goroutine holds its slot while it builds its call.
			for n := int32(len(cfg.slots)); ; {
				if p := peak.Load(); n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			return built(ctx, dir, env, args...)
		}
		for i := 0; i <= held; i++ {
			cfg.slots <- struct{}{} // the caller's own slot, and held others
		}
		got, ok, err := runMerges(cfg, f.repo, merges)
		if err != nil || !ok {
			t.Fatalf("held %d: ok %t, err %v", held, ok, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("held %d: the results differ from one process's:\ngot:  %+v\nwant: %+v", held, got, want)
		}
		if g.mergeTree != 6 {
			t.Errorf("held %d: %d merge-tree processes for %d merges; want 6", held, g.mergeTree, len(merges))
		}
		if free := repoScanWorkers - 1 - held; free > 0 && int(peak.Load()) <= 1+held {
			t.Errorf("held %d: no merge ran in the %d idle slots", held, free)
		}
		if len(cfg.slots) != 1+held {
			t.Errorf("held %d: %d slots taken after; want %d", held, len(cfg.slots), 1+held)
		}
	}
}

// One chunk that can't answer leaves the whole run without an answer, so the
// caller asks one candidate at a time, and one the builder refused to start
// is the run's error.
func TestRunMergesUsesNoResultWhenAChunkFails(t *testing.T) {
	f := contentFixture(t)
	merges, _ := mergesOf(t, f)

	bad := append([]string(nil), merges...)
	bad[mergeChunk+1] = strings.Repeat("0", 40) + " " + strings.Repeat("0", 40) + "\n"
	if got, ok, err := runMerges(scanConfig{git: plainGitCommand}, f.repo, bad); ok || err != nil || got != nil {
		t.Errorf("a chunk naming no commit: ok %t, err %v, %d results; want no answer", ok, err, len(got))
	}

	refusal := errors.New("a key names a program")
	n := 0
	refuse := func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
		if n++; n == 2 {
			return nil, refusal
		}
		return plainGitCommand(ctx, dir, env, args...)
	}
	got, ok, err := runMerges(scanConfig{git: refuse}, f.repo, merges)
	var refused *notStarted
	if !ok || !errors.As(err, &refused) || got != nil {
		t.Errorf("a refused chunk: ok %t, err %v, %d results; want the refusal", ok, err, len(got))
	}
}

// A chunk whose run succeeds with fewer results than merges is no answer at
// all: used as it is, its results and every later chunk's would stand for
// other candidates' merges.
func TestRunMergesRejectsAChunkWithTooFewResults(t *testing.T) {
	f := contentFixture(t)
	merges, _ := mergesOf(t, f)

	n := 0
	short := func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
		if n++; n == 2 {
			// git answers only the first merge of the second chunk, and exits 0.
			return exec.CommandContext(ctx, "sh", "-c", `head -n 1 | git -C "$0" merge-tree --stdin --no-messages`, dir), nil
		}
		return plainGitCommand(ctx, dir, env, args...)
	}
	got, ok, err := runMerges(scanConfig{git: short}, f.repo, merges)
	if n < 2 {
		t.Fatalf("%d chunks ran; the test needs a second one to cut short", n)
	}
	if ok || err != nil || got != nil {
		t.Errorf("a chunk one result long for %d merges: ok %t, err %v, %d results; want no answer", mergeChunk, ok, err, len(got))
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

func TestMergeTreeVersionThresholds(t *testing.T) {
	for _, tc := range []struct {
		version          string
		writeTree, batch bool
	}{
		{"unknown", false, false},
		{"git version 2.37.6", false, false},
		{"git version 2.38.0", true, false},
		{"git version 2.39.0", true, true},
		{"git version 2.39.5 (Apple Git-154)", true, true},
		{"git version 3.0.0", true, true},
	} {
		cfg := newScanConfig(nil)
		cfg.git = func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			return exec.CommandContext(ctx, "printf", "%s\n", tc.version), nil
		}
		if got := cfg.mergeTreeSupported("."); got != tc.writeTree {
			t.Errorf("%s: --write-tree support = %t, want %t", tc.version, got, tc.writeTree)
		}
		if got := cfg.mergeTreeBatchSupported("."); got != tc.batch {
			t.Errorf("%s: --stdin support = %t, want %t", tc.version, got, tc.batch)
		}
	}
}
