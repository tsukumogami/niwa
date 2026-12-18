package removal

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// filteringHeldFixture is a held fixture whose remote serves filtered
// fetches, as a forge does, so the ancestry store's fetch really leaves the
// trees out.
func filteringHeldFixture(t *testing.T) heldFixture {
	t.Helper()
	h := newHeldFixture(t)
	gitRun(t, h.remote, "config", "uploadpack.allowFilter", "true")
	return h
}

// storeReads records, at the first local call made against a scratch store
// after its fetch, the store's config and the kinds of object it holds.
type storeReads struct {
	mu      sync.Mutex
	fetches [][]string
	configs [][]byte
	kinds   []map[string]int
	seen    map[string]bool
}

func (sr *storeReads) attach(t *testing.T, p Policy) {
	t.Helper()
	sr.seen = map[string]bool{}
	scratch := p.Env.Scratch.Dir
	p.Env.observe = func(r repoDirs, args []string) {
		if !strings.HasPrefix(r.GitDir, scratch) || len(args) == 0 {
			return
		}
		sr.mu.Lock()
		defer sr.mu.Unlock()
		if args[0] == "fetch" {
			sr.fetches = append(sr.fetches, append([]string(nil), args...))
			return
		}
		if sr.seen[r.GitDir] || len(sr.fetches) == 0 {
			return
		}
		sr.seen[r.GitDir] = true
		cfg, err := os.ReadFile(filepath.Join(r.GitDir, "config"))
		if err != nil {
			t.Error(err)
			return
		}
		sr.configs = append(sr.configs, cfg)
		cmd := exec.Command("git", "--git-dir", r.GitDir, "cat-file", "--batch-all-objects", "--batch-check=%(objecttype)")
		cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
		out, err := cmd.Output()
		if err != nil {
			t.Errorf("listing the store's objects: %v", err)
			return
		}
		kinds := map[string]int{}
		for _, k := range strings.Fields(string(out)) {
			kinds[k]++
		}
		sr.kinds = append(sr.kinds, kinds)
	}
}

func TestHeldCommitsOnlyFetchHoldsByAncestryWithNoTrees(t *testing.T) {
	h := filteringHeldFixture(t)
	commitFile(t, h.other, "more.txt", "m\n", "more")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	p := h.policy(t)
	var sr storeReads
	sr.attach(t, p)
	v := Evaluate(context.Background(), h.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want an ancestor of a live tip held", v.Kind, v.Checks)
	}
	if len(sr.fetches) != 1 || !slices.Contains(sr.fetches[0], "--filter=tree:0") {
		t.Fatalf("fetches %q; want one commits-only fetch", sr.fetches)
	}
	if len(sr.kinds) != 1 {
		t.Fatalf("stores read after a fetch: %d; want 1", len(sr.kinds))
	}
	if sr.kinds[0]["tree"] != 0 || sr.kinds[0]["blob"] != 0 {
		t.Errorf("the ancestry store holds %v; want no trees or blobs", sr.kinds[0])
	}
	// Every commit the remote's refs reach is in the store: the type read
	// and the ancestry walk see each one.
	if want := len(strings.Fields(gitRun(t, h.remote, "rev-list", "--all"))); sr.kinds[0]["commit"] != want {
		t.Errorf("the ancestry store holds %d commits; the remote's refs reach %d", sr.kinds[0]["commit"], want)
	}
	if !bytes.Equal(sr.configs[0], storeConfig) {
		t.Errorf("the store's config after its fetch:\n%s\nwant niwa's own:\n%s", sr.configs[0], storeConfig)
	}
	if left := storesLeft(t, p); len(left) != 0 {
		t.Errorf("scratch stores left: %v", left)
	}
}

func TestHeldCommitsOnlyFetchStillHoldsASquashMergeByContent(t *testing.T) {
	h := filteringHeldFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "feature")
	commitFile(t, h.clone, "feature.txt", "f\n", "feature work")
	commitFile(t, h.other, "feature.txt", "f\n", "squash of feature")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	p := h.policy(t)
	var sr storeReads
	sr.attach(t, p)
	v := Evaluate(context.Background(), h.unit(), p)
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want a branch merged by content held", v.Kind, v.Checks)
	}
	// One commits-only fetch for ancestry, then one fetch of the default
	// branch's whole history for the merge by content.
	if len(sr.fetches) != 2 || !slices.Contains(sr.fetches[0], "--filter=tree:0") || slices.Contains(sr.fetches[1], "--filter=tree:0") {
		t.Fatalf("fetches %q; want a commits-only fetch then a whole one", sr.fetches)
	}
	if left := storesLeft(t, p); len(left) != 0 {
		t.Errorf("scratch stores left: %v", left)
	}
}

func TestHeldCommitsOnlyFetchStillKeepsUnpushedWork(t *testing.T) {
	h := filteringHeldFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "feature")
	commitFile(t, h.clone, "feature.txt", "f\n", "feature work")
	commitFile(t, h.other, "README", "theirs\n", "an unrelated change")
	gitRun(t, h.other, "push", "-q", "origin", "main")
	p := h.policy(t)
	v := Evaluate(context.Background(), h.unit(), p)
	c := keepWith(t, v, "commits the clone URL does not show", "branch feature")
	if !c.Held() {
		t.Errorf("keep %+v; unpushed work is held, not could-not-check", c)
	}
	if left := storesLeft(t, p); len(left) != 0 {
		t.Errorf("scratch stores left: %v", left)
	}
}

