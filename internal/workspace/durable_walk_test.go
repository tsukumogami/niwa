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
	"time"

	"github.com/tsukumogami/niwa/internal/release"
)

// landedDeep adds branch: its first commit pushed and squash-merged into
// main, then more commits that were never pushed, so the count walk finds
// the landed commit after walking past the newer ones.
func (f *durableFixture) landedDeep(branch string, after int) {
	f.t.Helper()
	gitRun(f.t, f.repo, "checkout", "-q", "main")
	gitRun(f.t, f.repo, "checkout", "-q", "-b", branch)
	f.commit(f.repo, branch+"-0.txt", "landed\n", branch+" 0")
	gitRun(f.t, f.repo, "push", "-q", "-u", "origin", branch)
	f.squashMerge(branch)
	f.deleteRemoteBranch(branch)
	for i := 1; i <= after; i++ {
		f.commit(f.repo, fmt.Sprintf("%s-%d.txt", branch, i), "later\n", fmt.Sprintf("%s %d", branch, i))
	}
}

// neverLanded adds branch with n commits that never left the clone.
func (f *durableFixture) neverLanded(branch string, n int) {
	f.t.Helper()
	gitRun(f.t, f.repo, "checkout", "-q", "main")
	gitRun(f.t, f.repo, "checkout", "-q", "-b", branch)
	for i := 0; i < n; i++ {
		f.commit(f.repo, fmt.Sprintf("%s-%d.txt", branch, i), "local\n", fmt.Sprintf("%s %d", branch, i))
	}
}

func (f *durableFixture) settle() {
	f.t.Helper()
	gitRun(f.t, f.repo, "checkout", "-q", "main")
	gitRun(f.t, f.repo, "fetch", "-q", "origin")
}

// withWalkMerges sets the count walk's bound for one test.
func withWalkMerges(t *testing.T, n int) {
	t.Helper()
	prev := maxWalkMerges
	maxWalkMerges = n
	t.Cleanup(func() { maxWalkMerges = prev })
}

// The count walk asked in batches gives every branch the count asking one
// commit and one candidate at a time gives: the same losses, in the same
// order, with the same details, the counts included.
func TestDurable_CountWalkBatchAgreesWithEach(t *testing.T) {
	f := newDurableFixture(t)
	f.landedDeep("landed-deep", 4)
	gitRun(t, f.repo, "branch", "landed-deep-copy")
	f.neverLanded("never-landed", 20)
	f.settle()

	batched := f.scan()
	withEachOnly(t)
	each := f.scan()

	if !reflect.DeepEqual(allLosses(batched), allLosses(each)) {
		t.Fatalf("the batched walk and the one-at-a-time walk disagree:\nbatch: %+v\neach:  %+v", allLosses(batched), allLosses(each))
	}
	// The landed commit's content is on main, so only the four after it count.
	requireBranchLoss(t, batched, "landed-deep", LossUnpushedCommits, "4 commits not on origin/main")
	requireBranchLoss(t, batched, "never-landed", LossLocalOnlyBranch, "20 commits not on origin/main")
	for _, l := range allLosses(batched) {
		if strings.Contains(l.Detail, "at least") {
			t.Errorf("a walk inside its bound gave a lower bound: %+v", l)
		}
	}
}

// The slow case: a branch of twenty commits none of which landed. One commit
// at a time, its walk starts a merge-tree for each of the nineteen commits
// below the tip and one for the tip; in batches, one per eight commits.
func TestDurable_CountWalkStartsFewProcesses(t *testing.T) {
	f := newDurableFixture(t)
	f.neverLanded("never-landed", 20)
	f.settle()

	var batched gitCounter
	requireBranchLoss(t, f.scan(batched.option()), "never-landed", LossLocalOnlyBranch, "20 commits")
	if batched.mergeTree > 4 {
		t.Fatalf("the walk started %d merge-tree calls; want at most 4 (the tip's and one per eight commits)", batched.mergeTree)
	}

	withEachOnly(t)
	var each gitCounter
	requireBranchLoss(t, f.scan(each.option()), "never-landed", LossLocalOnlyBranch, "20 commits")
	if each.mergeTree < 20 {
		t.Fatalf("one commit at a time the walk started %d merge-tree calls; the comparison expects at least 20", each.mergeTree)
	}
}