func TestPromisorConfigQuotesTheURLAndRefusesALineBreak(t *testing.T) {
	cfg, ok := promisorConfig(`https://example.com/a"b\c.git`)
	if !ok {
		t.Fatal("a URL with a quote and a backslash refused")
	}
	if !bytes.Contains(cfg, []byte(`[remote "https://example.com/a\"b\\c.git"]`)) {
		t.Errorf("config doesn't quote the URL:\n%s", cfg)
	}
	if !bytes.HasPrefix(cfg, bytes.Replace(storeConfig, []byte("repositoryformatversion = 0"), []byte("repositoryformatversion = 1"), 1)) {
		t.Errorf("config doesn't start with the store's own:\n%s", cfg)
	}
	for _, u := range []string{"", "https://example.com/a\n[core]\n\tsshCommand = x", "https://example.com/\x00"} {
		if _, ok := promisorConfig(u); ok {
			t.Errorf("promisorConfig(%q) accepted", u)
		}
	}
}

// TestPromisorConfigIsWhatGitWouldWrite pins that a filtered fetch into a
// store holding promisorConfig leaves the config as it was: git finds the
// declaration it would write already there.
func TestPromisorConfigIsWhatGitWouldWrite(t *testing.T) {
	h := filteringHeldFixture(t)
	p := h.policy(t)
	st, err := p.Env.newStore()
	if err != nil {
		t.Fatal(err)
	}
	defer st.remove()
	url := "file://" + h.remote
	cfg, ok := promisorConfig(url)
	if !ok {
		t.Fatal("fixture URL refused")
	}
	if err := st.writeConfig(cfg, cfg); err != nil {
		t.Fatal(err)
	}
	tip := gitRun(t, h.remote, "rev-parse", "main")
	if err := st.fetchWith(context.Background(), url, []string{tip}, "--filter=tree:0"); err != nil {
		t.Fatalf("filtered fetch: %v", err)
	}
	if err := st.checkConfig(); err != nil {
		t.Errorf("after the fetch: %v", err)
	}
}

func TestReadReposReadsEachOnceWithinTheWidth(t *testing.T) {
	for _, n := range []int{0, 1, 3, 13} {
		var running, peak atomic.Int32
		counts := make([]atomic.Int32, n)
		readRepos(n, 4, func(i int) {
			now := running.Add(1)
			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			counts[i].Add(1)
			running.Add(-1)
		})
		for i := range counts {
			if c := counts[i].Load(); c != 1 {
				t.Errorf("n=%d: repository %d read %d times", n, i, c)
			}
		}
		if p := peak.Load(); p > 4 {
			t.Errorf("n=%d: %d reads at once; want at most 4", n, p)
		}
	}
}

// TestHeldCommitsOnlyFetchAsksForEveryRefItAskedForBefore pins that the
// commits-only fetch leaves out objects, never refs: a commit only a
// pull-request head on the clone URL reaches is held as it was, and one no
// ref there reaches still keeps.
func TestHeldCommitsOnlyFetchAsksForEveryRefItAskedForBefore(t *testing.T) {
	for _, filtering := range []bool{false, true} {
		h := newHeldFixture(t)
		if filtering {
			gitRun(t, h.remote, "config", "uploadpack.allowFilter", "true")
		}
		gitRun(t, h.clone, "checkout", "-q", "-b", "feature")
		commitFile(t, h.clone, "feature.txt", "f\n", "feature work")
		reviewed := commitFile(t, h.clone, "more.txt", "m\n", "more feature work")
		// The remote has the branch's commits only under a pull-request
		// head, one commit past the clone's tip, as a forge keeps them
		// after the branch is deleted.
		commitFile(t, h.clone, "last.txt", "l\n", "the commit the clone never got")
		gitRun(t, h.clone, "push", "-q", "origin", "HEAD:refs/pull/1/head")
		gitRun(t, h.clone, "reset", "-q", "--hard", reviewed)
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		if v.Kind != Reap {
			t.Fatalf("filtering=%v: verdict %s %+v; want a commit a pull-request head reaches held", filtering, v.Kind, v.Checks)
		}
		commitFile(t, h.clone, "own.txt", "o\n", "work no ref on the remote reaches")
		v = Evaluate(context.Background(), h.unit(), h.policy(t))
		c := keepWith(t, v, "commits the clone URL does not show", "branch feature")
		if !c.Held() {
			t.Errorf("filtering=%v: keep %+v; unpushed work is held, not could-not-check", filtering, c)
		}
	}
}

// TestHeldCommitsOnlyFetchJudgesABranchAgainstItsUpstream pins, with
// pull-request heads on the remote and a filtering remote, that a branch
// ahead of its upstream keeps and a branch equal to its upstream doesn't.
func TestHeldCommitsOnlyFetchJudgesABranchAgainstItsUpstream(t *testing.T) {
	for _, ahead := range []bool{false, true} {
		h := filteringHeldFixture(t)
		// Pull-request heads the clone never fetched.
		commitFile(t, h.other, "pr.txt", "p\n", "someone's pull request")
		gitRun(t, h.other, "push", "-q", "origin", "HEAD:refs/pull/7/head")
		gitRun(t, h.other, "reset", "-q", "--hard", "HEAD~1")
		gitRun(t, h.clone, "checkout", "-q", "-b", "feature")
		commitFile(t, h.clone, "feature.txt", "f\n", "feature work")
		gitRun(t, h.clone, "push", "-q", "-u", "origin", "feature")
		if ahead {
			commitFile(t, h.clone, "ahead.txt", "a\n", "not pushed yet")
		}
		v := Evaluate(context.Background(), h.unit(), h.policy(t))
		if !ahead {
			if v.Kind != Reap {
				t.Fatalf("equal to upstream: verdict %s %+v; want it held", v.Kind, v.Checks)
			}
			continue
		}
		c := keepWith(t, v, "commits the clone URL does not show", "branch feature")
		if !c.Held() {
			t.Errorf("ahead of upstream: keep %+v; unpushed work is held, not could-not-check", c)
		}
	}
}