// A clone with forty-five branches not on main, the shape that ran out of
// time on a real host. The walk's bound cuts the counts short, and nothing
// else: every branch is listed as before, with the same kind and path, and a
// count the bound cut short says it is a lower bound and is never more than
// the real one.
func TestDurable_CountWalkBoundKeepsEveryVerdict(t *testing.T) {
	f := newDurableFixture(t)
	for i := 0; i < 23; i++ {
		f.landedDeep(fmt.Sprintf("landed-%02d", i), 2)
	}
	for i := 0; i < 22; i++ {
		f.neverLanded(fmt.Sprintf("local-%02d", i), 3)
	}
	f.settle()

	withWalkMerges(t, 1<<30)
	unbounded := allLosses(f.scan())
	withWalkMerges(t, 1)
	bounded := allLosses(f.scan())

	if len(unbounded) != 45 || len(bounded) != len(unbounded) {
		t.Fatalf("listed %d branches unbounded and %d bounded; want 45 both times", len(unbounded), len(bounded))
	}
	cut := 0
	for i, u := range unbounded {
		b := bounded[i]
		if b.Branch != u.Branch || b.Kind != u.Kind || b.Path != u.Path {
			t.Errorf("the bound changed a verdict:\nbounded:   %+v\nunbounded: %+v", b, u)
			continue
		}
		if b.Detail == u.Detail {
			continue
		}
		cut++
		bn, ok := leadingCount(b.Detail, "at least ")
		un, ok2 := leadingCount(u.Detail, "")
		if !ok || !ok2 || bn > un {
			t.Errorf("a count the bound cut short must say \"at least\" and not exceed the real count:\nbounded:   %q\nunbounded: %q", b.Detail, u.Detail)
		}
		if strings.Replace(b.Detail, fmt.Sprintf("at least %s", commits(bn)), commits(un), 1) != u.Detail {
			t.Errorf("the bound changed more than the count:\nbounded:   %q\nunbounded: %q", b.Detail, u.Detail)
		}
	}
	if cut == 0 {
		t.Fatal("the bound cut no count short; the test doesn't exercise it")
	}
}

// A branch whose count walk needs more merges than the bound the scan ships
// with is still listed as work that never left the clone, and says its count
// is a lower bound: the bound is never read as a landed commit.
func TestDurable_CountWalkPastTheShippedBoundStaysUnlanded(t *testing.T) {
	const n = 12 // each walked commit is merged into each of main's n commits
	f := newDurableFixture(t)
	gitRun(t, f.repo, "checkout", "-q", "main")
	gitRun(t, f.repo, "checkout", "-q", "-b", "never-landed")
	for i := 0; i < n; i++ {
		f.commit(f.repo, "shared.txt", fmt.Sprintf("local %d\n", i), fmt.Sprintf("local %d", i))
	}
	for i := 0; i < n; i++ {
		f.pushToMainFromOther("shared.txt", fmt.Sprintf("main %d\n", i), fmt.Sprintf("main %d", i))
	}
	f.settle()

	withWalkMerges(t, 1<<30)
	requireBranchLoss(t, f.scan(), "never-landed", LossLocalOnlyBranch, fmt.Sprintf("%d commits", n))
	withWalkMerges(t, shippedWalkMerges)
	s := f.scan()
	requireBranchLoss(t, s, "never-landed", LossLocalOnlyBranch, "at least ")
	for _, l := range allLosses(s) {
		if got, ok := leadingCount(l.Detail, "at least "); l.Branch == "never-landed" && (!ok || got < 1 || got > n) {
			t.Errorf("the lower bound isn't between 1 and the real count of %d: %q", n, l.Detail)
		}
	}
}

// shippedWalkMerges is the bound the scan ships with, read before any test
// changes it.
var shippedWalkMerges = maxWalkMerges

// leadingCount reads the number at the start of detail after prefix.
func leadingCount(detail, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(detail, prefix)
	if !ok {
		return 0, false
	}
	var n int
	if _, err := fmt.Sscanf(rest, "%d", &n); err != nil {
		return 0, false
	}
	return n, true
}

// judgeEach runs every judgment once, never more at a time than the
// instance's slots allow, the caller's own slot included, and spreads them
// over the slots no one else holds.
func TestJudgeEachStaysWithinTheInstanceSlots(t *testing.T) {
	for _, held := range []int{0, 2, repoScanWorkers - 1} {
		cfg := scanConfig{slots: make(chan struct{}, repoScanWorkers)}
		cfg.slots <- struct{}{} // the calling repository's own slot
		for i := 0; i < held; i++ {
			cfg.slots <- struct{}{} // slots other repositories hold
		}
		var running, peak atomic.Int32
		var mu sync.Mutex
		seen := map[int]int{}
		judgeEach(cfg, 40, func(i int) {
			now := running.Add(1)
			for {
				p := peak.Load()
				if now <= p || peak.CompareAndSwap(p, now) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			running.Add(-1)
			mu.Lock()
			seen[i]++
			mu.Unlock()
		})
		if len(seen) != 40 {
			t.Fatalf("held %d: judged %d of 40", held, len(seen))
		}
		for i, n := range seen {
			if n != 1 {
				t.Fatalf("held %d: judgment %d ran %d times", held, i, n)
			}
		}
		free := repoScanWorkers - held // the caller's slot and the idle ones
		if got := int(peak.Load()); got > free {
			t.Errorf("held %d: %d judgments at once; the instance has %d slots for them", held, got, free)
		}
		if free > 1 && peak.Load() < 2 {
			t.Errorf("held %d: judged one at a time with %d slots free", held, free)
		}
		if len(cfg.slots) != 1+held {
			t.Errorf("held %d: %d slots taken after judging; want %d", held, len(cfg.slots), 1+held)
		}
	}
}

// The walk that counts a branch's commits runs merge-tree too. When the check
// after one of those calls says a program may have run, the branch is listed
// with that, even one a release would let go.
func TestDurable_CountWalkKeepsAReleasedBranchWhenAProgramMayHaveRun(t *testing.T) {
	for _, each := range []bool{false, true} {
		t.Run(fmt.Sprintf("each %t", each), func(t *testing.T) {
			f := newDurableFixture(t)
			f.neverLanded("feature", 3)
			tip, err := exec.Command("git", "-C", f.repo, "rev-parse", "feature").Output()
			if err != nil {
				t.Fatal(err)
			}
			f.settle()
			if each {
				withEachOnly(t)
			}
			releases := WithReleases(release.NewSet(release.Release{
				Item:    release.Item{Repo: f.scan().Repos[0].Name, Kind: release.KindBranch, Name: "feature"},
				Commit:  strings.TrimSpace(string(tip)),
				Proof:   "https://github.com/o/r/pull/1",
				Checked: true,
			}))

			calls, failAt := 0, 0
			recheck := WithRecheck(func(_ context.Context, _, call string) error {
				if call != "merge-tree" {
					return nil
				}
				calls++
				if calls == failAt {
					return errors.New("a program may have run")
				}
				return nil
			})

			// Nothing found: the release lets the branch go, as it did before.
			if s := f.scan(releases, recheck); s.HasLoss() || len(s.Repos[0].Released) != 1 {
				t.Fatalf("with nothing found: %+v; want the branch released", s.Repos)
			}
			if calls < 2 {
				t.Fatalf("the scan made %d merge-tree calls; the walk needs one after the tip's", calls)
			}

			// The last call is the walk's.
			calls, failAt = 0, calls
			requireBranchLoss(t, f.scan(releases, recheck), "feature", LossScanError, "a program may have run")
		})
	}
}

// Merges run in several calls at once. A refusal before one call must not
// hide the one that says a program may have run in another.
func TestRunMerges_ReportsTheCallThatMayHaveRunAProgram(t *testing.T) {
	f := newDurableFixture(t)
	f.settle()
	built := 0
	var cfg scanConfig
	WithGitCommand(func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
		built++
		if built == 1 {
			return nil, errors.New("refused before it ran")
		}
		return plainGitCommand(ctx, dir, env, args...)
	})(&cfg)
	WithRecheck(func(context.Context, string, string) error { return errors.New("a program may have run") })(&cfg)
	merges := make([]string, mergeChunk+1)
	for i := range merges {
		merges[i] = "main main\n"
	}
	_, _, err := runMerges(cfg, f.repo, merges)
	if err == nil || !strings.Contains(err.Error(), "a program may have run") {
		t.Fatalf("got %v; want the refusal that says a program may have run", err)
	}
}

// A status or a merge-tree that fails can have run a program first, so it is
// checked again too, unless it failed because the scan's time ended.
func TestGitOutput_ChecksAgainAfterACallThatFailed(t *testing.T) {
	for _, call := range []string{"status", "merge-tree"} {
		for _, ended := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, time ended %t", call, ended), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if ended {
					cancel()
				}
				var cfg scanConfig
				WithContext(ctx)(&cfg)
				WithGitCommand(func(ctx context.Context, _ string, _ []string, _ ...string) (*exec.Cmd, error) {
					return exec.CommandContext(ctx, "false"), nil
				})(&cfg)
				checked := 0
				WithRecheck(func(context.Context, string, string) error {
					checked++
					return errors.New("a program may have run")
				})(&cfg)

				_, err := gitOutput(cfg, t.TempDir(), call)

				if err == nil {
					t.Fatal("a call that failed gave no error")
				}
				if said := strings.Contains(err.Error(), "a program may have run"); said == ended || (checked == 1) == ended {
					t.Errorf("checked %d times, error %v; want it checked again only when time was left", checked, err)
				}
			})
		}
	}
}
